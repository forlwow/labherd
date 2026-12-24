package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func TestTransfers_Controls(t *testing.T) {
	job := runner.Job{
		ID: exampleRunID, State: "running", Resumable: true, Attempt: 3,
		Request:  runner.Work{Request: runner.Request{Action: "copy", Target: runner.Target{Node: "gpu", Storage: "/data/work", Cache: "tmpfs"}}},
		Progress: &runner.Progress{Stage: "receive", Bytes: 3 << 20, Total: 5 << 20, Reused: 1 << 20, Speed: 1 << 20, Count: 20, Files: 10},
	}
	resultServer(t, func(key string, r *http.Request) any {
		if key == "GET jobs" && r.URL.RawQuery == "transfers=1" {
			return runner.Overview{Runner: &runner.Registration{Transfers: true}, Jobs: []runner.Job{job}}
		}
		for _, op := range []string{"pause", "resume", "cancel"} {
			if key == "POST jobs/"+exampleRunID+"/"+op {
				got := job
				got.Control = op
				return got
			}
		}
		return nil
	})
	text, err := invoke(t, "transfers")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.00 MiB/s", "1048576 字节", "2 秒", "10/20 个文件", "tmpfs", exampleRunID} {
		if !strings.Contains(text, v) {
			t.Errorf("missing %q in %s", v, text)
		}
	}
	for _, op := range []string{"pause", "resume", "cancel"} {
		body, err := invoke(t, "transfers", op, exampleRunID, "--json")
		var reply runner.Job
		if err != nil || json.Unmarshal([]byte(body), &reply) != nil || reply.Control != op || reply.ID != exampleRunID {
			t.Fatalf("%s response %s %v", op, body, err)
		}
	}
	for _, args := range [][]string{{"cancel", "../other"}, {"pause", exampleRunID, "--watch"}, {"resume"}, {"stop", exampleRunID}, {"list", "bad"}} {
		if _, err := invoke(t, append([]string{"transfers"}, args...)...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestTransfers_CacheSelection(t *testing.T) {
	target := runner.Target{Node: "box", GPU: "GPU-123", Storage: "/work"}
	inv := runner.Registration{Transfers: true, Execution: true, StorageOps: true, Nodes: []runner.Node{{ID: "box", Storage: []runner.Directory{{Path: "/work", Mount: "/"}}}}}
	resultServer(t, func(key string, r *http.Request) any {
		switch key {
		case "GET projects":
			return catalog{"projects": {{"name": "demo", "target": target, "revision": 1, "id": exampleRunID}}}
		case "GET preparations":
			return runner.Overview{Runner: &inv}
		case "GET storage":
			return record{"runner": inv, "locations": []record{{"id": "loc", "kind": "dataset"}}}
		case "POST storage":
			var body record
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["cache"] != "tmpfs" || body["root"] != "/work" {
				t.Error("storage options lost", body, err)
			}
			return record{"existing_job_id": exampleRunID, "existing_state": "paused"}
		case "POST runs/preview":
			var body runner.RunRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Target.Cache != "memory" || body.Target.Storage != "/work" {
				t.Error("run options lost", body, err)
			}
			return runner.Run{ID: exampleRunID, State: "ready", Work: runner.Work{Request: runner.Request{Target: body.Target}}}
		}
		return nil
	})
	text, err := invoke(t, "storage", "copy", "loc", "--node", "box", "--disk", "/work", "--cache", "tmpfs", "--json")
	if err != nil || !strings.Contains(text, exampleRunID) {
		t.Fatal(text, err)
	}
	text, err = invoke(t, "run", "demo", "--dry-run", "--cache", "memory", "--json")
	if err != nil || !strings.Contains(text, `"cache":"memory"`) {
		t.Fatal(text, err)
	}
	for _, args := range [][]string{{"run", "--confirm", exampleRunID, "--cache", "disk"}, {"run", "demo", "--cache", "auto"}, {"storage", "list", "--cache", "disk"}, {"storage", "copy", "loc", "--cache", "memory"}, {"storage", "move", "loc", "--cache", ""}} {
		if _, err := invoke(t, args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestTransfers_Registration(t *testing.T) {
	resultServer(t, func(key string, r *http.Request) any {
		if key != "POST runner/register" || r.Header.Get("X-LabHerd-Transfers") != "1" || r.Header.Get("X-LabHerd-Results") != "1" {
			t.Error("capabilities", key)
		}
		return record{"transfers": true}
	})
	c, err := newWorkspaceClient(os.Getenv("LABHERD_CONTROLLER_URL"), false)
	if err != nil {
		t.Fatal(err)
	}
	var capabilities struct{ Transfers bool }
	if err = c.request(t.Context(), "POST", "runner/register", runner.Registration{StorageOps: true}, &capabilities); err != nil || !capabilities.Transfers {
		t.Fatal(capabilities, err)
	}
}

func TestTransfers_LateControl(t *testing.T) {
	for _, published := range []bool{false, true} {
		lease, closeLease := context.WithCancel(t.Context())
		ctx, cancel := context.WithCancelCause(lease)
		job := runner.Job{CleanupContext: lease}
		task, finish, committed := transferContext(ctx, &job)
		if published {
			job.Report(runner.Progress{Stage: "publish"})
		}
		cancel(runner.ErrPause)
		if published {
			select {
			case <-task.Done():
				t.Fatal("paused after publication")
			case <-time.After(20 * time.Millisecond):
			}
			closeLease()
		}
		select {
		case <-task.Done():
		case <-time.After(time.Second):
			t.Fatal("unresponsive to lost lease or early pause")
		}
		finish()
		closeLease()
		if published != committed.Load() {
			t.Fatal("commit mismatch")
		}
	}
}
