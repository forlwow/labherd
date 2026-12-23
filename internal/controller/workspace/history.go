package workspace

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

type runFilter struct {
	project, state, node, query string
	before, since               *time.Time
	offset, limit               int
}

func historyQuery(q url.Values) (*runFilter, bool) {
	if !q.Has("history") {
		return nil, true
	}
	f := &runFilter{project: q.Get("project_id"), state: q.Get("state"), node: q.Get("node_id"), query: q.Get("q"), limit: 30}
	if q.Get("history") != "1" || f.project != "" && !idPattern.MatchString(f.project) ||
		!validText(f.node, 256) || !validText(f.query, 256) ||
		!slices.Contains([]string{"", "preparing", "waiting", "building", "starting", "running", "unknown", "failed", "succeeded", "canceled"}, f.state) {
		return nil, false
	}
	for key, ptr := range map[string]**time.Time{"since": &f.since, "before": &f.before} {
		if q.Get(key) != "" {
			t, err := time.Parse(time.RFC3339, q.Get(key))
			if err != nil {
				return nil, false
			}
			*ptr = &t
		}
	}
	for key, ptr := range map[string]*int{"offset": &f.offset, "limit": &f.limit} {
		if q.Has(key) {
			n, err := strconv.Atoi(q.Get(key))
			if err != nil || n < 0 {
				return nil, false
			}
			*ptr = n
		}
	}
	return f, f.limit >= 1 && f.limit <= 100 && (f.since == nil || f.before == nil || f.since.Before(*f.before))
}

func (f *runFilter) list(ctx context.Context, tx pgx.Tx, uid string, view *runner.Runs) error {
	rows, err := tx.Query(ctx, `SELECT `+runFields+` FROM runs
		WHERE user_id=$1 AND confirmed_at IS NOT NULL
		AND ($2='' OR project_id=NULLIF($2,'')::uuid) AND ($3='' OR state=$3)
		AND ($4='' OR spec #>> '{work,target,node_id}'=$4)
		AND ($5='' OR strpos(lower(concat_ws(' ',name,note,id::text,spec #>> '{work,project_name}')),lower($5))>0)
		AND ($6::timestamptz IS NULL OR created_at>=$6)
		AND ($7::timestamptz IS NULL OR created_at<$7)
		ORDER BY created_at DESC,id DESC OFFSET $8 LIMIT $9`, uid, f.project, f.state, f.node, f.query, f.since, f.before, f.offset, f.limit+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	view.Runs = []runner.Run{}
	for rows.Next() {
		if len(view.Runs) == f.limit {
			view.More = true
			break
		}
		v, err := scanRun(rows)
		if err != nil {
			return err
		}
		v.Locations = nil
		view.Runs = append(view.Runs, v.Run)
	}
	return rows.Err()
}

// An edit changes neither the frozen submission nor the last time the Runner
// confirmed liveness. In particular, it cannot extend a configured preview TTL.
func (h *handler) editRun(w http.ResponseWriter, r *http.Request, uid string) {
	var req struct {
		Name *string `json:"name"`
		Note *string `json:"note"`
	}
	id := r.PathValue("id")
	if !idPattern.MatchString(id) || !decode(r, &req) || req.Name == nil && req.Note == nil ||
		req.Name != nil && !validText(*req.Name, 80) ||
		req.Note != nil && !validText(strings.ReplaceAll(*req.Note, "\n", " "), 1024) {
		fail(w, 400, "实验名称最多 80 字，备注最多 1024 字")
		return
	}
	if req.Name != nil {
		*req.Name = strings.TrimSpace(*req.Name)
	}
	v, err := scanRun(h.store.db.QueryRow(r.Context(), `UPDATE runs SET name=COALESCE($3,name),note=COALESCE($4,note)
	    WHERE id=$1 AND user_id=$2 RETURNING `+runFields, id, uid, req.Name, req.Note))
	if err != nil {
		h.runError(w, err)
		return
	}
	v.Locations = nil
	respond(w, 200, v.Run)
}

func (h *handler) notifications(w http.ResponseWriter, r *http.Request, uid string) {
	var input *struct {
		ID string `json:"id"`
	}
	if r.Method == http.MethodPost && (!decode(r, &input) || input == nil || input.ID != "" && !idPattern.MatchString(input.ID)) {
		fail(w, 400, "请检查通知编号")
		return
	}
	ctx := r.Context()
	view := runner.Notifications{Notifications: []runner.Notification{}}
	// Reconcile lease loss before listing the inbox, even if no client is
	// currently viewing the experiment itself.
	err := h.withResults(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
		if input != nil {
			tag, err := tx.Exec(ctx, `UPDATE notifications SET is_read=true,updated_at=now() WHERE user_id=$1 AND
				(($2='' AND NOT is_read) OR id::text=$2)`, uid, input.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 && input.ID != "" {
				return pgx.ErrNoRows
			}
		}
		rows, err := tx.Query(ctx, `SELECT id,run_id,kind,message,is_read,created_at,
			(SELECT count(*) FROM notifications WHERE user_id=$1 AND NOT is_read)
			FROM notifications WHERE user_id=$1 ORDER BY is_read,created_at DESC,id DESC LIMIT 50`, uid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n runner.Notification
			if err := rows.Scan(&n.ID, &n.RunID, &n.Kind, &n.Message, &n.Read, &n.Created, &view.Unread); err != nil {
				return err
			}
			view.Notifications = append(view.Notifications, n)
		}
		return rows.Err()
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	respond(w, 200, view)
}
