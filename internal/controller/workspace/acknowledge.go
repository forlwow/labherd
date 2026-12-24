package workspace

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

func validPoll(p runner.Poll) bool {
	if p.ID == "" {
		return p.Attempt == 0 && p.Result == nil && p.Progress == nil && p.Control == "" && !p.Failed
	}
	if p.Stop || !idPattern.MatchString(p.ID) {
		return false
	}
	if p.Result == nil {
		return !p.Failed && p.Control == "" && (p.Progress == nil || p.Progress.Valid())
	}
	return p.Progress == nil && (p.Result.Progress == nil || p.Result.Progress.Valid()) &&
		(p.Control == "" || p.Failed && (p.Control == "pause" || p.Control == "cancel" || p.Control == "cleanup_failed"))
}

// A heartbeat never claims another task. Every response, including a retried
// terminal acknowledgement, belongs to exactly one owner, lease and attempt.
func acknowledge(ctx context.Context, tx pgx.Tx, uid, rid string, p runner.Poll) (*runner.Job, error) {
	j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobFields+` FROM preparations
		WHERE id=$1 AND user_id=$2 AND runner_id=$3 FOR UPDATE`, p.ID, uid, rid))
	if err != nil {
		return nil, err
	}
	if p.Attempt != j.Attempt {
		if p.Result != nil && p.Attempt > 0 && p.Attempt < j.Attempt {
			// A resume may have committed before the previous terminal response
			// was delivered. Acknowledge that retry without touching the new work.
			return nil, nil
		}
		return nil, errTransferState
	}
	if p.Result == nil {
		if j.State != "running" {
			return nil, pgx.ErrNoRows
		}
		if p.Progress == nil && j.Resumable && j.Progress != nil && j.Progress.Speed != 0 {
			// No new samples means there is no evidence for the old speed.
			p.Progress = j.Progress
			p.Progress.Speed = 0
		}
		if j.Control != "" && !j.Cleanup && !j.Request.StorageWork.Transfer.Sent {
			if p.Progress != nil {
				j.Progress = p.Progress
			}
			// If the receiver already took over, this pending request arrived
			// too late. Do not turn it into a cleanup claim on lease loss. An
			// earlier, already delivered request still needs its worker's ack.
			t := j.Request.StorageWork.Transfer
			if handedOff(j.Progress) {
				t.Control, j.Control = "", ""
			} else {
				t.Sent = true
			}
			if _, err = writePreparation(ctx, tx, j, rid, "running", &runner.Result{Progress: j.Progress}); err != nil {
				return nil, err
			}
			p.Progress = nil
		}
		if p.Progress != nil {
			if _, err = tx.Exec(ctx, `UPDATE preparations SET result=jsonb_build_object('progress',$2::jsonb),updated_at=now() WHERE id=$1`, j.ID, p.Progress); err != nil {
				return nil, err
			}
			j.Progress = p.Progress
		}
		if j.Control != "" && !handedOff(j.Progress) {
			return &runner.Job{ID: j.ID, State: j.State, Attempt: j.Attempt, Control: j.Control}, nil
		}
		return nil, nil
	}
	state := "done"
	if p.Failed {
		state = "failed"
	}
	switch p.Control {
	case "pause":
		state = "paused"
	case "cancel":
		state = "canceled"
	case "cleanup_failed":
		p.Control = "cancel"
	}
	if j.Resumable && !j.Cleanup && state == "done" && (p.Result.Inventory == nil || p.Result.Shortfall > 0) {
		// Consume the malformed terminal response so a single bad transfer
		// cannot stop the Runner's experiment and file-access loops.
		state = "failed"
		p.Result.Inventory = nil
		p.Result.Message = "副本未确认完成，请检查剩余空间并重新盘点"
	}
	if j.State == state {
		return nil, nil // The first response was lost after commit.
	}
	if j.State != "running" || p.Control != "" && j.Control != p.Control || j.Cleanup && state == "done" {
		return nil, errTransferState
	}
	rep := p.Result.Inventory
	p.Result.Inventory = nil
	cleaning := j.Cleanup || p.Control == "cancel"
	if j.Resumable && state == "failed" && j.Control == "cancel" && p.Control == "" {
		// A late request can race publication. A normal execution failure
		// must remain resumable; no cleanup was attempted.
		t := j.Request.StorageWork.Transfer
		t.State, t.Control = "", ""
	}
	if j.Resumable && (state == "paused" || state == "failed") {
		if p.Result.Progress == nil {
			p.Result.Progress = j.Progress
		}
		if j.Request.Action == "move" && !j.Cleanup && rep == nil && committing(p.Result.Progress) {
			if err := uncertainMove(ctx, tx, uid, j); err != nil {
				return nil, err
			}
			p.Result.Message += "。原副本是否已清理尚未确认，请重新盘点来源和目标"
		}
	} else {
		p.Result.Progress = nil
	}
	if _, err = writePreparation(ctx, tx, j, rid, state, p.Result); err != nil {
		return nil, err
	}
	if rep != nil && state != "paused" && state != "canceled" && !cleaning {
		var removed *runner.Location
		work := j.Request
		if state == "done" && work.StorageWork != nil && (work.Action == "clean" || work.Action == "move") {
			removed = work.StorageWork.From
		}
		return nil, saveReport(ctx, tx, uid, rep, removed)
	}
	return nil, nil
}
