package workspace

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

var (
	errTransferState   = errors.New("transfer has changed")
	errTransferVersion = errors.New("runner does not support transfers")
	errPublishing      = errors.New("transfer committing")
)

// Keep inactive transfers out of the unique active preparation slot. Existing
// installations can downgrade and will see an inactive job and its message.
// Only the Controller may assign the durable transfer metadata in request.
func restoreTransfer(j *runner.Job) {
	if data := j.Request.StorageWork; data != nil && data.Transfer != nil {
		t := data.Transfer
		j.Attempt, j.Control, j.Cleanup = t.Attempt, t.Control, t.State == "cleanup"
		if j.State == "failed" && (t.State == "paused" || t.State == "canceled") {
			j.State = t.State
		}
		j.Resumable = j.State != "done" && j.State != "canceled"
	}
	if j.Result != nil && (j.State == "running" || j.Resumable) {
		j.Progress, j.Result.Progress = j.Result.Progress, nil
		if j.State == "running" || j.State == "queued" {
			j.Result = nil
		}
	}
}

func hideStorageDetails(j *runner.Job) {
	if data := j.Request.StorageWork; data != nil {
		data.Assets, data.Transfer, data.Confirmation = nil, nil, ""
	}
}

func committing(progress *runner.Progress) bool {
	return progress != nil && (progress.Stage == "publish" || progress.Stage == "clean" || progress.Stage == "scan")
}

// Once the target has accepted the complete stream, stopping the sender
// cannot stop a detached verifier or a background writeback.
func handedOff(p *runner.Progress) bool {
	return committing(p) || p != nil && (p.Stage == "received" || p.Stage == "verify" || p.Stage == "memory" || p.Stage == "persist")
}

// If the Runner vanished after publication, removing the old copy may
// already have succeeded. Preserve the observation but do not let it
// authorize further work before a fresh scan.
func uncertainMove(ctx context.Context, tx pgx.Tx, uid string, j runner.Job) error {
	old, _, err := readReport(ctx, tx, uid)
	if err != nil {
		return err
	}
	from := j.Request.StorageWork.From
	for i, loc := range old.Locations {
		if from != nil && loc == *from {
			old.Locations[i].Unverified = true
			_, err = tx.Exec(ctx, `UPDATE storage_reports SET report=$2 WHERE user_id=$1`, uid, old)
			return err
		}
	}
	return nil
}

func targetMount(inv *runner.Registration, w runner.Work) string {
	if w.StorageWork == nil || w.StorageWork.From == nil {
		return ""
	}
	use := w.StorageWork.From.Kind
	if use == "input" {
		use = "dataset"
	}
	for _, n := range inv.Nodes {
		if n.ID == w.Target.Node {
			for _, d := range n.Storage {
				if matchesDirectory(d, use, w.Target.Storage) {
					return d.Mount
				}
			}
		}
	}
	return ""
}

// A move may already have removed the source when a client retries its POST.
// Match all the submitted fields before returning its receipt. Nothing here
// grants permission to make a new copy or to act on a changed location.
func confirmedTransfer(ctx context.Context, tx pgx.Tx, uid string, req storageRequest) (*runner.Job, error) {
	j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations WHERE user_id=$1
		AND request #> '{storage_work,transfer}' IS NOT NULL AND request #>> '{storage_work,confirmation}'=$2`, uid, req.Confirm))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w := j.Request
	from := w.StorageWork.From
	if from == nil || req.Action != w.Action || req.Node != w.Target.Node || req.Root != w.Target.Storage || req.Cache != w.Target.Cache ||
		req.ID != fingerprint(from.Node, from.Path, from.Kind, from.ID)[:24] {
		return nil, errPreview
	}
	hideStorageDetails(&j)
	return &j, nil
}

