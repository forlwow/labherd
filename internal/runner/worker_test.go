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

func TestProcess_TransferControl(t *testing.T) {
	for _, tc := range []struct {
		name, request, want string
		result              error
	}{
		{"pause", "pause", "pause", context.Canceled},
		{"cancel", "cancel", "cancel", ErrCancel},
		{"cleanup_failed", "cancel", "cleanup_failed", ErrCleanup},
		{"publication_failed", "cancel", "", errors.New("publication failed")},
		{"published", "pause", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				j := Job{ID: "job", Attempt: 3, Resumable: true}
				beats := 0
				ack, err := process(t.Context(), j, func(_ context.Context, p Poll) (*Job, error) {
					beats++
					if p.ID != j.ID || p.Attempt != j.Attempt || p.Result != nil {
						t.Fatalf("wrong claim %+v", p)
					}
					if beats == 1 {
						if p.Progress == nil || p.Progress.Speed != 8 || p.Progress.Reused != 10 {
							t.Fatalf("wrong speed: %+v", p.Progress)
						}
						return &Job{ID: j.ID, Attempt: 2, Control: "cancel"}, nil
					}
					return &Job{ID: j.ID, Attempt: 3, Control: tc.request}, nil
				}, func(work context.Context, j Job) (Result, error) {
					j.Report(Progress{Stage: "receive", Bytes: 50, Total: 100, Reused: 10})
					<-work.Done()
					if j.CleanupContext.Err() != nil {
						t.Error("explicit cancel disabled cleanup")
					}
					if tc.request == "cancel" && !errors.Is(context.Cause(work), ErrCancel) ||
						tc.request == "pause" && !errors.Is(context.Cause(work), ErrPause) {
						t.Errorf("wrong cause %v", context.Cause(work))
					}
					j.Report(Progress{Stage: "persist", Bytes: 55, Total: 100})
					return Result{}, tc.result
				})
				if err != nil || beats != 2 || ack.Attempt != 3 || ack.Control != tc.want ||
					ack.Failed != (tc.result != nil) || ack.Result == nil || ack.Result.Progress == nil || ack.Result.Progress.Bytes != 55 {
					t.Fatalf("ack=%+v err=%v beats=%d", ack, err, beats)
				}
			})
		})
	}
}

func TestProcess_LeaseLossStopsCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		offline := errors.New("offline")
		calls := 0
		stopped := false
		j := Job{ID: "job", Attempt: 1, Resumable: true}
		_, err := process(t.Context(), j, func(context.Context, Poll) (*Job, error) {
			calls++
			if calls == 1 {
				return &Job{ID: j.ID, Attempt: 1, Control: "cancel"}, nil
			}
			return nil, offline
		}, func(work context.Context, j Job) (Result, error) {
			<-work.Done()
			<-j.CleanupContext.Done()
			stopped = true
			return Result{}, j.CleanupContext.Err()
		})
		if !errors.Is(err, offline) || !stopped {
			t.Fatalf("lease loss returned %v, stopped=%v", err, stopped)
		}
	})
}

func TestProcess_PendingTransferControl(t *testing.T) {
	for _, op := range []string{"pause", "cancel"} {
		j := Job{ID: "job", Attempt: 2, Resumable: true, Control: op}
		called := false
		ack, err := process(t.Context(), j, func(context.Context, Poll) (*Job, error) {
			return nil, nil
		}, func(work context.Context, j Job) (Result, error) {
			called = true
			if j.Control != "cancel" || work.Err() != nil {
				t.Error("unexpected execution")
			}
			return Result{}, ErrCancel
		})
		if err != nil || ack.Control != op || called != (op == "cancel") || !ack.Failed {
			t.Fatalf("%s: ack=%+v err=%v called=%v", op, ack, err, called)
		}
	}
}

func TestProcess_SpeedExcludesAdditionalReusedBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var speeds []uint64
		j := Job{ID: "job", Attempt: 1, Resumable: true}
		_, err := process(t.Context(), j, func(_ context.Context, p Poll) (*Job, error) {
			if p.Progress != nil {
				speeds = append(speeds, p.Progress.Speed)
			}
			return nil, nil
		}, func(_ context.Context, j Job) (Result, error) {
			j.Report(Progress{Stage: "receive", Bytes: 100, Total: 500, Reused: 10})
			time.Sleep(6 * time.Second)
			j.Report(Progress{Stage: "receive", Bytes: 160, Total: 500, Reused: 60})
			time.Sleep(5 * time.Second)
			return Result{}, nil
		})
		if err != nil || len(speeds) != 2 || speeds[0] != 18 || speeds[1] != 2 {
			t.Fatalf("speeds=%v err=%v", speeds, err)
		}
	})
}
