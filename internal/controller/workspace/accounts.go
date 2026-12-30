package workspace

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/forlwow/labherd/internal/common/onboarding"
)

var errDuplicateUser = errors.New("user already exists")

func (h *handler) accountResult(w http.ResponseWriter, err error, status int) {
	switch {
	case errors.Is(err, errDuplicateUser), errorKind(err) == "23505":
		fail(w, 409, "用户名或节点已登记，请刷新后重试")
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, 409, "记录已变化或此操作不适用，请刷新后重试")
	case errors.Is(err, errUnauthorized):
		fail(w, 403, "账号授权已变化，请重新登录")
	case err != nil:
		h.unavailable(w, err)
	default:
		respond(w, status, struct{}{})
	}
}

func (h *handler) passwordSlot(w http.ResponseWriter, r *http.Request) bool {
	if h.allowLogin(r.RemoteAddr, time.Now()) {
		select {
		case h.slots <- struct{}{}:
			return true
		default:
		}
	}
	w.Header().Set("Retry-After", "60")
	fail(w, 429, "账号操作频繁或繁忙，请稍后重试")
	return false
}

func (h *handler) register(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(r, &v) || !usernamePattern.MatchString(v.Username) || !validPassword(v.Password) {
		fail(w, 400, "用户名格式不正确或密码为空、换行或超过 72 字节")
		return
	}
	if !h.passwordSlot(w, r) {
		return
	}
	defer func() { <-h.slots }()
	h.accountResult(w, h.store.Admin(r.Context(), "create-user", v.Username, roleUser, strings.NewReader(v.Password)), 201)
}

func (h *handler) changePassword(w http.ResponseWriter, r *http.Request, u Session) {
	var v struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if !decode(r, &v) || !validPassword(v.Current) || !validPassword(v.Password) {
		fail(w, 400, "请填写当前密码和新密码，限单行非空且最多 72 字节")
		return
	}
	if !h.passwordSlot(w, r) {
		return
	}
	defer func() { <-h.slots }()
	ctx := r.Context()
	var previous []byte
	if err := h.store.db.QueryRow(ctx, "SELECT password_hash FROM users WHERE id=$1 AND NOT disabled", u.ID).Scan(&previous); err != nil {
		h.accountResult(w, err, 200)
		return
	}
	if bcrypt.CompareHashAndPassword(previous, []byte(v.Current)) != nil {
		fail(w, 400, "当前密码不正确")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(v.Password), hashCost)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	err = pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `UPDATE users SET password_hash=$2,updated_at=now()
 WHERE id=$1 AND password_hash=$3 AND NOT disabled
 AND EXISTS (SELECT 1 FROM sessions WHERE user_id=$1 AND token_hash=$4 AND expires_at>now()) RETURNING id`,
			u.ID, hash, previous, digest(sessionToken(r))).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", id)
		return err
	})
	if err == nil {
		setCookie(w, r, "", 0)
	}
	h.accountResult(w, err, 200)
}

type member struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
	Admin    bool   `json:"admin"`
}

