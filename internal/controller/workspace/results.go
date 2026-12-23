package workspace

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/forlwow/labherd/internal/runner"
)

var (
	errResults     = errors.New("result access not enabled")
	errResultClaim = errors.New("result preview changed")
	errResultState = errors.New("experiment has no confirmed result area")
	errResultBusy  = errors.New("too many pending result reads")
)

func (h *handler) resultError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errResults):
		fail(w, 409, "请升级个人 Runner 并启用 --execute，再查看实验结果")
	case errors.Is(err, errResultClaim):
		fail(w, 409, "预览未就绪、已变更或目标有冲突，请重新核对后再确认")
	case errors.Is(err, errResultState):
		fail(w, 409, "只可访问已确认实验，清理还需确认实验已经结束")
	case errors.Is(err, errResultBusy):
		fail(w, 429, "正在读取的文件过多，请稍后重试")
	case errors.As(err, &pgErr) && pgErr.ConstraintName == "uq_result_tasks_active_run_id":
		fail(w, 409, "该实验已有结果操作，请等待完成后再试")
	default:
		h.runError(w, err)
	}
}

// Reject ambiguous paths and option combinations before giving a request to
// the Runner. The host independently checks directory FDs and mount identity.
func validFileRequest(req runner.FileRequest) bool {
	if req.Version != "" || req.Area != "" && req.Area != "logs" && req.Area != "output" ||
		len(req.Path) > 4096 || !validText(req.Path, 4096) || req.Path != "" && (path.IsAbs(req.Path) ||
		req.Path != path.Clean(req.Path) || req.Path == "." || req.Path == ".." || strings.HasPrefix(req.Path, "../")) ||
		req.Limit < 0 || req.Offset < 0 || req.Tail < 0 || len(req.Cursor) > 1024 || !validText(req.Cursor, 1024) ||
		req.Action != "pull" && req.Overwrite {
		return false
	}
	if req.Action == "read" {
		return req.Path != "" && req.Limit <= 256<<10 && req.Tail <= 10000 && (req.Offset == 0 || req.Tail == 0)
	}
	if req.Offset != 0 || req.Tail != 0 {
		return false
	}
	if req.Action == "files" {
		return req.Limit <= 200
	}
	if req.Limit != 0 || req.Cursor != "" {
		return false
	}
	return req.Action == "stat" || req.Action == "pull" || req.Action == "clean" && req.Path == "" && req.Area == ""
}

const resultFields = `id,run_id,request,state,result,progress,error,created_at,updated_at`

func scanResult(row pgx.Row) (runner.ResultTask, error) {
	var t runner.ResultTask
	err := row.Scan(&t.ID, &t.RunID, &t.Request, &t.State, &t.Result, &t.Progress, &t.Error, &t.Created, &t.Updated)
	return t, err
}

func (h *handler) withResults(ctx context.Context, uid string, fn func(pgx.Tx, string, *runner.Registration) error) error {
	return h.withRuns(ctx, uid, func(tx pgx.Tx, rid string, inv *runner.Registration) error {
		// Never retry writes under a different Runner. A user can verify files
		// and submit a fresh version-bound preview using the replacement.
		_, err := tx.Exec(ctx, `UPDATE result_tasks SET state='failed',updated_at=now(),progress=NULL,
			error=CASE WHEN runner_id::text<>$2 THEN 'Runner 已离线，请核对文件后重新预览' ELSE '预览已失效，请重新预览' END
			WHERE user_id=$1 AND state IN ('queued','running','ready')
			AND (runner_id::text<>$2 OR (state='ready' AND $3::bigint>0 AND updated_at<=now()-$3*interval '1 second'))`,
			uid, rid, int64(h.store.previewTTL/time.Second))
		if err != nil {
			return err
		}
		return fn(tx, rid, inv)
	})
}

type resultReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Return only the identity and frozen paths required by the result helper.
// Interactive log reads must not lock or copy the entire experimental plan,
// the inventory, the command or the training inputs on every chunk.
func resultRun(ctx context.Context, db resultReader, uid, id string, req runner.FileRequest) (runner.Run, string, error) {
	if !idPattern.MatchString(id) {
		return runner.Run{}, "", pgx.ErrNoRows
	}
	v := runner.Run{Plan: &runner.RunPlan{}}
	var lease string
	var enabled bool
	err := db.QueryRow(ctx, `SELECT u.id,u.user_id,u.project_id,u.spec #>> '{work,source_path}',u.spec #> '{work,target}',
		u.confirmed_at IS NOT NULL,u.state,u.finished_at,COALESCE(u.status->>'container',''),
		COALESCE(u.status->>'output_path',''),COALESCE(u.plan->>'output_path',''),
		COALESCE(r.id::text,''),COALESCE(r.inventory @> '{"execution":true,"results":true}',false)
		FROM runs u LEFT JOIN (runners r JOIN sessions s ON s.id=r.session_id AND s.expires_at>now())
		ON r.user_id=u.user_id AND r.updated_at>=now()-interval '30 seconds'
		WHERE u.user_id=$1 AND u.id=$2`, uid, id).
		Scan(&v.ID, &v.Owner, &v.Work.ProjectID, &v.Work.Source, &v.Work.Target, &v.Confirmed, &v.State, &v.Finished,
			&v.Container, &v.OutputPath, &v.Plan.OutputPath, &lease, &enabled)
	if err != nil {
		return runner.Run{}, "", err
	}
	if !v.Confirmed || v.Plan.OutputPath == "" || req.Action == "clean" && !terminalRun(v.State) {
		return runner.Run{}, "", errResultState
	}
	if lease == "" {
		return runner.Run{}, "", errOffline
	}
	if !enabled {
		return runner.Run{}, "", errResults
	}
	return v, lease, nil
}

