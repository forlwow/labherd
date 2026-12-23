package runner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestServe_ReportsEachClaimOnce(t *testing.T) {
	stop := errors.New("stop polling")
	polls, runs := 0, 0
	err := Serve(t.Context(), func(_ context.Context, p Poll) (*Job, error) {
		polls++
		switch polls {
		case 1:
			if p.ID != "" || p.Result != nil {
				t.Fatal("unexpected initial ack")
			}
			return &Job{ID: "job", State: "running"}, nil
		default:
			if p.ID != "job" || !p.Failed || p.Result == nil || p.Result.Message != "full" || p.Result.Shortfall != 1 {
				t.Fatalf("lost error details: %+v", p)
			}
			return nil, stop
		}
	}, func(ctx context.Context, _ Job) (Result, error) {
		if _, limited := ctx.Deadline(); limited {
			t.Error("unexpected deadline on an unrestricted job")
		}
		runs++
		return Result{Shortfall: 1}, errors.New("full")
	})
	if !errors.Is(err, stop) || polls != 2 || runs != 1 {
		t.Fatalf("polls %d runs %d err %v", polls, runs, err)
	}
}

func TestServe_CancellationWaitsForCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cleaned := false
	err := Serve(ctx, func(context.Context, Poll) (*Job, error) {
		return &Job{ID: "job", State: "running"}, nil
	}, func(ctx context.Context, _ Job) (Result, error) {
		cancel()
		<-ctx.Done()
		cleaned = true
		return Result{}, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || !cleaned {
		t.Fatalf("cleanup %v err %v", cleaned, err)
	}
}

func TestProcess_ProgressOnHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var beats []Poll
		ack, err := process(t.Context(), Job{ID: "job"}, func(_ context.Context, p Poll) (*Job, error) {
			beats = append(beats, p)
			return nil, nil
		}, func(_ context.Context, j Job) (Result, error) {
			j.Report(Progress{Stage: "inspect"})
			j.Report(Progress{Stage: "transfer", Bytes: 8, Total: 10})
			j.Report(Progress{Stage: "transfer", Bytes: 11, Total: 10})
			j.Report(Progress{Stage: "unknown"})
			time.Sleep(11 * time.Second)
			return Result{Message: "ok"}, nil
		})
		if err != nil || len(beats) != 2 || beats[0].ID != "job" || beats[0].Progress == nil || beats[0].Progress.Bytes != 8 || beats[1].Progress != nil {
			t.Fatalf("unexpected heartbeats %+v, err %v", beats, err)
		}
		if ack.Progress != nil || ack.Result == nil || ack.Result.Message != "ok" {
			t.Fatalf("unexpected ack %+v", ack)
		}
	})
}
