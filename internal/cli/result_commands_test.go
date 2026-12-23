package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func resultServer(t *testing.T, handle func(string, *http.Request) any) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		key := req.Method + " " + strings.TrimPrefix(req.URL.Path, "/api/v1/workspace/")
		data := handle(key, req)
		if resp, ok := data.(responseError); ok {
			w.WriteHeader(resp.Code)
		}
		if data == nil {
			t.Errorf("unexpected %s", key)
			http.Error(w, "unexpected endpoint", 400)
			return
		}
		if err := json.NewEncoder(w).Encode(data); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(s.Close)
	t.Setenv("LABHERD_CONTROLLER_URL", s.URL)
	t.Setenv("LABHERD_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	client, err := newWorkspaceClient(s.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	client.User, client.Token = "me", strings.Repeat("s", 43)
	if err = client.persist(); err != nil {
		t.Fatal(err)
	}
}

func readTask(t *testing.T, h *http.Request) runner.ResultTask {
	t.Helper()
	var req runner.FileRequest
	if err := json.NewDecoder(h.Body).Decode(&req); err != nil {
		t.Error(err)
	}
	return runner.ResultTask{ID: exampleReadID, RunID: exampleRunID, Request: req, State: "done", Result: &runner.FileResult{EOF: true}}
}

func TestResultCommands_Text(t *testing.T) {
	var calls atomic.Int32
	resultServer(t, func(key string, h *http.Request) any {
		if key != "POST runs/"+exampleRunID+"/results" {
			return nil
		}
		task := readTask(t, h)
		calls.Add(1)
		r := task.Request
		if r.Action != "read" || r.Limit <= 0 || r.Limit > 262144 {
			t.Errorf("invalid request %+v", r)
		}
		res := task.Result
		switch r.Path {
		case "delta.txt":
			if r.Offset == 0 {
				res.Data, res.EOF, res.Cursor = []byte("7\xe6"), false, "c1"
			} else {
				if r.Offset != 2 || r.Cursor != "c1" {
					t.Errorf("wrong cursor %+v", r)
				}
				res.Data = []byte("\xad\xa5\x1b[31mOK\x1b[0m\x1b[2J\nline2\n")
			}
		case "combined.log":
			task.State, task.Error, task.Result = "failed", "[Errno 2] No such file or directory", nil
			return task
		case "stdout.log", "stderr.log":
			if r.Area != "logs" || r.Tail != 3 {
				t.Errorf("invalid logs request %+v", r)
			}
			res.Data = []byte(r.Path)
		case "bin":
			res.Data = []byte{1, 0, 2}
		case "gone":
			res.Reset = true
		default:
			return nil
		}
		res.NextOffset = r.Offset + int64(len(res.Data))
		return task
	})
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"cat", exampleRunID, "delta.txt"}, "7步\x1b[31mOK\x1b[0m\nline2\n"},
		{[]string{"head", exampleRunID, "delta.txt", "-n", "1"}, "7步\x1b[31mOK\x1b[0m\n"},
		{[]string{"logs", exampleRunID, "-n", "3"}, "stdout.log"},
		{[]string{"logs", exampleRunID, "--stderr", "-n", "3"}, "stderr.log"},
	} {
		if out, err := invoke(t, tt.args...); err != nil || out != tt.want {
			t.Errorf("%v = %q, %v", tt.args, out, err)
		}
	}
	for _, file := range []string{"bin", "gone"} {
		if _, err := invoke(t, "cat", exampleRunID, file); err == nil {
			t.Errorf("did not reject %s", file)
		}
	}
	if calls.Load() != 9 {
		t.Errorf("%d reads", calls.Load())
	}
}

func TestResultCommands_FollowFinalAndRotation(t *testing.T) {
	var calls atomic.Int32
	resultServer(t, func(key string, h *http.Request) any {
		switch key {
		case "GET runs/" + exampleRunID:
			if calls.Load() < 3 {
				return runner.Run{ID: exampleRunID, State: "running"}
			}
			now := time.Now()
			return runner.Run{ID: exampleRunID, Finished: &now, State: "succeeded"}
		case "POST runs/" + exampleRunID + "/results":
			task := readTask(t, h)
			req, res := task.Request, task.Result
			switch calls.Add(1) {
			case 1:
				res.Data, res.NextOffset, res.Cursor = []byte("abc"), 3, "original"
			case 2:
				task.State, task.Error, task.Result = "failed", "[Errno 2] No such file or directory", nil
			case 3:
				if req.Offset != 3 || req.Cursor != "original" || req.Tail != 0 {
					t.Errorf("wrong final read %+v", req)
				}
				res.Data, res.NextOffset, res.Reset, res.Cursor = []byte("x"), 1, true, "new"
			default:
				if req.Offset != 1 || req.Cursor != "new" {
					t.Errorf("did not retain the rotation cursor %+v", req)
				}
				res.NextOffset = 1
			}
			return task
		}
		return nil
	})
	out, err := invoke(t, "tail", exampleRunID, "steps.txt", "-f", "--json")
	if err != nil || calls.Load() != 4 || !strings.Contains(out, `"reset":true`) || !strings.Contains(out, `"text":"x"`) {
		t.Fatalf("wrong final read %s %v", out, err)
	}
}