func (h *handler) submitResult(w http.ResponseWriter, r *http.Request, uid string) {
	var req runner.FileRequest
	if !decode(r, &req) || !validFileRequest(req) {
		fail(w, 400, "请核对输出区域、相对路径和读取范围")
		return
	}
	var task runner.ResultTask
	ctx := r.Context()
	id := r.PathValue("id")
	var err error
	if !req.Durable() {
		var run runner.Run
		var lease string
		run, lease, err = resultRun(ctx, h.store.db, uid, id, req)
		if err == nil {
			task, err = h.reads.enqueue(uid, lease, run, req)
		}
	} else {
		err = h.withResults(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
			run, rid, err := resultRun(ctx, tx, uid, id, req)
			if err != nil {
				return err
			}
			task, err = scanResult(tx.QueryRow(ctx, `INSERT INTO result_tasks(user_id,run_id,runner_id,request)
				VALUES($1,$2,$3,$4) RETURNING `+resultFields, uid, run.ID, rid, req))
			return err
		})
	}
	if err != nil {
		h.resultError(w, err)
		return
	}
	respond(w, 201, task)
}

func (h *handler) result(w http.ResponseWriter, r *http.Request, uid string) {
	id := r.PathValue("id")
	if !idPattern.MatchString(id) {
		h.resultError(w, pgx.ErrNoRows)
		return
	}
	if task, ok := h.reads.get(uid, id); ok {
		respond(w, 200, task)
		return
	}
	var task runner.ResultTask
	ctx := r.Context()
	err := h.withResults(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
		var err error
		task, err = scanResult(tx.QueryRow(ctx, `SELECT `+resultFields+` FROM result_tasks WHERE user_id=$1 AND id=$2`, uid, id))
		return err
	})
	if err != nil {
		h.resultError(w, err)
		return
	}
	respond(w, 200, task)
}

func (h *handler) results(w http.ResponseWriter, r *http.Request, uid string) {
	id := r.URL.Query().Get("run_id")
	if id != "" && !idPattern.MatchString(id) {
		fail(w, 400, "无效的实验编号")
		return
	}
	ctx := r.Context()
	view := runner.ResultTasks{Tasks: []runner.ResultTask{}}
	err := h.withResults(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
		rows, err := tx.Query(ctx, `SELECT `+resultFields+` FROM result_tasks WHERE user_id=$1 AND ($2='' OR run_id=NULLIF($2,'')::uuid)
			AND (state IN ('queued','running') OR id IN (SELECT id FROM result_tasks WHERE user_id=$1
			AND ($2='' OR run_id=NULLIF($2,'')::uuid) ORDER BY updated_at DESC,id DESC LIMIT 30)) ORDER BY updated_at DESC,id DESC`, uid, id)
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
		return rows.Err()
	})
	if err != nil {
		h.resultError(w, err)
		return
	}
	respond(w, 200, view)
}

func (h *handler) confirmResult(w http.ResponseWriter, r *http.Request, uid string) {
	id := r.PathValue("id")
	var input *struct{}
	if !idPattern.MatchString(id) || !decode(r, &input) || input == nil {
		fail(w, 400, "请检查结果预览编号")
		return
	}
	var t runner.ResultTask
	ctx := r.Context()
	err := h.withResults(ctx, uid, func(tx pgx.Tx, rid string, _ *runner.Registration) error {
		var err error
		t, err = scanResult(tx.QueryRow(ctx, `SELECT `+resultFields+` FROM result_tasks WHERE user_id=$1 AND id=$2 FOR UPDATE`, uid, id))
		if err != nil || t.Request.Version != "" {
			return err // A committed confirmation is idempotent, including after completion.
		}
		if t.State != "ready" || t.Result == nil || t.Result.Version == "" || t.Result.Conflicts > 0 && !t.Request.Overwrite {
			return errResultClaim
		}
		if _, _, err = resultRun(ctx, tx, uid, t.RunID, t.Request); err != nil {
			return err
		}
		t.Request.Version = t.Result.Version
		t, err = scanResult(tx.QueryRow(ctx, `UPDATE result_tasks SET request=$4,state='queued',updated_at=now(),result=NULL
			WHERE user_id=$1 AND id=$2 AND runner_id=$3 RETURNING `+resultFields, uid, id, rid, t.Request))
		return err
	})
	if err != nil {
		h.resultError(w, err)
		return
	}
	respond(w, 200, t)
}
