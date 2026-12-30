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
	errExecution  = errors.New("runner execution disabled")
	errRunInput   = errors.New("invalid experiment")
	errRunPreview = errors.New("experiment changed")
	errGPU        = errors.New("gpu not verified")
	errRunUpdate  = errors.New("invalid experiment report")
	errRunInUse   = errors.New("experiment already confirmed")
)

func (h *handler) runError(w http.ResponseWriter, err error) {
	var sqlErr *pgconn.PgError
	switch {
	case errors.Is(err, errExecution):
		fail(w, 409, "当前 Runner 未启用实验执行，请在开发机用 --execute 明确授权")
	case errors.Is(err, errRunInput):
		fail(w, 400, "请核对实验项目、启动命令、单张 GPU 和工作目录")
	case errors.Is(err, errRunPreview):
		fail(w, 409, "预览未就绪、已失效或关联资源已变化，请重新预览")
	case errors.Is(err, errRunInUse):
		fail(w, 409, "实验已确认运行，请刷新后再决定是否停止")
	case errors.Is(err, errGPU):
		fail(w, 409, "GPU 或进程采样不可用，请等待新的有效采样")
	case errors.Is(err, errRunUpdate):
		fail(w, 400, "无效的实验状态或执行计划")
	case errors.As(err, &sqlErr) && sqlErr.ConstraintName == "uq_runs_active_device":
		fail(w, 409, "该 GPU 已分配给其他实验，请先核对状态或另选显卡")
	default:
		h.runnerError(w, err)
	}
}

// The frozen submission, validated plan and changing observations are kept
// separate. No heartbeat can alter the command or resource binding.
const runFields = `spec,id,runner_id,project_binding,plan,status,state,cancel_requested,
	confirmed_at,created_at,updated_at,started_at,finished_at,name,note`

type storedRun struct {
	runner.Run
	rid, binding string
	confirmed    *time.Time
}

func scanRun(row pgx.Row) (storedRun, error) {
	var v storedRun
	var u runner.RunUpdate
	err := row.Scan(&v.Run, &v.ID, &v.rid, &v.binding, &v.Plan, &u, &v.State, &v.CancelRequested,
		&v.confirmed, &v.Created, &v.Updated, &v.Started, &v.Finished, &v.Name, &v.Note)
	v.Confirmed = v.confirmed != nil
	v.Diagnosis, v.LastOutput = u.Diagnosis, u.LastOutput
	v.Message, v.Progress, v.Container = u.Message, u.Progress, u.Container
	v.ExitCode, v.Operator, v.OutputPath = u.ExitCode, u.Operator, u.OutputPath
	return v, err
}

// All run mutations serialize with project saves, Runner replacement and
// destructive storage requests. The runner/poll lease remains independent.
func (h *handler) withRuns(ctx context.Context, uid string, fn func(pgx.Tx, string, *runner.Registration) error) error {
	return pgx.BeginTxFunc(ctx, h.store.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		rid, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		// Never classify a detached container as failed. Preserve the timestamp
		// of the last observation and retain the device and file references.
		_, err = tx.Exec(ctx, `UPDATE runs SET
			state=CASE WHEN confirmed_at IS NULL THEN 'failed' ELSE 'unknown' END,
			finished_at=CASE WHEN confirmed_at IS NULL THEN now() END,
			status=(status-'progress') || jsonb_build_object('message', CASE WHEN confirmed_at IS NULL
				THEN '预览已失效，请重新预览' ELSE 'Runner 失联，请等待重新核实目标容器' END)
			WHERE user_id=$1 AND finished_at IS NULL AND state<>'unknown' AND
			(runner_id::text<>$2 OR (state='ready' AND $3::bigint>0 AND updated_at<=now()-$3::bigint*interval '1 second'))`,
			uid, rid, int64(h.store.previewTTL/time.Second))
		if err != nil {
			return err
		}
		return fn(tx, rid, inv)
	})
}