// Do not merge work merely because two paths match. The source version,
// action, target mount, project references and cache policy must all agree.
func matchingTransfer(ctx context.Context, tx pgx.Tx, uid string, v *storageView, req storageRequest, work runner.Work) (*runner.Job, error) {
	j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations WHERE user_id=$1
		AND state IN ('queued','running','failed') AND request->>'action'=$2
		AND request #> '{storage_work,from}'=$3::jsonb AND request->'target'=$4::jsonb
		AND request #> '{storage_work,transfer}' IS NOT NULL
		AND COALESCE(request #>> '{storage_work,transfer,state}','') NOT IN ('canceled','cleanup')
		ORDER BY (state IN ('queued','running')) DESC,sequence_no DESC LIMIT 1`,
		uid, req.Action, work.StorageWork.From, work.Target))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sw := j.Request.StorageWork
	if !j.Resumable || j.Control == "cancel" || sw.Owner != uid || sw.Transfer.Mount != targetMount(v.Runner, work) {
		return nil, nil
	}
	req.Confirm = sw.Confirmation
	_, _, err = v.plan(req, uid, sw.Transfer.Runner)
	if errors.Is(err, errPreview) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// The caller holds the owner lock and loaded this row under the same owner.
// A new attempt must change the lease and the control state atomically.
func writePreparation(ctx context.Context, tx pgx.Tx, j runner.Job, rid, state string, result *runner.Result) (runner.Job, error) {
	if sw := j.Request.StorageWork; sw != nil {
		sw.Assets = nil // claimStorage always rebuilds the catalog.
		if t := sw.Transfer; t != nil {
			if state != "running" {
				t.Sent = false
			}
			switch state {
			case "paused", "canceled":
				t.State, t.Control = state, ""
				state = "failed"
			case "failed":
				if t.Control == "cancel" {
					t.State = "cleanup"
				}
				t.Control = ""
			case "done":
				t.Control, t.State = "", ""
			}
			if result != nil && result.Progress != nil && state != "running" {
				result.Progress.Speed = 0
			}
		}
	}
	return scanJob(tx.QueryRow(ctx, `UPDATE preparations SET runner_id=COALESCE(NULLIF($2,'')::uuid,runner_id),
		state=$3,request=$4,result=$5,updated_at=now() WHERE id=$1 RETURNING `+jobFields, j.ID, rid, state, j.Request, result))
}

// A replacement may only reclaim transfers that were explicitly confirmed
// for restartable storage. Ordinary sync and preview still lose their lease.
func recoverPreparation(ctx context.Context, tx pgx.Tx, uid, rid string, inv *runner.Registration) error {
	j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations WHERE user_id=$1
		AND state IN ('queued','running') AND runner_id::text<>$2 FOR UPDATE`, uid, rid))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	result := &runner.Result{Progress: j.Progress}
	state := "failed"
	switch {
	case !j.Resumable:
		result.Message = "Runner 离线或会话失效，请检查目标后重试"
		result.Progress = nil
	case j.State == "running" && j.Request.Action == "move" && !j.Cleanup && committing(j.Progress):
		if err := uncertainMove(ctx, tx, uid, j); err != nil {
			return err
		}
		result.Message = "移动发布或清理期间失联，原副本是否已清理尚未确认，请重新盘点来源和目标"
		j.Request.StorageWork.Transfer.Control = ""
	case j.Control == "pause":
		state, result.Message = "paused", runner.ErrPause.Error()
	case inv != nil && !inv.Transfers:
		result.Message = "请升级个人 Runner 后恢复传输或取消清理"
	case inv == nil && j.State == "queued":
		return nil
	default:
		state = "queued"
		if j.Control == "cancel" {
			j.Request.StorageWork.Transfer.State = "cleanup"
		}
		if inv != nil {
			j.Request.StorageWork.Transfer.Attempt++
		}
	}
	// An obsolete Runner must not be able to acknowledge the new lease.
	_, err = writePreparation(ctx, tx, j, rid, state, result)
	return err
}

func (h *handler) controlTransfer(w http.ResponseWriter, r *http.Request, uid string) {
	id, action := r.PathValue("id"), r.PathValue("action")
	var req struct {
		Attempt uint64 `json:"attempt"`
	}
	if !idPattern.MatchString(id) || !decode(r, &req) || action != "pause" && action != "resume" && action != "cancel" {
		fail(w, 400, "请检查传输编号和操作")
		return
	}
	ctx := r.Context()
	var job runner.Job
	err := pgx.BeginTxFunc(ctx, h.store.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		rid, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations WHERE user_id=$1 AND id=$2 FOR UPDATE`, uid, id))
		if err != nil {
			return err
		}
		if req.Attempt != 0 && j.Attempt != req.Attempt {
			return errTransferState
		}
		job, err = changeTransfer(ctx, tx, uid, rid, inv, j, action)
		return err
	})
	var pinned pinnedError
	switch {
	case errors.As(err, &pinned):
		fail(w, 409, pinned.Error())
	case errors.Is(err, errPreview):
		fail(w, 409, "来源、目标挂载或关联项目已变化，请重新盘点并确认")
	case err != nil:
		h.runnerError(w, err)
	default:
		hideStorageDetails(&job)
		respond(w, 200, job)
	}
}

func changeTransfer(ctx context.Context, tx pgx.Tx, uid, rid string, inv *runner.Registration, j runner.Job, action string) (runner.Job, error) {
	if j.Control == action || action == "pause" && j.State == "paused" || action == "cancel" && j.State == "canceled" {
		return j, nil
	}
	if !j.Resumable || j.Control != "" || j.Cleanup && action != "cancel" {
		return runner.Job{}, errTransferState
	}
	t := j.Request.StorageWork.Transfer
	result := &runner.Result{Progress: j.Progress}
	if j.State == "queued" || j.State == "running" {
		if action == "resume" {
			return j, nil
		}
		if j.State == "running" && handedOff(j.Progress) {
			return runner.Job{}, errPublishing
		}
		if action == "pause" && j.State == "queued" {
			result.Message = runner.ErrPause.Error()
			return writePreparation(ctx, tx, j, rid, "paused", result)
		}
		t.Control = action
		if j.State == "queued" && action == "cancel" {
			t.State = "cleanup"
		}
		return writePreparation(ctx, tx, j, rid, j.State, result)
	}
	if action == "pause" {
		return runner.Job{}, errTransferState
	}
	if inv != nil && !inv.Transfers {
		return runner.Job{}, errTransferVersion
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM preparations WHERE user_id=$1 AND state IN ('queued','running'))`, uid).Scan(&busy); err != nil {
		return runner.Job{}, err
	}
	if busy {
		return runner.Job{}, errBusy
	}
	if action == "cancel" {
		t.State, t.Control = "cleanup", "cancel"
	} else {
		if inv == nil {
			return runner.Job{}, errOffline
		}
		if _, err := claimStorage(ctx, tx, uid, rid, inv, j.Request); err != nil {
			return runner.Job{}, err
		}
		t.State = ""
		if result.Progress != nil && handedOff(result.Progress) {
			// This is a new attempt, not an in-flight commit of the old one.
			result.Progress = &runner.Progress{Stage: "resume"}
		}
	}
	t.Attempt++
	return writePreparation(ctx, tx, j, rid, "queued", result)
}
