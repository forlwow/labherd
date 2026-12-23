package workspace

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/controller/registry"
	"github.com/forlwow/labherd/internal/runner"
)

var (
	errOffline = errors.New("runner unavailable")
	errBusy    = errors.New("runner busy")
	errTarget  = errors.New("invalid target")
	errPreview = errors.New("invalid preview")
	gpuPattern = regexp.MustCompile("^GPU-[a-fA-F0-9-]{1,64}$")
)

func (h *handler) runnerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBusy):
		fail(w, 409, "已有运行中的实例或任务，请稍后重试")
	case errors.Is(err, errOffline):
		fail(w, 409, "个人 Runner 离线，请在开发机启动 labherd runner")
	case errors.Is(err, errLegacy):
		fail(w, 409, "请升级个人 Runner 后重新连接，旧版无法应用完整的代码排除规则")
	case errors.Is(err, errTarget):
		fail(w, 400, "请检查节点、GPU 和 Runner 已授权的磁盘用途")
	case errors.Is(err, errStale):
		fail(w, 409, "项目已更新或归档，请刷新后重试")
	case errors.Is(err, errPreview):
		fail(w, 409, "请先针对当前项目和目标重新预览")
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, 404, "记录不存在")
	case errors.Is(err, errUnauthorized):
		fail(w, 403, "Runner 授权已失效")
	default:
		h.unavailable(w, err)
	}
}

func (h *handler) registerRunner(w http.ResponseWriter, r *http.Request, uid string) {
	var v runner.Registration
	secret := r.Header.Get("X-LabHerd-Runner")
	if !decode(r, &v) || len(secret) != 43 || v.Name == "" || !validText(v.Name, 80) || len(v.Nodes) == 0 || len(v.Nodes) > 128 {
		fail(w, 400, "请提供 Runner 名称和已授权的节点")
		return
	}
	// Negotiate via a header so older Controllers can still decode registration.
	v.Results = v.Execution && r.Header.Get("X-LabHerd-Results") == "1"
	tag, err := h.store.db.Exec(r.Context(), `INSERT INTO runners(user_id,session_id,secret_hash,inventory)
        SELECT user_id,id,$3,$4 FROM sessions WHERE user_id=$1 AND token_hash=$2 AND expires_at>now()
        ON CONFLICT(user_id) DO UPDATE SET id=gen_random_uuid(),session_id=excluded.session_id,
            secret_hash=excluded.secret_hash,inventory=excluded.inventory,updated_at=now()
        WHERE runners.updated_at<now()-interval '30 seconds'`, uid, digest(sessionToken(r)), digest(secret), v)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	if tag.RowsAffected() != 1 {
		h.runnerError(w, errBusy)
		return
	}
	respond(w, 201, map[string]bool{"progress": true, "execution": true, "results": true})
}

const jobFields = "id,state,request,result,created_at"

// A preview belongs to the instance that inspected the source and target. Avoid
// comparing a browser or development machine clock with database timestamps.
const availablePreview = `state='done' AND request->>'action'='preview'
    AND ($1::bigint=0 OR created_at>now()-$1::bigint*interval '1 second')
    AND NOT EXISTS (SELECT 1 FROM preparations used WHERE used.user_id=preparations.user_id
        AND used.request->>'preview_id'=preparations.id::text AND used.state<>'failed')`

func scanJob(row pgx.Row, extra ...any) (runner.Job, error) {
	var j runner.Job
	err := row.Scan(append([]any{&j.ID, &j.State, &j.Request, &j.Result, &j.Created}, extra...)...)
	if j.State == "running" && j.Result != nil {
		j.Progress, j.Result = j.Result.Progress, nil
	}
	return j, err
}

