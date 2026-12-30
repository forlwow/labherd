package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/forlwow/labherd/internal/controller/registry"
)

// Prefix is isolated from public monitoring endpoints and scopes the session cookie.
const Prefix = "/api/v1/workspace/"

const cookieName = "labherd_session"

type handler struct {
	nodes *registry.Registry
	store *Store
	log   *slog.Logger
	slots chan struct{}
	mu    sync.Mutex
	hits  map[string]int
	reset time.Time
	reads readQueue
}

// Handler serves the private API. A nil store explicitly advertises monitoring-only mode.
func Handler(store *Store, log *slog.Logger, nodes *registry.Registry) http.Handler {
	h := &handler{store: store, log: log, nodes: nodes, slots: make(chan struct{}, 2)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Prefix+"session", h.current)
	mux.HandleFunc("POST "+Prefix+"login", h.login)
	mux.HandleFunc("POST "+Prefix+"register", h.register)
	mux.HandleFunc("POST "+Prefix+"password", h.authenticated(h.changePassword))
	mux.HandleFunc("GET "+Prefix+"accounts", h.personal(h.accounts))
	mux.HandleFunc("POST "+Prefix+"accounts", h.personal(h.accounts))
	mux.HandleFunc("POST "+Prefix+"accounts/check", h.personal(h.updateCheck))
	mux.HandleFunc("GET "+Prefix+"users", h.authenticated(h.manageUsers))
	mux.HandleFunc("POST "+Prefix+"users", h.authenticated(h.manageUsers))
	mux.HandleFunc("POST "+Prefix+"logout", h.logout)
	register := func(collection string, fn func(http.ResponseWriter, *http.Request, string)) {
		private := h.personal(fn)
		mux.HandleFunc("GET "+Prefix+collection, private)
		mux.HandleFunc("POST "+Prefix+collection, private)
		mux.HandleFunc("PUT "+Prefix+collection+"/{id}", private)
	}
	register("projects", h.projects)
	mux.HandleFunc("GET "+Prefix+"storage", h.personal(h.storage))
	mux.HandleFunc("POST "+Prefix+"storage", h.personal(h.storage))
	mux.HandleFunc("POST "+Prefix+"runner/register", h.personal(h.registerRunner))
	mux.HandleFunc("POST "+Prefix+"runner/poll", h.personal(h.poll))
	mux.HandleFunc("POST "+Prefix+"runner/runs", h.personal(h.runPoll))
	mux.HandleFunc("GET "+Prefix+"runs", h.personal(h.runs))
	mux.HandleFunc("GET "+Prefix+"runs/{id}", h.personal(h.run))
	mux.HandleFunc("POST "+Prefix+"runs/preview", h.personal(h.previewRun))
	mux.HandleFunc("POST "+Prefix+"runs/{id}/confirm", h.personal(h.confirmRun))
	mux.HandleFunc("POST "+Prefix+"runs/{id}/cancel", h.personal(h.cancelRun))
	mux.HandleFunc("POST "+Prefix+"runs/{id}/edit", h.personal(h.editRun))
	mux.HandleFunc("POST "+Prefix+"runs/{id}/results", h.personal(h.submitResult))
	mux.HandleFunc("GET "+Prefix+"results", h.personal(h.results))
	mux.HandleFunc("GET "+Prefix+"results/{id}", h.personal(h.result))
	mux.HandleFunc("POST "+Prefix+"results/{id}/confirm", h.personal(h.confirmResult))
	mux.HandleFunc("POST "+Prefix+"runner/results", h.personal(h.resultPoll))
	mux.HandleFunc("GET "+Prefix+"notifications", h.personal(h.notifications))
	mux.HandleFunc("POST "+Prefix+"notifications/read", h.personal(h.notifications))
	mux.HandleFunc("GET "+Prefix+"preparations", h.personal(h.preparations))
	mux.HandleFunc("GET "+Prefix+"jobs", h.personal(h.preparations))
	mux.HandleFunc("POST "+Prefix+"jobs/{id}/{action}", h.personal(h.controlTransfer))
	mux.HandleFunc("POST "+Prefix+"preparations", h.personal(h.submit))
	mux.HandleFunc("PUT "+Prefix+"targets/{id}", h.personal(h.target))
	for _, kind := range []resourceKind{environments, datasets} {
		mux.HandleFunc("POST "+Prefix+string(kind)+"/{id}/delete", h.personal(func(w http.ResponseWriter, r *http.Request, uid string) {
			h.deleteResource(w, r, uid, kind)
		}))
		register(string(kind), func(w http.ResponseWriter, r *http.Request, userID string) {
			h.resources(w, r, userID, kind)
		})
	}
	csrf := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if store == nil && (r.Method != http.MethodGet || r.URL.Path != Prefix+"session") {
			fail(w, http.StatusServiceUnavailable, "个人工作区未启用")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if csrf.Check(r) != nil || r.Header.Get("X-LabHerd-Request") != "workspace" {
				fail(w, http.StatusForbidden, "请在原页面执行操作")
				return
			}
			if err != nil || kind != "application/json" {
				fail(w, http.StatusUnsupportedMediaType, "需要 JSON 请求")
				return
			}
			limit := int64(16 << 10)
			if r.URL.Path == Prefix+"accounts/check" {
				limit = 64 << 10
			}
			if r.URL.Path == Prefix+"projects" || strings.HasPrefix(r.URL.Path, Prefix+"projects/") || r.URL.Path == Prefix+"runs/preview" {
				// Project inputs and experimental targets may contain long Unicode paths.
				limit = 256 << 10
			}
			if r.URL.Path == Prefix+"runner/poll" || r.URL.Path == Prefix+"runner/register" || r.URL.Path == Prefix+"runner/runs" {
				limit = 4 << 20
			}
			if r.URL.Path == Prefix+"runner/results" {
				limit = 8 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"error": message})
}

