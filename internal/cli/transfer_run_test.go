package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func TestRunExperiment_MemoryInputs(t *testing.T) {
	// Gate only the local disk writer inside this fixture. The two transfers,
	// pins, Docker argument construction, recovery and final release are real.
	probe, err := os.MkdirTemp("/dev/shm", "labherd-memory-probe-")
	if err != nil {
		t.Skipf("no writable tmpfs: %v", err)
	}
	if err = os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	cfg, allowed, first, bin := exampleRun(t)
	cfg.Controller = serve(t, strings.ReplaceAll(exampleNodes, `"load":"low"`, `"load":"free"`))
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cfg.transfers, cfg.digests = true, &digestCache{}
	first.Work.Target.Cache = "memory"
	second := first
	second.ID = exampleRunID
	second.Work.Target.GPU = "GPU-456"
	gate := filepath.Join(bin, "resume-writer")
	unblock := func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	defer unblock()
	previous := transferSource
	defer func() { transferSource = previous }()
	t.Setenv("LABHERD_TEST_GATE", gate)
	transferSource += `
_original_materialize = _transfer_materialize
def _transfer_materialize(*args):
    for _ in range(1600):
        if os.path.exists(os.environ["LABHERD_TEST_GATE"]):
            break
        time.sleep(.025)
    _original_materialize(*args)
`
	run := func(r runner.Run) runner.RunUpdate {
		return executeRun(ctx, cfg, allowed, r, func(runner.RunUpdate) {})
	}
	for _, r := range []*runner.Run{&first, &second} {
		u := run(*r)
		if u.State != "ready" || u.Plan == nil || len(u.Plan.Inputs) != 1 || !u.Plan.Inputs[0].Copy {
			t.Fatalf("preview %+v", u)
		}
		r.Plan, r.State = u.Plan, "preparing"
	}
	key := first.Plan.Inputs[0].CopyID
	if key != second.Plan.Inputs[0].CopyID {
		t.Fatal("conflicting target copy IDs")
	}
	var memoryPath string
	for _, r := range []*runner.Run{&first, &second} {
		u := run(*r)
		if u.State != "running" || u.Container == "" || u.Inventory == nil || len(u.Inventory.Locations) != 1 || u.Inventory.Locations[0].Kind != "code" {
			t.Fatalf("expected mounted memory input and only code in persistent inventory, got %+v", u)
		}
		r.Container, r.State = u.Container, "running"
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(bin, "labherd-"+r.ID)))
		if err != nil {
			t.Fatal(err)
		}
		var container struct{ Args []string }
		if err = json.Unmarshal(raw, &container); err != nil {
			t.Fatal(err)
		}
		end := ",dst=" + r.Work.Dataset + ",bind-recursive=disabled,readonly"
		i := slices.IndexFunc(container.Args, func(arg string) bool {
			return strings.HasPrefix(arg, "type=bind,src=/dev/shm/") && strings.HasSuffix(arg, end)
		})
		if i < 0 {
			t.Fatal("missing read-only tmpfs input")
		}
		path := strings.TrimSuffix(strings.TrimPrefix(container.Args[i], "type=bind,src="), end)
		if memoryPath != "" && memoryPath != path {
			t.Fatal("did not share memory copy")
		}
		memoryPath = path
	}
	disk := filepath.Join(first.Work.Target.Storage, ".labherd", "copies", first.Owner, key, "data")
	if _, err = os.Stat(disk); !os.IsNotExist(err) {
		t.Fatal("published incomplete disk copy", err)
	}
	unblock()
	deadline := time.Now().Add(12 * time.Second)
	for {
		if data, err := os.ReadFile(filepath.Clean(disk)); err == nil && string(data) == "samples" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("writer did not publish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for i, r := range []runner.Run{first, second} {
		if i == 0 {
			u := run(r)
			if u.State != "running" || u.Inventory == nil || len(u.Inventory.Locations) != 1 || u.Inventory.Locations[0].Path != disk {
				t.Fatalf("missing persistent status %+v", u)
			}
		}
		r.CancelRequested = true
		if u := run(r); u.State != "canceled" {
			t.Fatalf("stop %+v", u)
		}
		_, err := os.Stat(memoryPath)
		if i == 0 && err != nil || i == 1 && !os.IsNotExist(err) {
			t.Fatalf("reader %d memory release: %v", i, err)
		}
	}
	if data, err := os.ReadFile(first.Work.Dataset); err != nil || string(data) != "samples" {
		t.Fatal("original changed", err)
	}
}

func TestRunExperiment_MemoryUnavailable(t *testing.T) {
	cfg, allowed, r, _ := exampleRun(t)
	cfg.transfers, cfg.digests = true, &digestCache{}
	r.Work.Target.Cache = "memory"
	previous := transferSource
	defer func() { transferSource = previous }()
	transferSource += "\ndef _transfer_tmp(req, need): raise ValueError('可用内存不足')\n"
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func() runner.RunUpdate { return executeRun(ctx, cfg, allowed, r, func(runner.RunUpdate) {}) }
	u := run()
	if u.State != "ready" || u.Plan == nil {
		t.Fatalf("preview %+v", u)
	}
	r.Plan, r.State = u.Plan, "preparing"
	u = run()
	if u.State != "running" || u.Inventory == nil || len(u.Inventory.Locations) != 2 || !strings.Contains(u.Message, "可用内存不足") {
		t.Fatalf("disk fallback %+v", u)
	}
	for _, loc := range u.Inventory.Locations {
		if loc.Root != r.Work.Target.Storage {
			t.Fatalf("unexpected storage %+v", loc)
		}
	}
	r.Container, r.State, r.CancelRequested = u.Container, "running", true
	if u = run(); u.State != "canceled" {
		t.Fatalf("stop %+v", u)
	}
}
