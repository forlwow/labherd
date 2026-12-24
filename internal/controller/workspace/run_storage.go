package workspace

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

// Compare physical copies, including versions that stopped being "current"
// while an experiment was running. A change to registration never frees a pin.
func runUsesCopy(r runner.Run, loc runner.Location) bool {
	if r.Plan == nil || loc.Copy == "" {
		return false
	}
	t := r.Work.Target
	if loc.Kind == "code" {
		return t.Node == loc.Node && t.Storage == loc.Root && r.Work.ProjectID == loc.ID && r.Plan.SnapshotID == loc.Copy
	}
	for _, input := range r.Plan.Inputs {
		if input.From.Node == loc.Node && input.From.Root == loc.Root && input.From.Copy == loc.Copy ||
			t.Node == loc.Node && input.Root == loc.Root && input.CopyID == loc.Copy {
			return true
		}
	}
	return false
}

func checkPendingCleanup(ctx context.Context, tx pgx.Tx, v runner.Run) error {
	var work runner.Work
	err := tx.QueryRow(ctx, `SELECT request FROM preparations WHERE user_id=$1
		AND state IN ('queued','running') AND request->>'action' IN ('move','clean')`, v.Owner).Scan(&work)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if work.StorageWork != nil && work.StorageWork.From != nil && runUsesCopy(v, *work.StorageWork.From) {
		return errBusy
	}
	return nil
}

func pinnedBy(ctx context.Context, tx pgx.Tx, uid string, loc runner.Location) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT `+runFields+` FROM runs WHERE user_id=$1 AND confirmed_at IS NOT NULL AND finished_at IS NULL`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		v, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		if runUsesCopy(v.Run, loc) {
			ids = append(ids, v.ID)
		}
	}
	return ids, rows.Err()
}

type pinnedError []string

func (e pinnedError) Error() string {
	return "副本仍被实验使用，不能移动或清理。实验编号 " + strings.Join(e, "、")
}

func checkStoragePins(ctx context.Context, tx pgx.Tx, uid string, work runner.Work) error {
	if (work.Action != "clean" && work.Action != "move") || work.StorageWork == nil || work.StorageWork.From == nil {
		return nil
	}
	ids, err := pinnedBy(ctx, tx, uid, *work.StorageWork.From)
	if err == nil && len(ids) != 0 {
		return pinnedError(ids)
	}
	return err
}

func reportedRunCopy(v runner.Run, loc runner.Location) bool {
	if loc.Node != v.Work.Target.Node || loc.Unverified || loc.Version == "" || loc.Copy == "" || !validDirectory(loc.Root) {
		return false
	}
	if loc.Kind == "code" {
		return runUsesCopy(v, loc) && loc.Path == path.Join(loc.Root, ".labherd", "snapshots", v.Work.ProjectID, loc.Copy)
	}
	for _, input := range v.Plan.Inputs {
		if loc.Copy == input.CopyID && loc.Root == input.Root && input.From.ID == loc.ID && input.From.Kind == loc.Kind &&
			loc.Source == input.From.Source && loc.Path == path.Join(loc.Root, ".labherd", "copies", v.Owner, loc.Copy, "data") {
			return true
		}
	}
	return false
}

// An experiment reports a subset of one machine. Do not erase unrelated
// locations or errors from the last full scan, even when a node was offline.
func mergeRunReport(ctx context.Context, tx pgx.Tx, v runner.Run, rep *runner.Report) error {
	if len(rep.Locations) == 0 {
		return nil
	}
	old, _, err := readReport(ctx, tx, v.Owner)
	if err != nil {
		return err
	}
	// A recovering Runner reports published inputs again until training ends.
	// Keep the original inventory timestamp when no observation changed.
	changed := false
	for _, loc := range rep.Locations {
		if !reportedRunCopy(v, loc) {
			return errRunUpdate
		}
		found := -1
		for i, prev := range old.Locations {
			if prev.Node != loc.Node || prev.Kind != loc.Kind || prev.ID != loc.ID {
				continue
			}
			if prev.Path == loc.Path {
				found = i
				continue
			}
			if loc.Kind == "code" && loc.Current && prev.Current && prev.Root == loc.Root {
				// A subsequent sync can publish a newer version while the
				// experiment is mounting inputs. Only replace a known baseline.
				if knownBaseline(v.Locations, prev) {
					old.Locations[i].Current = false
					changed = true
				} else {
					loc.Current = false
				}
			}
		}
		if found < 0 {
			old.Locations = append(old.Locations, loc)
			changed = true
		} else if old.Locations[found] != loc {
			old.Locations[found] = loc
			changed = true
		}
	}
	if !changed {
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO storage_reports(user_id,report) VALUES ($1,$2)
		ON CONFLICT(user_id) DO UPDATE SET report=excluded.report,updated_at=now()`, v.Owner, old)
	return err
}

func knownBaseline(locations []runner.Location, reported runner.Location) bool {
	for _, loc := range locations {
		if loc.Kind == "code" && loc.Current && loc.Copy == reported.Copy && loc.Node == reported.Node && loc.Root == reported.Root {
			return true
		}
	}
	return false
}