func (h *handler) manageUsers(w http.ResponseWriter, r *http.Request, u Session) {
	if !u.Admin {
		fail(w, 403, "需要账号管理权限")
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		rows, err := h.store.db.Query(ctx, "SELECT id,username,role,disabled,is_admin FROM users ORDER BY username")
		if err != nil {
			h.unavailable(w, err)
			return
		}
		users, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
		if err != nil {
			h.unavailable(w, err)
			return
		}
		respond(w, 200, map[string]any{"users": users})
		return
	}
	var v struct {
		Action   string `json:"action"`
		ID       string `json:"id"`
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !decode(r, &v) {
		fail(w, 400, "无效的账号请求")
		return
	}
	create := v.Action == "create"
	switch {
	case create && usernamePattern.MatchString(v.Username) && v.ID == "" && (v.Role == roleViewer || v.Role == roleUser):
	case !create && idPattern.MatchString(v.ID) && v.ID != u.ID && v.Username == "" && v.Role == "" &&
		(v.Action == "reset" || v.Action == "enable" || v.Action == "disable"):
	default:
		fail(w, 400, "请核对操作、用户名和角色，不能在这里修改本人")
		return
	}
	var hash []byte
	if create || v.Action == "reset" {
		if !validPassword(v.Password) {
			fail(w, 400, "密码须为单行非空，最多 72 字节")
			return
		}
		if !h.passwordSlot(w, r) {
			return
		}
		defer func() { <-h.slots }()
		var err error
		hash, err = bcrypt.GenerateFromPassword([]byte(v.Password), hashCost)
		if err != nil {
			h.unavailable(w, err)
			return
		}
	} else if v.Password != "" {
		fail(w, 400, "此操作无需密码")
		return
	}
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		// Recheck after hashing. Keep admin grants local to the maintenance command.
		var actor string
		err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 AND is_admin AND NOT disabled
 AND EXISTS(SELECT 1 FROM sessions WHERE user_id=$1 AND token_hash=$2 AND expires_at>now()) FOR SHARE`,
			u.ID, digest(sessionToken(r))).Scan(&actor)
		if errors.Is(err, pgx.ErrNoRows) {
			return errUnauthorized
		}
		if err != nil {
			return err
		}
		if create {
			_, err = tx.Exec(ctx, "INSERT INTO users(username,role,password_hash) VALUES($1,$2,$3)", v.Username, v.Role, hash)
			return err
		}
		var target string
		if v.Action == "reset" {
			err = tx.QueryRow(ctx, `UPDATE users SET password_hash=$2,updated_at=now() WHERE id=$1 AND NOT is_admin RETURNING id`, v.ID, hash).Scan(&target)
		} else {
			err = tx.QueryRow(ctx, `UPDATE users SET disabled=$2,updated_at=now() WHERE id=$1 AND NOT is_admin AND disabled<>$2 RETURNING id`, v.ID, v.Action == "disable").Scan(&target)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", target)
		return err
	})
	h.accountResult(w, err, 200)
}

func (h *handler) accounts(w http.ResponseWriter, r *http.Request, uid string) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		rows, err := h.store.db.Query(ctx, `SELECT node_id,account,ssh_host,revision FROM server_accounts WHERE user_id=$1 ORDER BY node_id`, uid)
		if err != nil {
			h.unavailable(w, err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[onboarding.Account])
		if err != nil {
			h.unavailable(w, err)
			return
		}
		respond(w, 200, map[string]any{"accounts": list, "user_id": uid})
		return
	}
	var v struct {
		onboarding.Account
		Remove bool `json:"remove"`
	}
	if !decode(r, &v) || !v.Valid() || v.Revision != "" && !idPattern.MatchString(v.Revision) || v.Remove && v.Revision == "" {
		fail(w, 400, "请检查节点、Linux 用户名和 SSH 主机名或别名，端口和密钥请在本机配置")
		return
	}
	var id string
	var err error
	switch {
	case v.Remove:
		err = h.store.db.QueryRow(ctx, `DELETE FROM server_accounts WHERE user_id=$1 AND node_id=$2 AND revision=$3 RETURNING id`, uid, v.NodeID, v.Revision).Scan(&id)
	case v.Revision == "":
		if _, ok := h.nodes.Get(v.NodeID); !ok {
			fail(w, 400, "请从监控列表选择节点")
			return
		}
		_, err = h.store.db.Exec(ctx, `INSERT INTO server_accounts(user_id,node_id,account,ssh_host) VALUES ($1,$2,$3,$4)`, uid, v.NodeID, v.Login, v.Host)
	default:
		err = h.store.db.QueryRow(ctx, `UPDATE server_accounts SET account=$4,ssh_host=$5,revision=gen_random_uuid(),updated_at=now()
 WHERE user_id=$1 AND node_id=$2 AND revision=$3 RETURNING id`, uid, v.NodeID, v.Revision, v.Login, v.Host).Scan(&id)
	}
	h.accountResult(w, err, 200)
}
