package workspace

import (
	"context"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

// Only an execution-enabled instance may receive commands. Unlike the ordinary
// preparation heartbeat, this poll cannot extend a lease that has been lost.
func (h *handler) runPoll(w http.ResponseWriter, r *http.Request, uid string) {
	var poll runner.RunPoll
	secret := r.Header.Get("X-LabHerd-Runner")
	if !decode(r, &poll) || len(secret) != 43 {
		h.runError(w, errRunUpdate)
		return
	}
	ctx := r.Context()
	var view runner.Runs
	err := h.withRuns(ctx, uid, func(tx pgx.Tx, rid string, inv *runner.Registration) error {
		if inv == nil {
			return errUnauthorized
		}
		var authenticated bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runners r JOIN sessions s ON s.id=r.session_id
			WHERE r.user_id=$1 AND r.id=$2 AND r.secret_hash=$3 AND s.token_hash=$4 AND s.expires_at>now())`,
			uid, rid, digest(secret), digest(sessionToken(r))).Scan(&authenticated); err != nil {
			return err
		}
		if !authenticated {
			return errUnauthorized
		}
		if !inv.Execution {
			return errExecution
		}
		for _, u := range poll.Updates {
			if err := applyRunUpdate(ctx, tx, uid, rid, u); err != nil {
				return err
			}
		}
		// A replacement can only reconcile an unknown run. Never send it a
		// fresh launch command for an experiment a previous instance handled.
		if _, err := tx.Exec(ctx, `UPDATE runs SET runner_id=$2 WHERE user_id=$1 AND state='unknown' AND runner_id<>$2`, uid, rid); err != nil {
			return err
		}
		var err error
		view.Runner = inv
		view.Runs, err = listRuns(ctx, tx, uid, true)
		return err
	})
	if err != nil {
		h.runError(w, err)
		return
	}
	respond(w, 200, view)
}

func validRunPlan(r runner.Run, p *runner.RunPlan) bool {
	t := r.Work.Target
	root := func(kind string) string {
		if kind == "input" {
			kind = "dataset"
		}
		if dir := t.Paths[kind]; dir != "" {
			return dir
		}
		return t.Storage
	}
	if p == nil || !runner.ValidArgv(p.Argv) || len(r.Argv) > 0 && !slices.Equal(r.Argv, p.Argv) ||
		p.Digest == "" || p.SyncDigest == "" || p.ImageID == "" || p.Binding == "" || !idPattern.MatchString(p.SnapshotID) ||
		p.Shortfall != 0 || len(r.Assets) != len(p.Inputs) || p.OutputPath != path.Join(root("output"), ".labherd", "runs", r.ID, "output") {
		return false
	}
	seen := map[string]bool{}
	for _, input := range p.Inputs {
		a := input.From
		key := a.Kind + ":" + a.ID
		if seen[key] || input.Content == "" || !validDirectory(input.Dest) || input.Root != root(a.Kind) ||
			!idPattern.MatchString(input.CopyID) || a.Unverified ||
			!slices.ContainsFunc(r.Assets, func(item runner.Asset) bool { return item.Kind == a.Kind && item.ID == a.ID && item.Source == a.Source }) {
			return false
		}
		if !input.Copy && (a.Copy != input.CopyID || a.Node != t.Node || a.Root != input.Root) {
			return false
		}
		seen[key] = true
	}
	return true
}

func terminalRun(state string) bool {
	return state == "succeeded" || state == "failed" || state == "canceled"
}

// The Runner may finish between observations, skip setup phases, or discover
// a completed container after reconnecting. Recovery never transitions back to
// a launchable phase, and a success must include a confirmed zero exit code.
func validRunUpdate(v storedRun, u runner.RunUpdate) bool {
	if u.Started != nil && (v.confirmed == nil || u.Container == "" || u.Started.IsZero() || (u.State != "running" && !terminalRun(u.State) && u.State != "unknown")) ||
		u.Finished != nil && (u.Started == nil || u.Finished.Before(*u.Started) || !terminalRun(u.State)) {
		return false
	}
	if u.Progress != nil && !u.Progress.Valid() || strings.ContainsRune(u.Message, 0) ||
		(u.ExitCode != nil && !terminalRun(u.State)) {
		return false
	}
	if v.confirmed == nil {
		return v.State == "inspecting" && u.Inventory == nil && u.Container == "" && u.ExitCode == nil && u.OutputPath == "" &&
			(u.State == "inspecting" || u.State == "failed" ||
				u.State == "ready" && validRunPlan(v.Run, u.Plan))
	}
	if u.Container != "" && v.Container != "" && u.Container != v.Container || u.OutputPath != "" && u.OutputPath != v.Plan.OutputPath {
		return false
	}
	switch u.State {
	case "preparing", "waiting", "building", "starting":
		return v.State != "running" && v.State != "unknown"
	case "running", "unknown", "failed":
		return true
	case "succeeded":
		return u.ExitCode != nil && *u.ExitCode == 0
	case "canceled":
		return v.CancelRequested
	}
	return false
}

func applyRunUpdate(ctx context.Context, tx pgx.Tx, uid, rid string, u runner.RunUpdate) error {
	v, err := readRun(ctx, tx, uid, u.ID)
	if err != nil {
		return err
	}
	if v.rid != rid {
		return errUnauthorized
	}
	// A lost poll reply, preview cancellation or confirmation can race a
	// repeated acknowledgement. Never rewind or resurrect the experiment.
	if v.Finished != nil || (u.State == "ready" || u.State == "inspecting") && v.State != "inspecting" {
		return nil
	}
	if !validRunUpdate(v, u) {
		return errRunUpdate
	}
	if v.confirmed == nil && u.State != "inspecting" {
		v.Plan = u.Plan
	}
	if u.Inventory != nil {
		if err = mergeRunReport(ctx, tx, v.Run, u.Inventory); err != nil {
			return err
		}
	}
	if u.Container == "" {
		u.Container = v.Container
	}
	if u.Operator == "" {
		u.Operator = v.Operator
	}
	if u.OutputPath == "" {
		u.OutputPath = v.OutputPath
	}
	u.Plan = nil
	u.Inventory = nil
	terminal := terminalRun(u.State)
	if terminal || u.State == "running" || u.State == "ready" || u.State == "unknown" {
		u.Progress = nil
	}
	_, err = tx.Exec(ctx, `UPDATE runs SET
		state=$3,status=$4,plan=COALESCE(plan,$5),updated_at=CASE WHEN $3='unknown' THEN updated_at ELSE now() END,
		started_at=COALESCE($8, started_at, CASE WHEN $6 THEN now() END),
		finished_at=CASE WHEN $7 THEN COALESCE($9,now()) END,cancel_requested=cancel_requested AND NOT $7
		WHERE user_id=$1 AND id=$2`, uid, u.ID, u.State, u, v.Plan, u.State == "running" || u.ExitCode != nil, terminal, u.Started, u.Finished)
	return err
}
