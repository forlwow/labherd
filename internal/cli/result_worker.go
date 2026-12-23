package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

type resultWork struct {
	version  string
	durable  bool
	progress atomic.Pointer[runner.Progress]
	done     chan runner.ResultUpdate
	final    *runner.ResultUpdate
}

type resultPool struct {
	user                  string
	readSlots, writeSlots int
	poll                  func(context.Context, runner.ResultPoll) (runner.ResultTasks, error)
	execute               func(context.Context, runner.ResultTask, func(runner.Progress)) (runner.FileResult, error)
}

func serveResults(ctx context.Context, c *workspaceClient, cfg config, allowed map[string]os.FileInfo, o privateOptions) error {
	pool := resultPool{
		user: c.User, readSlots: o.readSlots, writeSlots: o.writeSlots,
		poll: func(ctx context.Context, poll runner.ResultPoll) (runner.ResultTasks, error) {
			var view runner.ResultTasks
			err := c.request(ctx, "POST", "runner/results", poll, &view)
			return view, err
		},
		execute: func(ctx context.Context, t runner.ResultTask, report func(runner.Progress)) (runner.FileResult, error) {
			return executeResult(ctx, cfg, allowed, t, report)
		},
	}
	// Keep log reads independent even when a transfer acknowledgement
	// cannot be committed (e.g. a full database volume).
	return pool.serveSeparate(ctx)
}

func (p resultPool) serveSeparate(ctx context.Context) error {
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	read, write := p, p
	read.writeSlots, write.readSlots = 0, 0
	done := make(chan error, 2)
	go func() { done <- read.serve(work) }()
	go func() { done <- write.serve(work) }()
	err := <-done
	cancel()
	<-done
	return err
}

func (p resultPool) serve(ctx context.Context) error {
	var wg sync.WaitGroup
	work, cancel := context.WithCancel(ctx)
	defer func() { cancel(); wg.Wait() }()
	active := map[string]*resultWork{}
	wake := make(chan struct{}, 1)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		poll := p.next(active)
		view, err := p.poll(ctx, poll)
		if err != nil {
			var status *responseError
			if errors.As(err, &status) && status.Code < 500 && status.Code != 429 {
				return fmt.Errorf("结果通道: %w", err)
			}
			// A lost reply can contain new claims or committed updates. Keep
			// terminal results until the controller acknowledges this phase.
			if err = waitFor(ctx, time.Second); err != nil {
				return err
			}
			continue
		}
		for _, u := range poll.Updates {
			if u.State != "running" {
				delete(active, u.ID)
			}
		}
		for _, t := range view.Tasks {
			if t.Run == nil || !t.Run.Confirmed || t.Run.Owner != p.user || !runID.MatchString(t.ID) || !runID.MatchString(t.RunID) || t.Run.ID != t.RunID || t.State != "running" {
				return errors.New("实验文件操作的归属、状态或编号不符")
			}
			if active[t.ID] != nil {
				continue
			}
			w := &resultWork{version: t.Request.Version, durable: t.Request.Durable(), done: make(chan runner.ResultUpdate, 1)}
			if w.durable {
				poll.WriteSlots--
			} else {
				poll.ReadSlots--
			}
			if poll.WriteSlots < 0 || poll.ReadSlots < 0 {
				return errors.New("结果请求超出可用并发数")
			}
			active[t.ID] = w
			wg.Go(func() {
				res, err := p.execute(work, t, func(v runner.Progress) {
					if v.Valid() {
						w.progress.Store(&v)
					}
				})
				u := runner.ResultUpdate{ID: t.ID, Version: w.version, State: "done", Result: &res}
				if err != nil {
					msg := []rune(safe(strings.TrimSpace(err.Error())))
					if len(msg) == 0 {
						msg = []rune("文件操作失败")
					}
					u.State, u.Error, u.Result = "failed", string(msg[:min(len(msg), 480)]), nil
				}
				w.done <- u
				select {
				case wake <- struct{}{}:
				default:
				}
			})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-time.After(650 * time.Millisecond):
		}
	}
}

// Keep unreported finals active. Bounding the batch also bounds base64 overhead.
func (p resultPool) next(active map[string]*resultWork) runner.ResultPoll {
	poll := runner.ResultPoll{ReadSlots: p.readSlots, WriteSlots: p.writeSlots, ReadsOnly: p.writeSlots == 0}
	sent := 0
	for id, w := range active {
		if w.final == nil {
			select {
			case terminal := <-w.done:
				w.final = &terminal
			default:
			}
		}
		if w.final != nil && sent < 6 {
			poll.Updates = append(poll.Updates, *w.final)
			sent++
			continue
		}
		poll.Active = append(poll.Active, id)
		if w.durable {
			poll.WriteSlots--
		} else {
			poll.ReadSlots--
		}
		if progress := w.progress.Swap(nil); progress != nil && w.final == nil {
			poll.Updates = append(poll.Updates, runner.ResultUpdate{ID: id, State: "running", Version: w.version, Progress: progress})
		}
	}
	return poll
}

func waitFor(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}