func TestResultCommands_OnlyConfirmSameOperation(t *testing.T) {
	var writes atomic.Int32
	resultServer(t, func(key string, _ *http.Request) any {
		x := runner.ResultTask{ID: examplePullID, RunID: exampleRunID, State: "ready", Request: runner.FileRequest{Action: "pull", Path: "weights.pt"}}
		switch key {
		case "GET results/" + examplePullID:
			return x
		case "POST results/" + examplePullID + "/confirm":
			writes.Add(1)
			x.State = "queued"
			return x
		}
		return nil
	})
	for _, args := range [][]string{
		{"pull", exampleRunID},
		{"pull", exampleRunID, "dir", "--all"},
		{"pull", exampleRunID, "../../x"},
		{"pull", "--confirm", examplePullID, "--overwrite"},
		{"clean", "--confirm", examplePullID},
		{"logs", exampleRunID, "--stdout", "--stderr"},
		{"head", exampleRunID, "x", "-n", "0"},
		{"files", exampleRunID, "/etc"},
		{"clean", exampleRunID, "dir"},
		{"runner", "--read-workers", "17"},
	} {
		if _, err := invoke(t, args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	out, err := invoke(t, "pull", "--confirm", examplePullID)
	if writes.Load() != 1 || err != nil || !strings.Contains(out, "results "+exampleRunID) {
		t.Fatalf("bad write %s %v", out, err)
	}
}

func TestResultCommands_HistoryAndRerun(t *testing.T) {
	argv := []string{"python", "train.py", "--name", "demo with spaces", "--empty", "", "$HOME"}
	target := runner.Target{Node: "worker", Storage: "/disk", GPU: "GPU-A"}
	now, code := time.Now(), 137
	run := runner.Run{
		ID: exampleRunID, Name: "baseline", State: "failed", Confirmed: true, ExitCode: &code, Finished: &now,
		Work: runner.Work{Request: runner.Request{ProjectID: examplePullID, Target: target, Revision: 1}},
		Plan: &runner.RunPlan{Argv: argv, Digest: "old"}, Diagnosis: &runner.Diagnosis{Summary: "被终止"},
	}
	var previews atomic.Int32
	resultServer(t, func(key string, h *http.Request) any {
		switch key {
		case "GET runs":
			q := h.URL.Query()
			if q.Get("history") != "1" || q.Get("q") != "A & B" || q.Get("project_id") != examplePullID || q.Get("offset") != "30" || q.Get("state") != "failed" {
				t.Errorf("wrong filters %v", q)
			}
			return runner.Runs{Results: true, Runs: []runner.Run{run}}
		case "GET runs/" + exampleRunID:
			return run
		case "GET projects":
			return catalog{"projects": {{"id": examplePullID, "name": "Demo", "revision": 8}}}
		case "GET preparations":
			return runner.Overview{Runner: &runner.Registration{Execution: true, Nodes: []runner.Node{{ID: "worker"}}}}
		case "POST runs/" + exampleRunID + "/edit":
			var v map[string]string
			if json.NewDecoder(h.Body).Decode(&v) != nil || len(v) != 1 || v["note"] != "trial" {
				t.Errorf("partial update %v", v)
			}
			return run
		case "POST runs/preview":
			var req runner.RunRequest
			if json.NewDecoder(h.Body).Decode(&req) != nil || !slices.Equal(req.Argv, argv) || req.Revision != 8 || req.Name != "baseline" || req.Target.GPU != target.GPU || req.Hold {
				t.Errorf("wrong resubmission %+v", req)
			}
			previews.Add(1)
			return runner.Run{ID: exampleReadID, State: "ready", Plan: &runner.RunPlan{Digest: "new"}}
		}
		return nil
	})
	for _, args := range [][]string{
		{"runs", "--project", "Demo", "--state", "failed", "--search", "A & B", "--offset", "30"},
		{"status", exampleRunID, "--watch"},
		{"annotate", exampleRunID, "--note", "trial"},
	} {
		if out, err := invoke(t, args...); err != nil || !strings.Contains(out, "137") || !strings.Contains(out, "被终止") {
			t.Errorf("%v %s %v", args, out, err)
		}
	}
	out, err := invoke(t, "rerun", exampleRunID)
	if err != nil || !strings.Contains(out, "run --confirm "+exampleReadID) || previews.Load() != 1 {
		t.Fatalf("rerun %s %v", out, err)
	}
}

func TestResultCommands_FollowAfterReadEvicted(t *testing.T) {
	var calls atomic.Int32
	resultServer(t, func(key string, h *http.Request) any {
		switch key {
		case "GET runs/" + exampleRunID:
			now := time.Now()
			return runner.Run{ID: exampleRunID, Finished: &now, State: "succeeded"}
		case "GET results/" + exampleReadID:
			return responseError{Code: 404, Message: "记录不存在"}
		case "POST runs/" + exampleRunID + "/results":
			task := readTask(t, h)
			req, res := task.Request, task.Result
			n := calls.Add(1)
			if n == 1 {
				res.Data, res.NextOffset, res.Cursor = []byte("abc"), 3, "c"
				return task
			}
			if req.Offset != 3 || req.Cursor != "c" || req.Tail != 0 {
				t.Errorf("wrong resumed read %+v", req)
			}
			if n == 2 {
				task.State, task.Result = "running", nil
			} else {
				res.Data, res.NextOffset = []byte("de"), 5
			}
			return task
		}
		return nil
	})
	out, err := invoke(t, "logs", exampleRunID, "-f")
	if err != nil || out != "abcde" || calls.Load() != 3 {
		t.Fatalf("follow %q %v", out, err)
	}
}
