package cli

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

const (
	exampleRunID  = "cb5d8d99-4af4-439d-a645-0e49d1773c22"
	examplePullID = "c2b2a042-4496-4a6e-bd83-090762111ab1"
	exampleReadID = "d9f6f297-6d79-4694-859b-279536eb38a5"
)

func TestResultPool_ConcurrentReadAndLostPreviewReply(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	run := &runner.Run{ID: exampleRunID, Owner: "user", Confirmed: true}
	pull := runner.ResultTask{ID: examplePullID, RunID: run.ID, Run: run, State: "running", Request: runner.FileRequest{Action: "pull"}}
	read := runner.ResultTask{ID: exampleReadID, RunID: run.ID, Run: run, State: "running", Request: runner.FileRequest{Action: "read"}}
	unblock := make(chan struct{})
	var calls atomic.Int32
	first, lost, readDone, confirmed := true, false, false, false
	p := resultPool{user: run.Owner, readSlots: 1, writeSlots: 1}
	p.execute = func(ctx context.Context, t runner.ResultTask, progress func(runner.Progress)) (runner.FileResult, error) {
		calls.Add(1)
		if t.Request.Action == "read" {
			return runner.FileResult{Data: []byte("epoch 2")}, nil
		}
		if t.Request.Version == "" {
			progress(runner.Progress{Stage: "inspect"})
			select {
			case <-unblock:
			case <-ctx.Done():
				return runner.FileResult{}, ctx.Err()
			}
			return runner.FileResult{Version: "v1"}, nil
		}
		return runner.FileResult{Bytes: 12}, nil
	}
	p.poll = func(_ context.Context, req runner.ResultPoll) (runner.ResultTasks, error) {
		var reply runner.ResultTasks
		if first {
			first = false
			reply.Tasks = []runner.ResultTask{pull, read}
		}
		for _, u := range req.Updates {
			if u.State != "done" {
				continue
			}
			switch {
			case u.ID == read.ID:
				if !slices.Contains(req.Active, pull.ID) || req.WriteSlots != 0 || string(u.Result.Data) != "epoch 2" {
					t.Fatalf("read blocked or duplicated %+v", req)
				}
				readDone = true
				close(unblock)
			case u.Version == "":
				if !lost {
					lost = true
					return reply, io.ErrUnexpectedEOF
				}
				if u.Result.Version != "v1" {
					t.Fatal("lost version in ack")
				}
				pull.Request.Version = "v1"
				reply.Tasks = []runner.ResultTask{pull}
			default:
				confirmed = u.Version == "v1" && u.Result.Bytes == 12
				stop()
			}
		}
		return reply, nil
	}
	if err := p.serve(ctx); !errors.Is(err, context.Canceled) || !readDone || !lost || !confirmed || calls.Load() != 3 {
		t.Fatalf("error=%v read=%v lost=%v confirmed=%v calls=%d", err, readDone, lost, confirmed, calls.Load())
	}
}

func TestResultPool_RejectCrossAccount(t *testing.T) {
	p := resultPool{user: "me", readSlots: 1, poll: func(context.Context, runner.ResultPoll) (runner.ResultTasks, error) {
		return runner.ResultTasks{Tasks: []runner.ResultTask{{ID: exampleReadID, RunID: exampleRunID, Run: &runner.Run{ID: exampleRunID, Owner: "another", Confirmed: true}, State: "running"}}}, nil
	}}
	if err := p.serve(t.Context()); err == nil {
		t.Fatal("accepted another account's file request")
	}
}

func TestResultPool_ViewsWhileTransferAckFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Only the transfer loop receives 503. A read must finish while its
	// sibling is waiting to retry the same acknowledgement.
	blocked := make(chan struct{})
	var reads, writes atomic.Int32
	run := &runner.Run{ID: exampleRunID, Owner: "user", Confirmed: true}
	request := func(action, id string) runner.ResultTasks {
		return runner.ResultTasks{Tasks: []runner.ResultTask{{ID: id, RunID: run.ID, Run: run, State: "running", Request: runner.FileRequest{Action: action}}}}
	}
	p := resultPool{user: run.Owner, readSlots: 1, writeSlots: 1}
	p.execute = func(_ context.Context, t runner.ResultTask, _ func(runner.Progress)) (runner.FileResult, error) {
		if t.Request.Action == "pull" {
			writes.Add(1)
			return runner.FileResult{Version: "preview"}, nil
		}
		reads.Add(1)
		return runner.FileResult{Data: []byte("new step")}, nil
	}
	var failed, ready bool
	p.poll = func(ctx context.Context, poll runner.ResultPoll) (runner.ResultTasks, error) {
		var empty runner.ResultTasks
		if !poll.ReadsOnly {
			if len(poll.Updates) == 0 {
				return request("pull", examplePullID), nil
			}
			if !failed {
				failed = true
				close(blocked)
			}
			return empty, &responseError{Code: 503}
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-blocked:
		}
		if len(poll.Updates) == 0 {
			return request("read", exampleReadID), nil
		}
		ready = poll.Updates[0].ID == exampleReadID && poll.Updates[0].State == "done"
		cancel()
		return empty, nil
	}
	if err := p.serveSeparate(ctx); !errors.Is(err, context.Canceled) || !ready || !failed || reads.Load() != 1 || writes.Load() != 1 {
		t.Fatalf("independent channel error=%v ready=%v blocked=%v reads=%d writes=%d", err, ready, failed, reads.Load(), writes.Load())
	}
}
