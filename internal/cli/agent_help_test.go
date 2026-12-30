package cli

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func getAgentHelp(t *testing.T, args ...string) agentGuide {
	t.Helper()
	text, err := invoke(t, append([]string{"help-agent", "--json"}, args...)...)
	var g agentGuide
	if err != nil || json.Unmarshal([]byte(text), &g) != nil || g.Schema != 1 || g.Version == "" {
		t.Fatalf("help-agent %q: %v %s", args, err, text)
	}
	return g
}

func TestRun_AgentCommandOffline(t *testing.T) {
	t.Setenv("LABHERD_CONFIG", "/unavailable/personal-settings")
	t.Setenv("LABHERD_CONTROLLER_URL", "invalid://secret-value")
	full := getAgentHelp(t)
	for name, want := range full.Commands {
		t.Run(name, func(t *testing.T) {
			g := getAgentHelp(t, name)
			if len(g.Commands) != 1 || !reflect.DeepEqual(g.Commands[name], want) ||
				!reflect.DeepEqual(g.ExitCodes, full.ExitCodes) || len(g.Guidance) == 0 || len(g.Guidance) >= len(full.Guidance) {
				t.Fatalf("incorrect command scope for %s", name)
			}
			c := g.Commands[name]
			if name == "runner" {
				if c.JSONMode != "none" {
					t.Fatal("runner has no JSON stream")
				}
			} else if len(c.Fields) == 0 || !slices.Contains([]string{"object", "jsonl", "jsonl_on_watch"}, c.JSONMode) {
				t.Fatalf("missing output contract for %s", name)
			}
			text, err := invoke(t, "help-agent", name, "--json")
			var other agentGuide
			if err != nil || json.Unmarshal([]byte(text), &other) != nil || !reflect.DeepEqual(other, g) ||
				strings.Contains(text, "personal-settings") || strings.Contains(text, "secret-value") {
				t.Fatalf("unexpected scoped JSON %v %s", err, text)
			}
			plain, err := invoke(t, "help-agent", name)
			if err != nil || !strings.Contains(plain, c.Usage) || !strings.Contains(plain, c.Output) {
				t.Fatalf("incomplete text guide: %v %s", err, plain)
			}
		})
	}
}

func TestRun_AgentOutputContracts(t *testing.T) {
	g := getAgentHelp(t)
	for _, test := range []struct {
		name, mode, field, state string
	}{
		{"nodes", "object", "nodes[].gpus[].load", "free"},
		{"doctor", "object", "reports[].result.status", "unknown"},
		{"run", "object", "plan.inputs[].copy", "ready"},
		{"runs", "object", "runs[].exit_code", "succeeded"},
		{"status", "jsonl_on_watch", "cancel_requested", "unknown"},
		{"transfers", "jsonl_on_watch", "jobs[].cleanup", "paused"},
		{"jobs", "object", "jobs[].confirmable", "done"},
		{"pull", "object", "result.conflicts", "ready"},
		{"results", "object", "tasks[].run_id", "failed"},
		{"files", "jsonl", "entries[].size", ""},
		{"tail", "jsonl", "reset", ""},
	} {
		c := g.Commands[test.name]
		if c.JSONMode != test.mode || c.Fields[test.field] == "" || test.state != "" && c.States[test.state] == "" {
			t.Errorf("incomplete output contract for %s", test.name)
		}
	}
}

