package cli

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

// A run may last for days. It never holds the serial file-preparation lease.
// Each worker keeps its final acknowledgement until a successful poll, even
// when the HTTP reply was lost after the database transaction committed.
type runWorker struct {
	cancel    context.CancelFunc
	stopping  bool
	canceling bool
	done      chan runner.RunUpdate
	latest    atomic.Pointer[runner.RunUpdate]
	final     *runner.RunUpdate
	reported  *runner.Report
}

func (w *runWorker) update() *runner.RunUpdate {
	if w.final == nil {
		select {
		case u := <-w.done:
			w.final = &u
		default:
			return w.latest.Load()
		}
	}
	return w.final
}

func serveRuns(ctx context.Context, c *workspaceClient, cfg config, allowed map[string]os.FileInfo, results bool) error {
	workers := map[string]*runWorker{}
	var wg sync.WaitGroup
	defer func() {
		for _, w := range workers {
			w.cancel()
		}
		wg.Wait()
	}()
	for {
		var poll runner.RunPoll
		for _, w := range workers {
			if u := w.update(); u != nil {
				v := *u
				if !results {
					v.Diagnosis, v.LastOutput = nil, nil
				}
				// Keep newly published files visible even if preparation was interrupted.
				if w.stopping {
					if v.Inventory == nil || v.Inventory == w.reported {
						continue
					}
					v = runner.RunUpdate{ID: v.ID, State: "unknown", Inventory: v.Inventory, Message: "正在核实取消结果"}
				}
				if v.Inventory == w.reported {
					v.Inventory = nil
				} else if v.Inventory != nil {
					w.reported = v.Inventory
				}
				poll.Updates = append(poll.Updates, v)
			}
		}
		view, err := c.pollRuns(ctx, poll)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, r := range view.Runs {
			if r.Owner != c.User || !runID.MatchString(r.ID) || seen[r.ID] {
				return errors.New("实验归属或编号不符")
			}
			seen[r.ID] = true
			if w := workers[r.ID]; w != nil {
				if w.final == nil {
					if r.CancelRequested && !w.stopping && !w.canceling {
						w.cancel()
						w.stopping = true
					}
					continue
				}
				w.cancel()
				delete(workers, r.ID)
			}
			work, cancel := context.WithCancel(ctx)
			w := &runWorker{cancel: cancel, canceling: r.CancelRequested, done: make(chan runner.RunUpdate, 1)}
			workers[r.ID] = w
			wg.Go(func() {
				u := executeRun(work, cfg, allowed, r, func(u runner.RunUpdate) {
					u.ID = r.ID
					w.latest.Store(&u)
				})
				u.ID = r.ID
				w.done <- u
			})
		}
		for id, w := range workers {
			if !seen[id] {
				w.cancel()
				delete(workers, id)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (c *workspaceClient) pollRuns(ctx context.Context, p runner.RunPoll) (runner.Runs, error) {
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	for {
		var view runner.Runs
		err := c.request(ctx, "POST", "runner/runs", p, &view)
		var status *responseError
		if err == nil || errors.As(err, &status) && status.Code < 500 {
			return view, err
		}
		select {
		case <-ctx.Done():
			return view, err
		case <-time.After(time.Second):
		}
	}
}