func listRuns(ctx context.Context, tx pgx.Tx, uid string, forRunner bool) ([]runner.Run, error) {
	rows, err := tx.Query(ctx, `SELECT `+runFields+` FROM runs
		WHERE user_id=$1 AND ((finished_at IS NULL AND (NOT $2 OR state<>'ready'))
			OR (NOT $2 AND id IN (SELECT id FROM runs WHERE user_id=$1 AND finished_at IS NOT NULL
					ORDER BY finished_at DESC LIMIT 30))) ORDER BY created_at DESC`, uid, forRunner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runner.Run{}
	for rows.Next() {
		v, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		if !forRunner {
			v.Locations = nil
		}
		out = append(out, v.Run)
	}
	return out, rows.Err()
}

func (h *handler) runs(w http.ResponseWriter, r *http.Request, uid string) {
	view := runner.Runs{Results: true}
	filter, ok := historyQuery(r.URL.Query())
	if !ok {
		fail(w, http.StatusBadRequest, "请检查实验筛选条件、时间和分页范围")
		return
	}
	ctx := r.Context()
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, _ string, inv *runner.Registration) error {
		var err error
		view.Runner = inv
		if filter != nil {
			return filter.list(ctx, tx, uid, &view)
		}
		view.Runs, err = listRuns(ctx, tx, uid, false)
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	respond(w, 200, view)
}

func readRun(ctx context.Context, tx pgx.Tx, uid, id string) (storedRun, error) {
	if !idPattern.MatchString(id) {
		return storedRun{}, pgx.ErrNoRows
	}
	return scanRun(tx.QueryRow(ctx, `SELECT `+runFields+` FROM runs WHERE user_id=$1 AND id=$2 FOR UPDATE`, uid, id))
}

func (h *handler) run(w http.ResponseWriter, r *http.Request, uid string) {
	ctx := r.Context()
	var v storedRun
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
		var err error
		v, err = readRun(ctx, tx, uid, r.PathValue("id"))
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	v.Locations = nil
	respond(w, 200, v.Run)
}

// Read the revisions of shared assets under lock. Editing a linked environment
// does not bump projects.revision, even if it changes which files would run.
func runSpec(ctx context.Context, tx pgx.Tx, uid string, req runner.RunRequest) (runner.Run, string, error) {
	var v runner.Run
	p, err := readProject(tx.QueryRow(ctx, "SELECT "+projectFields+" FROM projects WHERE id=$1 AND user_id=$2 FOR SHARE", req.ProjectID, uid))
	if err != nil {
		return v, "", err
	}
	if p.Archived || req.Revision != p.Revision {
		return v, "", errStale
	}
	var envRev, dataRev int64
	datasetName := path.Base(p.DatasetPath)
	if *p.EnvironmentID != "" {
		err = tx.QueryRow(ctx, "SELECT name,revision FROM environments WHERE user_id=$1 AND id=$2 FOR SHARE", uid, *p.EnvironmentID).Scan(&p.Environment, &envRev)
		if err != nil {
			return v, "", err
		}
	}
	if *p.DatasetID != "" {
		err = tx.QueryRow(ctx, "SELECT name,path,revision FROM datasets WHERE user_id=$1 AND id=$2 FOR SHARE", uid, *p.DatasetID).Scan(&datasetName, &p.DatasetPath, &dataRev)
		if err != nil {
			return v, "", err
		}
	}
	if pathConflict(p.SourcePath, p.DatasetPath, p.OutputPath) != nil || !validInputs(p.Inputs, p.SourcePath, p.DatasetPath, p.OutputPath) {
		return v, "", errRunInput
	}
	v.Owner, v.Environment, v.Argv, v.Command, v.Hold = uid, p.Environment, req.Argv, req.Command, req.Hold
	if len(req.Argv) == 0 && v.Command == "" {
		v.Command = p.Command
	}
	if strings.TrimSpace(v.Command) == "" && len(req.Argv) == 0 {
		return v, "", errRunInput
	}
	v.Work = runner.Work{
		Request:     runner.Request{ProjectID: p.ID, Revision: p.Revision, Target: req.Target, Action: "run"},
		ProjectName: p.Name, Source: p.SourcePath, Inputs: p.Inputs, Dataset: p.DatasetPath, Output: p.OutputPath,
	}
	add := func(kind, id, name, source string) {
		if source == "" {
			return
		}
		if id == "" {
			id = fingerprint(kind, source)
		}
		v.Assets = append(v.Assets, runner.Asset{Kind: kind, ID: id, Name: name, Source: source})
	}
	add("environment", *p.EnvironmentID, p.Environment, p.Environment)
	add("dataset", *p.DatasetID, datasetName, p.DatasetPath)
	for _, input := range p.Inputs {
		add("input", "", path.Base(input), input)
	}
	return v, fingerprint(p, envRev, dataRev), nil
}

func (h *handler) previewRun(w http.ResponseWriter, r *http.Request, uid string) {
	var req runner.RunRequest
	if !decode(r, &req) || !idPattern.MatchString(req.ProjectID) || req.Revision < 1 ||
		!validText(req.Name, 80) || !validText(req.Command, 2048) || req.Argv != nil && (req.Command != "" || !runner.ValidArgv(req.Argv)) ||
		req.Target.GPU == "" || req.Target.Storage == "" {
		h.runError(w, errRunInput)
		return
	}
	ctx := r.Context()
	var v storedRun
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, rid string, inv *runner.Registration) error {
		if inv == nil {
			return errOffline
		}
		if !inv.Execution {
			return errExecution
		}
		if req.Target.Cache != "" && !inv.Transfers {
			return errTransferVersion
		}
		if !h.validTarget(inv, req.Target) {
			return errTarget
		}
		spec, binding, err := runSpec(ctx, tx, uid, req)
		if err != nil {
			return err
		}
		rep, _, err := readReport(ctx, tx, uid)
		if err != nil {
			return err
		}
		for _, loc := range rep.Locations {
			if loc.Unverified {
				continue
			}
			if loc.Kind == "code" && loc.ID == req.ProjectID && loc.Node == req.Target.Node && loc.Root == req.Target.Storage && loc.Current {
				spec.Locations = append(spec.Locations, loc)
			}
			for _, a := range spec.Assets {
				if loc.ID == a.ID && loc.Kind == a.Kind && loc.Source == a.Source {
					spec.Locations = append(spec.Locations, loc)
				}
			}
		}
		v, err = scanRun(tx.QueryRow(ctx, `INSERT INTO runs(user_id,project_id,runner_id,project_binding,spec,name)
			VALUES($1,$2,$3,$4,$5,$6) RETURNING `+runFields, uid, req.ProjectID, rid, binding, spec, strings.TrimSpace(req.Name)))
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	v.Locations = nil
	respond(w, 201, v.Run)
}

func (h *handler) confirmRun(w http.ResponseWriter, r *http.Request, uid string) {
	if !decode(r, &struct{}{}) {
		h.runError(w, errRunInput)
		return
	}
	ctx := r.Context()
	var v storedRun
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, rid string, inv *runner.Registration) error {
		var err error
		v, err = readRun(ctx, tx, uid, r.PathValue("id"))
		if err != nil || v.confirmed != nil {
			return err
		}
		if v.State != "ready" || v.Plan == nil || v.Plan.Shortfall != 0 || v.rid != rid {
			return errRunPreview
		}
		if inv == nil || !inv.Execution {
			return errExecution
		}
		t := v.Work.Target
		if t.Cache != "" && !inv.Transfers {
			return errTransferVersion
		}
		if !h.validTarget(inv, t) {
			return errTarget
		}
		node, ok := h.nodes.Get(t.Node)
		if !ok || node.ProcessesStatus != "fresh" || node.GPUStates[t.GPU].Load == "" {
			return errGPU
		}
		_, binding, err := runSpec(ctx, tx, uid, runner.RunRequest{ProjectID: v.Work.ProjectID, Revision: v.Work.Revision, Target: t, Command: v.Command, Argv: v.Argv, Hold: v.Hold})
		if err != nil {
			return err
		}
		if binding != v.binding {
			return errRunPreview
		}
		if err = checkPendingCleanup(ctx, tx, v.Run); err != nil {
			return err
		}
		v, err = scanRun(tx.QueryRow(ctx, `UPDATE runs SET state='preparing',confirmed_at=now(),updated_at=now(),status='{}'
			WHERE id=$1 AND user_id=$2 RETURNING `+runFields, v.ID, uid))
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	v.Locations = nil
	respond(w, 200, v.Run)
}

func (h *handler) cancelRun(w http.ResponseWriter, r *http.Request, uid string) {
	var input struct {
		PreviewOnly bool `json:"preview_only"`
	}
	if !decode(r, &input) {
		h.runError(w, errRunInput)
		return
	}
	ctx := r.Context()
	var v storedRun
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, _ string, _ *runner.Registration) error {
		var err error
		v, err = readRun(ctx, tx, uid, r.PathValue("id"))
		if err != nil {
			return err
		}
		if input.PreviewOnly && v.confirmed != nil {
			return errRunInUse
		}
		if v.Finished != nil || v.CancelRequested {
			return nil
		}
		if v.confirmed == nil {
			v, err = scanRun(tx.QueryRow(ctx, `UPDATE runs SET state='canceled',finished_at=now(),updated_at=now(),status='{}'
				WHERE id=$1 AND user_id=$2 RETURNING `+runFields, v.ID, uid))
		} else {
			v, err = scanRun(tx.QueryRow(ctx, `UPDATE runs SET cancel_requested=true
				WHERE id=$1 AND user_id=$2 RETURNING `+runFields, v.ID, uid))
		}
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	v.Locations = nil
	respond(w, 200, v.Run)
}