// Serialize requests for an owner. An expired lease can never be reclaimed.
func refresh(ctx context.Context, tx pgx.Tx, uid string) (string, *runner.Registration, error) {
	var id string
	var inv runner.Registration
	if _, err := tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", uid); err != nil {
		return "", nil, err
	}
	err := tx.QueryRow(ctx, `SELECT r.id,r.inventory FROM runners r JOIN sessions s ON s.id=r.session_id
        WHERE r.user_id=$1 AND s.expires_at>now() AND r.updated_at>=now()-interval '30 seconds' FOR UPDATE OF r`, uid).Scan(&id, &inv)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE preparations SET state='failed',result='{"message":"Runner 离线或会话失效，请检查目标后重试"}',updated_at=now()
        WHERE user_id=$1 AND state IN ('queued','running') AND runner_id::text<>$2`, uid, id)
	if id == "" {
		return "", nil, err
	}
	return id, &inv, err
}

func (h *handler) preparations(w http.ResponseWriter, r *http.Request, uid string) {
	view := runner.Overview{Jobs: []runner.Job{}}
	limit := 30
	// Only one personal job can be active. The workspace header needs no history.
	if r.URL.Query().Get("latest") == "1" {
		limit = 1
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		rid, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		view.Runner = inv
		rows, err := tx.Query(ctx, `SELECT `+jobFields+`,runner_id::text=$3 AND `+availablePreview+`
            FROM preparations WHERE user_id=$2 ORDER BY sequence_no DESC LIMIT $4`, int64(h.store.previewTTL/time.Second), uid, rid, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var available bool
			j, err := scanJob(rows, &available)
			if err != nil {
				return err
			}
			if j.Request.StorageWork != nil {
				j.Request.StorageWork.Assets = nil
			}
			j.Confirmable = available
			view.Jobs = append(view.Jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		h.runnerError(w, err)
		return
	}
	respond(w, 200, view)
}

func (h *handler) poll(w http.ResponseWriter, r *http.Request, uid string) {
	var p runner.Poll
	secret := r.Header.Get("X-LabHerd-Runner")
	if !decode(r, &p) || len(secret) != 43 || (p.ID != "" && !idPattern.MatchString(p.ID)) || (p.Result != nil && p.ID == "") ||
		(p.Progress != nil && (p.ID == "" || !p.Progress.Valid() || p.Result != nil || p.Failed || p.Stop)) {
		fail(w, 400, "无效的 Runner 请求")
		return
	}
	ctx := r.Context()
	var job *runner.Job
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		var rid string
		err := tx.QueryRow(ctx, `UPDATE runners r SET updated_at=now() FROM sessions s WHERE r.user_id=$1 AND
            s.id=r.session_id AND s.token_hash=$2 AND r.secret_hash=$3 AND s.expires_at>now()
            AND r.updated_at>=now()-interval '30 seconds' RETURNING r.id`, uid, digest(sessionToken(r)), digest(secret)).Scan(&rid)
		if errors.Is(err, pgx.ErrNoRows) {
			return errUnauthorized
		}
		if err != nil {
			return err
		}
		if p.Stop {
			_, err = tx.Exec(ctx, "DELETE FROM runners WHERE user_id=$1 AND id=$2", uid, rid)
			return err
		}
		if p.ID != "" {
			if p.Progress != nil {
				// Reuse the running row. Final acknowledgement or lease loss replaces this entire value.
				return tx.QueryRow(ctx, `UPDATE preparations SET result=jsonb_build_object('progress',$4::jsonb),updated_at=now()
					WHERE id=$1 AND user_id=$2 AND runner_id=$3 AND state='running' RETURNING id`,
					p.ID, uid, rid, p.Progress).Scan(&p.ID)
			}
			if p.Result == nil {
				return tx.QueryRow(ctx, "SELECT id FROM preparations WHERE id=$1 AND user_id=$2 AND runner_id=$3 AND state='running'", p.ID, uid, rid).Scan(&p.ID)
			}
			state := "done"
			if p.Failed {
				state = "failed"
			}
			rep := p.Result.Inventory
			p.Result.Inventory = nil
			p.Result.Progress = nil
			var work runner.Work
			err = tx.QueryRow(ctx, `UPDATE preparations SET state=$4,result=$5,updated_at=now(),request=request #- '{storage_work,assets}'
                WHERE id=$1 AND user_id=$2 AND runner_id=$3 AND state='running' RETURNING request`, p.ID, uid, rid, state, p.Result).Scan(&work)
			if errors.Is(err, pgx.ErrNoRows) {
				// A response can be lost after commit. Only acknowledge this worker's own completed job.
				return tx.QueryRow(ctx, "SELECT id FROM preparations WHERE id=$1 AND user_id=$2 AND runner_id=$3 AND state=$4", p.ID, uid, rid, state).Scan(&p.ID)
			}
			if err != nil {
				return err
			}
			if rep != nil {
				var removed *runner.Location
				if !p.Failed && work.StorageWork != nil && (work.Action == "clean" || work.Action == "move") {
					removed = work.StorageWork.From
				}
				return saveReport(ctx, tx, uid, rep, removed)
			}
			return nil
		}
		j, err := scanJob(tx.QueryRow(ctx, `UPDATE preparations SET state='running',updated_at=now()
            WHERE user_id=$1 AND runner_id=$2 AND state IN ('queued','running') RETURNING `+jobFields, uid, rid))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var inv runner.Registration
		if err = tx.QueryRow(ctx, "SELECT inventory FROM runners WHERE user_id=$1 AND id=$2", uid, rid).Scan(&inv); err != nil {
			return err
		}
		if j.Request.Action != "check" && !inv.StorageOps {
			_, err = tx.Exec(ctx, `UPDATE preparations SET state='failed',updated_at=now(),result='{"message":"请升级个人 Runner 后重新连接"}' WHERE id=$1`, j.ID)
			return err
		}
		if j.Request.StorageWork != nil {
			j.Request, err = claimStorage(ctx, tx, uid, rid, &inv, j.Request)
			var pinned pinnedError
			if errors.Is(err, errPreview) || errors.Is(err, errTarget) || errors.As(err, &pinned) {
				message := "位置或关联项目已变化，请重新盘点并确认"
				if pinned != nil {
					message = pinned.Error()
				}
				_, err = tx.Exec(ctx, `UPDATE preparations SET state='failed',updated_at=now(),request=request #- '{storage_work,assets}',
					result=jsonb_build_object('message', $2::text) WHERE id=$1`, j.ID, message)
				return err
			}
			if err != nil {
				return err
			}
			job = &j
			return nil
		}
		// A queued operation must not use paths that were edited after submission.
		project, err := readProject(tx.QueryRow(ctx, "SELECT "+projectFields+" FROM projects WHERE id=$1 AND user_id=$2", j.Request.ProjectID, uid))
		if err != nil {
			return err
		}
		if project.Archived || project.Revision != j.Request.Revision || project.SourcePath != j.Request.Source || project.DatasetPath != j.Request.Dataset || project.OutputPath != j.Request.Output || !slices.Equal(project.Inputs, j.Request.Inputs) {
			_, err = tx.Exec(ctx, `UPDATE preparations SET state='failed',updated_at=now(),result='{"message":"项目或关联目录已变化，请重新预览"}' WHERE id=$1`, j.ID)
			return err
		}
		job = &j
		return nil
	})
	if err != nil {
		h.runnerError(w, err)
		return
	}
	respond(w, 200, map[string]any{"job": job})
}

func matchesDirectory(d runner.Directory, purpose, path string) bool {
	return (path == "" || d.Path == path) && validDirectory(d.Path) && (len(d.Uses) == 0 || slices.Contains(d.Uses, purpose))
}

func hasDirectory(dirs []runner.Directory, purpose, path string) bool {
	return slices.ContainsFunc(dirs, func(d runner.Directory) bool {
		return matchesDirectory(d, purpose, path)
	})
}

func (h *handler) validTarget(inv *runner.Registration, t runner.Target) bool {
	if inv == nil || t.Node == "" || (t.GPU != "" && !gpuPattern.MatchString(t.GPU)) {
		return false
	}
	if h.nodes == nil {
		return false
	}
	node, ok := h.nodes.Get(t.Node)
	if !ok || node.Status != registry.StatusOnline || node.SampleStatus != "fresh" {
		return false
	}
	if t.GPU != "" {
		matched := false
		for _, g := range node.GPUs {
			if g.GetUuid() == t.GPU {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, n := range inv.Nodes {
		if n.ID != t.Node {
			continue
		}
		if !hasDirectory(n.Storage, "code", t.Storage) {
			return false
		}
		for use, path := range t.Paths {
			if !slices.Contains([]string{"environment", "dataset", "output", "cache"}, use) || path == "" || !hasDirectory(n.Storage, use, path) {
				return false
			}
		}
		return true
	}
	return false
}

func (h *handler) target(w http.ResponseWriter, r *http.Request, uid string) {
	var data struct {
		Revision int64         `json:"revision"`
		Target   runner.Target `json:"target"`
	}
	id := r.PathValue("id")
	if !idPattern.MatchString(id) || !decode(r, &data) || data.Revision < 1 {
		fail(w, 400, "无效的目标请求")
		return
	}
	ctx := r.Context()
	var saved project
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		_, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		if inv == nil {
			return errOffline
		}
		if !h.validTarget(inv, data.Target) {
			return errTarget
		}
		saved, err = readProject(tx.QueryRow(ctx, "UPDATE projects SET target=$1,revision=revision+1,updated_at=now() WHERE user_id=$2 AND id=$3 AND revision=$4 AND NOT archived RETURNING "+projectFields, data.Target, uid, id, data.Revision))
		if errors.Is(err, pgx.ErrNoRows) {
			return errStale
		}
		return err
	})
	if err != nil {
		h.runnerError(w, err)
		return
	}
	respond(w, 200, saved)
}

func (h *handler) submit(w http.ResponseWriter, r *http.Request, uid string) {
	var req runner.Request
	if !decode(r, &req) || !idPattern.MatchString(req.ProjectID) || req.Revision < 1 ||
		!slices.Contains([]string{"check", "preview", "sync"}, req.Action) ||
		(req.Action == "sync" && !idPattern.MatchString(req.Preview)) || (req.Action != "sync" && req.Preview != "") {
		fail(w, 400, "无效的准备请求")
		return
	}
	ctx := r.Context()
	var job runner.Job
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		rid, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		if inv == nil {
			return errOffline
		}
		if !h.validTarget(inv, req.Target) {
			return errTarget
		}
		p, err := readProject(tx.QueryRow(ctx, "SELECT "+projectFields+" FROM projects WHERE id=$1 AND user_id=$2 FOR SHARE", req.ProjectID, uid))
		if err != nil {
			return err
		}
		if p.Archived || p.Revision != req.Revision {
			return errStale
		}
		if req.Action != "check" && !inv.StorageOps {
			return errLegacy
		}
		work := runner.Work{Request: req, ProjectName: p.Name, Inputs: p.Inputs, Source: p.SourcePath, Dataset: p.DatasetPath, Output: p.OutputPath}
		if req.Action == "sync" {
			prev, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations
                WHERE id=$2 AND user_id=$3 AND runner_id=$4 AND `+availablePreview, int64(h.store.previewTTL/time.Second), req.Preview, uid, rid))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			old := prev.Request
			if prev.Result == nil || old.Action != "preview" || old.ProjectID != p.ID || old.Revision != p.Revision || old.Source != work.Source ||
				!slices.Equal(old.Inputs, work.Inputs) || old.Dataset != work.Dataset || old.Output != work.Output || old.Target.Node != req.Target.Node || old.Target.GPU != req.Target.GPU ||
				old.Target.Storage != req.Target.Storage || !maps.Equal(old.Target.Paths, req.Target.Paths) || prev.Result.Digest == "" || prev.Result.Storage == "" {
				return errPreview
			}
			work.Digest, work.Selected = prev.Result.Digest, prev.Result.Storage
		}
		job, err = scanJob(tx.QueryRow(ctx, `INSERT INTO preparations(user_id,runner_id,project_id,request)
              VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING `+jobFields, uid, rid, p.ID, work))
		if errors.Is(err, pgx.ErrNoRows) {
			return errBusy
		}
		return err
	})
	if err != nil {
		h.runnerError(w, err)
		return
	}
	respond(w, 201, job)
}