func decode(r *http.Request, target any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(target) == nil && errors.Is(dec.Decode(new(any)), io.EOF)
}

func (h *handler) unavailable(w http.ResponseWriter, err error) {
	// 不记录请求体、Cookie、连接串或数据库返回的字段内容。
	h.log.Warn("workspace request failed", "cause", errorKind(err))
	fail(w, http.StatusServiceUnavailable, "个人工作区暂不可用，请稍后重试")
}

func sessionToken(r *http.Request) string {
	cookies := r.CookiesNamed(cookieName)
	if len(cookies) != 1 || len(cookies[0].Value) != 43 {
		return ""
	}
	return cookies[0].Value
}

func setCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	// #nosec G124 -- ADR 0011 permits plain HTTP on the trusted LAN. TLS requests always set Secure.
	c := &http.Cookie{
		Name: cookieName, Value: value, Path: Prefix, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
	}
	switch {
	case value == "":
		c.MaxAge = -1
	case ttl > 0:
		c.MaxAge = int(ttl / time.Second)
	default:
		// Omitting both attributes would discard the login on browser exit.
		// Browsers can still cap how long they retain a persistent cookie.
		c.Expires = persistentExpiry
	}
	http.SetCookie(w, c)
}

type sessionView struct {
	Enabled bool     `json:"enabled"`
	User    *Session `json:"user"`
}

func (h *handler) current(w http.ResponseWriter, r *http.Request) {
	view := sessionView{Enabled: h.store != nil}
	if token := sessionToken(r); view.Enabled && token != "" {
		user, err := h.store.session(r.Context(), token)
		switch {
		case err == nil:
			view.User = &user
		case !errors.Is(err, errUnauthorized):
			h.unavailable(w, err)
			return
		}
	}
	respond(w, http.StatusOK, view)
}

// Bound both remembered client addresses and concurrent password comparisons.
func (h *handler) allowLogin(addr string, now time.Time) bool {
	ip, _, err := net.SplitHostPort(addr)
	if err != nil {
		ip = addr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !now.Before(h.reset) {
		h.reset = now.Add(time.Minute)
		h.hits = make(map[string]int)
	}
	if h.hits[ip] >= 10 || (h.hits[ip] == 0 && len(h.hits) >= 1024) {
		return false
	}
	h.hits[ip]++
	return true
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(r, &input) || !usernamePattern.MatchString(input.Username) || !validPassword(input.Password) {
		fail(w, http.StatusBadRequest, "请检查用户名和密码格式")
		return
	}
	if !h.passwordSlot(w, r) {
		return
	}
	defer func() { <-h.slots }()
	user, token, err := h.store.login(r.Context(), input.Username, input.Password)
	if errors.Is(err, errUnauthorized) {
		fail(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	if err != nil {
		h.unavailable(w, err)
		return
	}
	setCookie(w, r, token, h.store.sessionTTL)
	respond(w, http.StatusOK, sessionView{Enabled: true, User: &user})
}

func (h *handler) logout(w http.ResponseWriter, r *http.Request) {
	if token := sessionToken(r); token != "" {
		if err := h.store.logout(r.Context(), token); err != nil {
			h.unavailable(w, err)
			return
		}
	}
	setCookie(w, r, "", 0)
	respond(w, http.StatusOK, sessionView{Enabled: true})
}

// Every project and resource operation uses the same session and account checks.
func (h *handler) personal(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return h.authenticated(func(w http.ResponseWriter, r *http.Request, user Session) {
		if user.Role != roleUser {
			fail(w, 403, "当前账号只能查看监控")
			return
		}
		next(w, r, user.ID)
	})
}

func (h *handler) authenticated(next func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		token := sessionToken(r)
		if token == "" {
			fail(w, http.StatusUnauthorized, "请先登录")
			return
		}
		user, err := h.store.session(ctx, token)
		switch {
		case errors.Is(err, errUnauthorized):
			fail(w, http.StatusUnauthorized, "登录已失效，请重新登录")
		case err != nil:
			h.unavailable(w, err)

		// 防止其他标签页切换用户后，旧表单以新身份提交。归属始终取自数据库。
		case r.Header.Get("X-LabHerd-User") != user.ID:
			fail(w, http.StatusForbidden, "当前账号已变化，请重新打开工作区")
		default:
			next(w, r, user)
		}
	}
}
