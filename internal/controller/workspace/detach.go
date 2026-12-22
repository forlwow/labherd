package workspace

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
)

type reference struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
	Archived bool   `json:"archived"`
}

func fingerprint(values ...any) string {
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type deletion struct {
	Resource reference   `json:"resource"`
	Projects []reference `json:"projects"`
	Confirm  string      `json:"confirm,omitempty"`
	Deleted  bool        `json:"deleted"`
}

// A confirmation covers the registration and the exact set of project versions,
// including archived projects. It never authorizes any filesystem operation.
func (h *handler) deleteResource(w http.ResponseWriter, r *http.Request, uid string, kind resourceKind) {
	var req struct {
		Confirm string `json:"confirm"`
	}
	id := r.PathValue("id")
	if !idPattern.MatchString(id) || !decode(r, &req) {
		fail(w, 400, "删除请求格式不正确")
		return
	}
	out := deletion{Projects: []reference{}}
	ctx := r.Context()
	// Re-read links committed while waiting for the same user lock as project saves.
	opts := pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	err := pgx.BeginTxFunc(ctx, h.store.db, opts, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", uid); err != nil {
			return err
		}
		get := "SELECT id,name,revision,archived FROM datasets WHERE user_id=$1 AND id=$2 FOR UPDATE"
		linked := "SELECT id,name,revision,archived FROM projects WHERE user_id=$1 AND dataset_id=$2 ORDER BY id FOR UPDATE"
		unlink := `UPDATE projects SET dataset_id=NULL, target=target #- '{paths,dataset}',revision=revision+1,updated_at=now() WHERE user_id=$1 AND dataset_id=$2`
		remove := "DELETE FROM datasets WHERE user_id=$1 AND id=$2"
		if kind == environments {
			get = "SELECT id,name,revision,archived FROM environments WHERE user_id=$1 AND id=$2 FOR UPDATE"
			linked = "SELECT id,name,revision,archived FROM projects WHERE user_id=$1 AND environment_id=$2 ORDER BY id FOR UPDATE"
			unlink = `UPDATE projects SET environment_id=NULL, target=target #- '{paths,environment}',revision=revision+1,updated_at=now() WHERE user_id=$1 AND environment_id=$2`
			remove = "DELETE FROM environments WHERE user_id=$1 AND id=$2"
		}
		a := &out.Resource
		if err := tx.QueryRow(ctx, get, uid, id).Scan(&a.ID, &a.Name, &a.Revision, &a.Archived); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, linked, uid, id)
		if err != nil {
			return err
		}
		var p reference
		if _, err = pgx.ForEachRow(rows, []any{&p.ID, &p.Name, &p.Revision, &p.Archived}, func() error { out.Projects = append(out.Projects, p); return nil }); err != nil {
			return err
		}
		key := fingerprint(uid, kind, out)
		if req.Confirm == "" {
			out.Confirm = key
			return nil
		}
		if req.Confirm != key {
			return errStale
		}
		if _, err = tx.Exec(ctx, unlink, uid, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, remove, uid, id)
		out.Deleted = true
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, 404, "资源不存在")
	case errors.Is(err, errStale):
		fail(w, 409, "资源或关联项目已变化，请重新核对")
	case err != nil:
		h.unavailable(w, err)
	default:
		respond(w, 200, out)
	}
}