func TestRun_AgentTopics(t *testing.T) {
	t.Setenv("LABHERD_CONFIG", "/unavailable/personal-settings")
	g := getAgentHelp(t, "guide")
	if len(g.Guides) != 3 || len(g.Commands) > 0 || g.Markdown != "" {
		t.Fatal("expected a tutorial index only")
	}
	for _, args := range [][]string{{"guide", "train"}, {"guide", "recover"}, {"guide", "pull"}, {"template"}} {
		if len(args) > 1 && g.Guides[args[1]] == "" {
			t.Fatalf("unlisted guide %s", args[1])
		}
		markdown, err := invoke(t, append([]string{"help-agent"}, args...)...)
		v := getAgentHelp(t, args...)
		if err != nil || !strings.HasPrefix(markdown, "#") || markdown != v.Markdown || len(v.Commands) != 0 {
			t.Fatalf("resource %v differs between text and JSON: %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"unknown"},
		{"run", "status"},
		{"run", "--confirm", exampleRunID},
		{"run", "--json", "--json"},
		{"template", "AGENTS.md"},
		{"guide", "../assets/agents"},
		{"guide", "bad"},
		{"guide", "train", "pull"},
		{"--json", ""},
		{"--help", "run"},
	} {
		if out, err := invoke(t, append([]string{"help-agent"}, args...)...); err == nil || out != "" {
			t.Fatalf("accepted invalid topic %q", args)
		}
	}
}

// Use the tutorial's argv against an isolated workspace. No shell, credentials,
// remote filesystem, or GPU is needed. Assert which identifiers reach each API.
func TestRun_AgentGuideExamples(t *testing.T) {
	const jobID = "01234567-abcd-4000-8123-456789abcdef"
	target := runner.Target{Node: "work", Storage: "/data/work", GPU: "GPU-123"}
	reg := &runner.Registration{Execution: true, Results: true, Transfers: true, Nodes: []runner.Node{
		{ID: "work", Alias: "train", Storage: []runner.Directory{{Path: "/data/work"}}},
	}}
	task := runner.ResultTask{
		ID: examplePullID, RunID: exampleRunID, State: "ready",
		Request: runner.FileRequest{Action: "pull", Path: "checkpoints/best.pt"}, Result: &runner.FileResult{Destination: "/work/results"},
	}
	resultServer(t, func(key string, r *http.Request) any {
		switch key {
		case "GET /api/v1/nodes":
			return json.RawMessage(exampleNodes)
		case "GET projects":
			return catalog{"projects": {{"name": "demo", "id": exampleReadID, "revision": 1}}}
		case "GET preparations":
			return runner.Overview{Runner: reg}
		case "POST runs/preview":
			var req runner.RunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.Target, target) ||
				!slices.Equal(req.Argv, []string{"python", "train.py", "--lr", "0.0001"}) {
				t.Errorf("wrong target or training arguments: %+v %v", req, err)
			}
			return runner.Run{ID: exampleRunID, State: "ready", Plan: &runner.RunPlan{Argv: req.Argv}}
		case "POST runs/" + exampleRunID + "/confirm":
			return runner.Run{ID: exampleRunID, State: "preparing", Confirmed: true}
		case "POST jobs/" + jobID + "/resume":
			return runner.Job{ID: jobID, State: "queued", Resumable: true}
		case "POST runs/" + exampleRunID + "/results":
			var req runner.FileRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req != task.Request {
				t.Errorf("wrong pull request: %+v %v", req, err)
			}
			return task
		case "GET results/" + examplePullID:
			return task
		case "POST results/" + examplePullID + "/confirm":
			return runner.ResultTask{ID: examplePullID, RunID: exampleRunID, State: "queued"}
		case "GET results":
			if r.URL.Query().Get("run_id") != exampleRunID {
				t.Error("results must be filtered by run id")
			}
			return runner.ResultTasks{Tasks: []runner.ResultTask{task}}
		}
		return nil
	})
	replace := strings.NewReplacer("RUN_ID", exampleRunID, "JOB_ID", jobID, "TASK_ID", examplePullID)
	for _, tc := range []struct{ topic, prefix, field, expected string }{
		{"train", "labherd run demo ", "state", "ready"},
		{"train", "labherd run --confirm ", "state", "preparing"},
		{"recover", "labherd transfers resume ", "id", jobID},
		{"pull", "labherd pull RUN_ID ", "id", examplePullID},
		{"pull", "labherd pull --confirm ", "run_id", exampleRunID},
		{"pull", "labherd results ", "tasks", ""},
	} {
		_, tail, ok := strings.Cut(getAgentHelp(t, "guide", tc.topic).Markdown, "\n"+tc.prefix)
		if !ok {
			t.Fatalf("missing %s example in %s", tc.prefix, tc.topic)
		}
		line, _, _ := strings.Cut(tail, "\n")
		args := strings.Fields(replace.Replace(tc.prefix + line))
		out, err := invoke(t, args[1:]...)
		var got record
		if err != nil || json.Unmarshal([]byte(out), &got) != nil || got[tc.field] == nil ||
			tc.expected != "" && got[tc.field] != tc.expected {
			t.Fatalf("%v returned %s %v", args, out, err)
		}
	}
}
