package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func exampleRun(t *testing.T) (config, map[string]os.FileInfo, runner.Run, string) {
	t.Helper()
	bin := installRunTools(t)
	source := t.TempDir()
	dst := filepath.Join(t.TempDir(), "target")
	dataset := filepath.Join(t.TempDir(), "dataset")
	if err := os.WriteFile(filepath.Join(source, "train.py"), []byte("a=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataset, []byte("samples"), 0o600); err != nil {
		t.Fatal(err)
	}
	mount := testMount(t, source)
	cfg := config{Controller: serve(t, exampleNodes), Nodes: map[string]target{"box": {ID: "work", Local: true, Origins: []origin{{Kind: "dataset", Mount: mount, Path: dataset}}, Storage: []root{{Mount: mount, Path: dst}}}}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	r := runner.Run{
		ID: "bfe6b77d-c0d3-4cf5-8aba-5df083904cb4", Owner: "18d47054-f2ca-40d8-a44e-ed572924101d", State: "inspecting",
		Command: "python train.py --lr 'one value' ''", Assets: []runner.Asset{{Kind: "dataset", ID: "data", Source: dataset, Name: "data"}},
		Work: runner.Work{Request: runner.Request{
			ProjectID: "f35034a1-ee4f-4a79-8439-bd4cf32dfb4d", Revision: 1, Action: "run",
			Target: runner.Target{Node: "work", GPU: "GPU-123", Storage: dst},
		}, Source: source, Dataset: dataset, Output: filepath.Join(source, "save")},
	}
	return cfg, map[string]os.FileInfo{source: info}, r, bin
}

func TestRunExperiment_Lifecycle(t *testing.T) {
	cfg, allowed, r, bin := exampleRun(t)
	run := func() runner.RunUpdate { return executeRun(t.Context(), cfg, allowed, r, func(runner.RunUpdate) {}) }
	u := run()
	if u.State != "ready" || u.Plan == nil || !slices.Equal(u.Plan.Argv, []string{"python", "train.py", "--lr", "one value", ""}) || len(u.Plan.Inputs) != 1 || !u.Plan.Inputs[0].Copy {
		t.Fatalf("preview %+v", u)
	}
	if _, err := os.Stat(r.Work.Target.Storage); !os.IsNotExist(err) {
		t.Fatalf("preview wrote files %v", err)
	}
	r.State, r.Plan = "preparing", u.Plan
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r = runner.Run{}
	if err = json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	u = run()
	if u.State != "running" || u.Container == "" || u.Inventory == nil || len(u.Inventory.Locations) != 2 {
		t.Fatalf("launch %+v", u)
	}
	if err = os.WriteFile(filepath.Join(r.Work.Source, "train.py"), []byte("a=2"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Container, r.State = u.Container, "unknown"
	allowed = nil
	if u = run(); u.State != "running" || u.Container != r.Container {
		t.Fatalf("recovery %+v", u)
	}
	if err = os.WriteFile(filepath.Join(bin, "exit"), []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u = run(); u.State != "succeeded" || u.ExitCode == nil || *u.ExitCode != 0 {
		t.Fatalf("outcome %+v", u)
	}
	r.ID = "db7e848f-b093-4de4-9e25-87fadce28e7d"
	r.Container, r.Plan, r.State = "", nil, "inspecting"
	info, err := os.Stat(r.Work.Source)
	if err != nil {
		t.Fatal(err)
	}
	allowed = map[string]os.FileInfo{r.Work.Source: info}
	if u = run(); u.State != "ready" || u.Plan.Inputs[0].Copy {
		t.Fatalf("reuse %+v", u)
	}
}

func TestRunExperiment_RefusesDrift(t *testing.T) {
	cfg, allowed, r, _ := exampleRun(t)
	run := func() runner.RunUpdate { return executeRun(t.Context(), cfg, allowed, r, func(runner.RunUpdate) {}) }
	preview := run()
	if preview.State != "ready" {
		t.Fatalf("preview %v", preview)
	}
	r.State, r.Plan = "preparing", preview.Plan
	r.Plan.Argv[0] = "changed"
	if u := run(); u.State != "failed" || !strings.Contains(u.Message, "预览") {
		t.Fatalf("changed plan %+v", u)
	}
	r.Plan.Argv[0] = "python"
	if err := os.WriteFile(filepath.Join(r.Work.Source, "train.py"), []byte("a=2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := run(); u.State != "failed" || !strings.Contains(u.Message, "源码") {
		t.Fatalf("changed files %+v", u)
	}
	r.State = "unknown"
	if u := run(); u.State != "unknown" {
		t.Fatalf("missing container %+v", u)
	}
	if _, err := os.Stat(r.Work.Target.Storage); !os.IsNotExist(err) {
		t.Errorf("unexpected writes %v", err)
	}
	r.CancelRequested = true
	if u := run(); u.State != "canceled" {
		t.Fatalf("cancel %+v", u)
	}
}

func TestRunExperiment_WaitPinsSource(t *testing.T) {
	cfg, allowed, r, _ := exampleRun(t)
	u := executeRun(t.Context(), cfg, allowed, r, func(runner.RunUpdate) {})
	if u.State != "ready" {
		t.Fatalf("preview %v", u)
	}
	r.State, r.Plan = "preparing", u.Plan
	cfg.Controller = serve(t, strings.Replace(exampleNodes, `"load":"free"`, `"load":"busy"`, 1))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u = executeRun(ctx, cfg, allowed, r, func(u runner.RunUpdate) {
		if u.State == "waiting" {
			if u.Inventory == nil || len(u.Inventory.Locations) != 2 {
				t.Error("waiting lost the published files")
			}
			if err := os.WriteFile(filepath.Join(r.Work.Source, "train.py"), []byte("a=2"), 0o600); err != nil {
				t.Error(err)
			}
			cancel()
		}
	})
	if ctx.Err() == nil {
		t.Fatalf("did not wait %+v", u)
	}
	file := filepath.Join(r.Work.Target.Storage, ".labherd", "snapshots", r.Work.ProjectID, r.Plan.SnapshotID, "train.py")
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil || string(data) != "a=1" {
		t.Fatalf("source changed %q %v", data, err)
	}
}

func TestRunExperiment_SharedInitialBaseline(t *testing.T) {
	cfg, allowed, first, _ := exampleRun(t)
	second := first
	second.ID = "db7e848f-b093-4de4-9e25-87fadce28e7d"
	second.Work.Target.GPU = "GPU-456"
	// Both previews see an empty target before either GPU confirms.
	sessions := []*runSession{}
	for _, r := range []runner.Run{first, second} {
		s := &runSession{cfg: cfg, allowed: allowed, run: r, send: func(runner.RunUpdate) {}}
		u, err := s.process(t.Context(), false)
		if err != nil || u.State != "ready" || u.Plan.SnapshotID != r.ID {
			t.Fatalf("preview %+v, %v", u, err)
		}
		s.run.State, s.run.Plan = "preparing", u.Plan
		sessions = append(sessions, s)
	}
	for i, s := range sessions {
		res, err := s.code(t.Context())
		if err != nil || res.SnapshotID != s.run.ID || res.SourceDigest != s.run.Plan.Digest ||
			res.Inventory == nil || len(res.Inventory.Locations) != 1 || res.Inventory.Locations[0].Current != (i == 0) {
			t.Fatalf("freeze %d %+v, %v", i, res, err)
		}
		if i == 1 && res.Transfer != 0 {
			t.Fatal("second copy did not reuse the identical files on the target")
		}
	}
}
