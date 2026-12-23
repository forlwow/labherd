package workspace

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

// The ordinary Runner heartbeat owns the lease. Polling for logs or
// acknowledging a transfer must not renew a revoked execution instance.
func checkRunner(ctx context.Context, tx pgx.Tx, r *http.Request, uid, rid string, inv *runner.Registration) error {
	if inv == nil {
		return errUnauthorized
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runners r JOIN sessions s ON s.id=r.session_id
		WHERE r.user_id=$1 AND r.id=$2 AND r.secret_hash=$3 AND s.token_hash=$4 AND s.expires_at>now())`,
		uid, rid, digest(r.Header.Get("X-LabHerd-Runner")), digest(sessionToken(r))).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errUnauthorized
	}
	if !inv.Execution {
		return errExecution
	}
	return nil
}

func validResultPoll(p runner.ResultPoll) bool {
	if p.ReadsOnly && p.WriteSlots != 0 {
		return false
	}
	if p.ReadSlots < 0 || p.ReadSlots > 16 || p.WriteSlots < 0 || p.WriteSlots > 2 || len(p.Active) > 32 || len(p.Updates) > 32 {
		return false
	}
	for _, id := range p.Active {
		if !idPattern.MatchString(id) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, u := range p.Updates {
		if !idPattern.MatchString(u.ID) || seen[u.ID] || !validText(u.Version, 128) || len(u.Error) > 8192 || strings.ContainsRune(u.Error, 0) {
			return false
		}
		seen[u.ID] = true
		switch u.State {
		case "running":
			if u.Result != nil || u.Error != "" || u.Progress == nil || !u.Progress.Valid() {
				return false
			}
		case "done":
			f := u.Result
			if f == nil || u.Error != "" || u.Progress != nil || len(f.Data) > 256<<10 || len(f.Entries) > 200 || f.NextOffset < 0 ||
				!validText(f.Cursor, 1024) || !validText(f.Version, 128) || f.Conflicts < 0 || len(f.Destination) > 8192 ||
				len(f.Message) > 8192 || strings.ContainsRune(f.Message+f.Destination, 0) ||
				f.Entry != nil && !validFileEntry(*f.Entry) || !allEntriesValid(f.Entries) {
				return false
			}
		case "failed":
			if u.Error == "" || u.Progress != nil || u.Result != nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validFileEntry(e runner.FileEntry) bool {
	return len(e.Name) <= 1024 && e.Size >= 0 && validText(e.Version, 128) &&
		(e.Kind == "file" || e.Kind == "directory" || e.Kind == "other")
}

func allEntriesValid(entries []runner.FileEntry) bool {
	for _, e := range entries {
		if !validFileEntry(e) {
			return false
		}
	}
	return true
}

func saveResult(ctx context.Context, tx pgx.Tx, uid, rid string, u runner.ResultUpdate) error {
	var request runner.FileRequest
	err := tx.QueryRow(ctx, `SELECT request FROM result_tasks WHERE user_id=$1 AND runner_id=$2 AND id=$3
		AND state='running' FOR UPDATE`, uid, rid, u.ID).Scan(&request)
	if errors.Is(err, pgx.ErrNoRows) {
		// Memory-only read, an expired instance, or a committed ack on retry.
		return nil
	}
	if err != nil || u.Version != request.Version {
		return err // Never apply a replayed preview ack to a confirmed write.
	}
	if f := u.Result; f != nil {
		// Runner responses for interactive reads cannot leak into PostgreSQL.
		if f.Data != nil || f.Entries != nil || f.Entry != nil {
			return errRunUpdate
		}
		if request.Version == "" {
			if f.Version == "" {
				return errRunUpdate
			}
			u.State = "ready"
		}
	}
	_, err = tx.Exec(ctx, `UPDATE result_tasks SET state=$2,result=$3,error=$4,progress=$5,updated_at=now() WHERE id=$1`,
		u.ID, u.State, u.Result, u.Error, u.Progress)
	return err
}

func claimResults(ctx context.Context, tx pgx.Tx, uid, rid string, p runner.ResultPoll, view *runner.ResultTasks) error {
	if p.WriteSlots == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT `+resultFields+` FROM result_tasks WHERE user_id=$1 AND runner_id=$2
	    AND state IN ('queued','running') AND NOT (id::text=ANY(COALESCE($3::text[], '{}')))
	    ORDER BY (state='running') DESC,updated_at,id LIMIT $4 FOR UPDATE`, uid, rid, p.Active, p.WriteSlots)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanResult(rows)
		if err != nil {
			return err
		}
		view.Tasks = append(view.Tasks, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range view.Tasks {
		t := &view.Tasks[i]
		run, _, err := resultRun(ctx, tx, uid, t.RunID, t.Request)
		if err != nil {
			return err
		}
		t.Run = &run
		if t.State == "queued" {
			t.State = "running"
			if err := tx.QueryRow(ctx, `UPDATE result_tasks SET state='running',updated_at=now() WHERE id=$1 RETURNING updated_at`, t.ID).Scan(&t.Updated); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *handler) resultPoll(w http.ResponseWriter, r *http.Request, uid string) {
	var p runner.ResultPoll
	if len(r.Header.Get("X-LabHerd-Runner")) != 43 || !decode(r, &p) || !validResultPoll(p) {
		fail(w, 400, "无效的结果任务回报")
		return
	}
	view := runner.ResultTasks{Tasks: []runner.ResultTask{}}
	lease, err := h.pollWrites(r, uid, &p, &view)
	if err != nil {
		h.resultError(w, err)
		return
	}
	view.Tasks = append(view.Tasks, h.reads.poll(uid, lease, p)...)
	respond(w, 200, view)
}

// An idle or read-only poll needs just one unlocked, authenticated lookup.
// If there is durable work, recheck the lease under the normal owner lock
// before accepting any acknowledgement or handing a write to the Runner.
func (h *handler) pollWrites(r *http.Request, uid string, p *runner.ResultPoll, view *runner.ResultTasks) (string, error) {
	var lease string
	var enabled, pending bool
	ctx := r.Context()
	err := h.store.db.QueryRow(ctx, `SELECT r.id,r.inventory @> '{"execution":true,"results":true}',
		EXISTS(SELECT 1 FROM result_tasks t WHERE t.user_id=r.user_id AND t.state IN ('queued','running'))
		FROM runners r JOIN sessions s ON s.id=r.session_id
		WHERE r.user_id=$1 AND r.secret_hash=$2 AND s.token_hash=$3 AND s.expires_at>now()
		AND r.updated_at>=now()-interval '30 seconds'`,
		uid, digest(r.Header.Get("X-LabHerd-Runner")), digest(sessionToken(r))).Scan(&lease, &enabled, &pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errUnauthorized
	}
	if err != nil {
		return "", err
	}
	if !enabled {
		return "", errResults
	}
	if p.ReadsOnly || !pending {
		return lease, nil
	}
	err = h.withResults(ctx, uid, func(tx pgx.Tx, rid string, inv *runner.Registration) error {
		if lease != rid {
			return errUnauthorized
		}
		if err := checkRunner(ctx, tx, r, uid, rid, inv); err != nil {
			return err
		}
		for _, u := range p.Updates {
			if err := saveResult(ctx, tx, uid, rid, u); err != nil {
				return err
			}
			if u.State == "running" && !slices.Contains(p.Active, u.ID) {
				p.Active = append(p.Active, u.ID)
			}
		}
		return claimResults(ctx, tx, uid, rid, *p, view)
	})
	return lease, err
}
