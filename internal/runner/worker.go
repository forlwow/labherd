package runner

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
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
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan Poll, 1)
	var latest atomic.Pointer[Progress]
	j.Report = func(p Progress) {
		if p.Valid() {
			latest.Store(&p)
		}
	}
	go func() {
		r, err := execute(work, j)
		if err != nil {
			r.Message = err.Error()
		}
		done <- Poll{ID: j.ID, Result: &r, Failed: err != nil}
	}()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return Poll{}, ctx.Err()
		case p := <-done:
			return p, nil
		case <-ticker.C:
			if _, err := poll(ctx, Poll{ID: j.ID, Progress: latest.Swap(nil)}); err != nil {
				cancel()
				<-done
				return Poll{}, err
			}
		}
	}
}
