package runner

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// ErrPause stops the active sender but preserves its verified checkpoints.
// ErrCancel is returned by the executor only after cleanup has succeeded.
var (
	ErrPause  = errors.New("传输已暂停")
	ErrCancel = errors.New("传输已取消，临时文件已清理")
	// ErrCleanup distinguishes a failed attempt to discard a partial transfer
	// from a late cancellation racing a publication or normal move failure.
	ErrCleanup = errors.New("暂存清理失败")
)

// Exchange sends a heartbeat, a request for work or a terminal result.
type Exchange func(context.Context, Poll) (*Job, error)

// Execute is called once per claim. It must respect cancellation and enforce local permissions.
type Execute func(context.Context, Job) (Result, error)

// Serve keeps one request in flight and cancels it on lease loss. Idle polls may
// recover a lost claim response, but a lost result response only retries the ack.
func Serve(ctx context.Context, poll Exchange, execute Execute) error {
	var ack Poll
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		job, err := poll(ctx, ack)
		if err != nil {
			return err
		}
		ack = Poll{}
		if job == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if job.ID == "" || job.State != "running" {
			return errors.New("invalid runner claim")
		}
		ack, err = process(ctx, *job, poll, execute)
		if err != nil {
			return err
		}
	}
}

func process(ctx context.Context, j Job, poll Exchange, execute Execute) (Poll, error) {
	lease, release := context.WithCancel(ctx)
	defer release()
	j.CleanupContext = lease
	work, cancel := context.WithCancelCause(lease)
	defer cancel(nil)
	done := make(chan Poll, 1)
	var latest atomic.Pointer[Progress]
	j.Report = func(p Progress) {
		if p.Valid() {
			latest.Store(&p)
		}
	}
	go func() {
		var r Result
		var err error
		if j.Control == "pause" {
			// A retry of a lost claim can arrive after the user paused it.
			err = ErrPause
		} else {
			r, err = execute(work, j)
		}
		ack := Poll{ID: j.ID, Attempt: j.Attempt, Result: &r, Failed: err != nil}
		if j.Resumable {
			switch {
			case errors.Is(err, ErrPause) || (errors.Is(context.Cause(work), ErrPause) && errors.Is(err, context.Canceled)):
				ack.Control, err = "pause", ErrPause
			case errors.Is(err, ErrCancel):
				ack.Control = "cancel"
			case errors.Is(err, ErrCleanup):
				ack.Control = "cleanup_failed"
			}
			r.Progress = latest.Load()
		}
		if err != nil {
			r.Message = err.Error()
		}
		done <- ack
	}()
	var previous Progress
	last := time.Now()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			cancel(ctx.Err())
			<-done
			return Poll{}, ctx.Err()
		case p := <-done:
			return p, nil
		case now := <-ticker.C:
			p := latest.Swap(nil)
			if p != nil && j.Resumable {
				sample := *p
				if sample.Speed == 0 && (sample.Stage == "transfer" || sample.Stage == "receive") &&
					(previous.Stage == "" || previous.Stage == sample.Stage && previous.Total == sample.Total) {
					// Checkpoint hits count as completed bytes, never as network traffic.
					start := previous.Bytes - min(previous.Bytes, previous.Reused)
					sent := sample.Bytes - min(sample.Bytes, sample.Reused)
					if sent > start && now.After(last) {
						sample.Speed = uint64(float64(sent-start) / now.Sub(last).Seconds())
					}
				}
				previous, last, p = sample, now, &sample
			}
			change, err := poll(ctx, Poll{ID: j.ID, Attempt: j.Attempt, Progress: p})
			if err != nil {
				release()
				<-done
				return Poll{}, err
			}
			if change != nil && j.Resumable && change.ID == j.ID && change.Attempt == j.Attempt && j.Control == "" {
				switch change.Control {
				case "pause":
					cancel(ErrPause)
				case "cancel":
					cancel(ErrCancel)
				}
			}
		}
	}
}
