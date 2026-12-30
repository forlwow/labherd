package workspace

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/common/onboarding"
)

func (h *handler) updateCheck(w http.ResponseWriter, r *http.Request, uid string) {
	var v onboarding.Update
	if !decode(r, &v) || !idPattern.MatchString(v.Revision) || !v.Check.Valid() {
		fail(w, 400, "检查摘要或登记版本无效")
		return
	}
	var id string
	err := h.store.db.QueryRow(r.Context(), `UPDATE server_accounts SET last_check=$4,checked_at=now(),updated_at=now()
		WHERE user_id=$1 AND node_id=$2 AND revision=$3 RETURNING id`, uid, v.NodeID, v.Revision, v.Check).Scan(&id)
	h.accountResult(w, err, 200)
}

func (h *handler) listAccounts(w http.ResponseWriter, r *http.Request, uid string) {
	ctx := r.Context()
	rows, err := h.store.db.Query(ctx, `SELECT node_id,account,ssh_host,revision,last_check,checked_at FROM server_accounts WHERE user_id=$1 ORDER BY node_id`, uid)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	checks := map[string]onboarding.Latest{}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (onboarding.Account, error) {
		var a onboarding.Account
		var latest onboarding.Latest
		var check *onboarding.Check
		var checkedAt *time.Time
		err := row.Scan(&a.NodeID, &a.Login, &a.Host, &a.Revision, &check, &checkedAt)
		if err == nil && check != nil && checkedAt != nil {
			latest.CheckedAt = *checkedAt
			latest.Check = *check
			checks[a.NodeID] = latest
		}
		return a, err
	})
	if err != nil {
		h.unavailable(w, err)
		return
	}
	var online bool
	var username string
	err = h.store.db.QueryRow(ctx, `SELECT username,EXISTS (SELECT FROM runners r JOIN sessions s ON s.id=r.session_id
		WHERE r.user_id=$1 AND s.expires_at>now() AND r.updated_at>=now()-interval '30 seconds') FROM users WHERE id=$1`, uid).Scan(&username, &online)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	respond(w, 200, map[string]any{"accounts": list, "user_id": uid, "username": username, "checks": checks, "runner_online": online})
}
