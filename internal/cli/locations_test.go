package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestRunStorage_Replicas(t *testing.T) {
	installTools(t)
	sample := `"status":"online","sample_status":"fresh","gpus":[{"uuid":"GPU-123","index":0},{"uuid":"GPU-456","index":1}]`
	url := serve(t, `{"nodes":[{"node_id":"dev",`+sample+`},{"node_id":"remote",`+sample+`}]}`)
	dir := t.TempDir()
	mount := testMount(t, dir)
	src, one, two := dir+"/原件", dir+"/盘一", dir+"/盘二"
	bin := t.TempDir()
	// #nosec G306 -- isolated executable shim exercises SSH quoting and pipe transport.
	if err := os.WriteFile(bin+"/ssh", []byte(`#!/bin/sh
while [ "$#" -gt 0 ] && [ "$1" != -i ]; do shift; done
[ "$2" = "/private/test key" ] || exit 1
shift 3
[ "$1" = remote ] || exit 1
shift
exec /bin/sh -c "$*"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("abc\n", 300000)
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(src+"/python", payload)
	if err := os.Symlink("python", src+"/python3"); err != nil {
		t.Fatal(err)
	}
	write(dir+"/外部数据.pth", "external")
	cfg := config{Controller: url, Nodes: map[string]target{
		"dev":    {ID: "dev", Local: true, Origins: []origin{{Kind: "environment", Name: "demo", Path: src, Mount: mount}, {Kind: "input", Path: dir + "/外部数据.pth", Mount: mount}}, Storage: []root{{Path: one, Mount: mount}}},
		"remote": {ID: "remote", SSH: "remote", keyFile: "/private/test key", Storage: []root{{Path: two, Mount: mount}, {Path: dir + "/small", Mount: mount, MaxWrite: "1M"}}},
	}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	deny := denyAction(manageReplica)
	if _, err := storageEndpoints(cfg, runner.Work{Request: runner.Request{Action: "scan"}}, deny); err != nil {
		t.Fatal("scan required permission to modify files", err)
	}
	for _, work := range []runner.Work{
		{Request: runner.Request{Action: "copy", Target: runner.Target{Node: "remote", Storage: two}}},
		{Request: runner.Request{Action: "clean"}, StorageWork: &runner.StorageWork{From: &runner.Location{Node: "dev", Root: one}}},
	} {
		if _, err := storageEndpoints(cfg, work, deny); err == nil {
			t.Fatal("modification allowed with read-only policy", work.Action)
		}
	}
	plan := &runner.StorageWork{Owner: "11111111-1111-1111-1111-111111111111", Assets: []runner.Asset{{Kind: "environment", Name: "demo", Source: "demo", ID: "123"}, {Kind: "input", Name: "input", Source: dir + "/外部数据.pth", ID: "456"}}}
	n := 0
	run := func(op string, from *runner.Location, node, root string, success bool) []runner.Location {
		t.Helper()
		n++
		plan.From = from
		j := runner.Job{ID: fmt.Sprintf("22222222-2222-2222-2222-%012d", n), Request: runner.Work{Request: runner.Request{Action: op, Target: runner.Target{Node: node, Storage: root}}, StorageWork: plan}}
		stages := map[string]runner.Progress{}
		j.Report = func(p runner.Progress) { stages[p.Stage] = p }
		r, err := runStorage(t.Context(), cfg, nil, j)
		if success && (op == "copy" || op == "move") {
			for _, phase := range []string{"接收与落盘", "读回校验与发布", "盘点", "任务共"} {
				if !strings.Contains(r.Message, phase) {
					t.Fatalf("missing transfer timing %q: %s", phase, r.Message)
				}
			}
			v := stages["verify"]
			if stages["transfer"].Total != from.Bytes || v.Bytes != from.Bytes || v.Files != from.Files || stages["scan"].Stage == "" || (op == "move" && stages["clean"].Stage == "") {
				t.Fatalf("unexpected %s progress %+v", op, stages)
			}
		}
		if (err == nil) != success || r.Inventory == nil || len(r.Inventory.Errors) > 0 {
			t.Fatalf("%s err=%v report=%+v", op, err, r.Inventory)
		}
		return r.Inventory.Locations
	}
	find := func(locs []runner.Location, kind, root string) *runner.Location {
		t.Helper()
		for _, l := range locs {
			if l.Kind == kind && l.Root == root {
				return &l
			}
		}
		t.Fatalf("missing %s %s %+v", kind, root, locs)
		return nil
	}
	initial := run("scan", nil, "", "", true)
	original := find(initial, "environment", "")
	if original.Bytes != uint64(len(payload)) || original.Files != 2 {
		t.Fatalf("bad metadata %+v", original)
	}
	run("clean", original, "", "", false)
	run("move", original, "remote", two, false)
	run("copy", original, "remote", dir+"/small", false)
	made := find(run("copy", original, "remote", two, true), "environment", two)
	if data, err := os.ReadFile(made.Path + "/python3"); err != nil || string(data) != payload {
		t.Fatal("copy mismatch", err)
	}
	moved := find(run("move", made, "dev", one, true), "environment", one)
	if _, err := os.Stat(made.Path); !os.IsNotExist(err) {
		t.Fatal("old copy remains", err)
	}
	if _, err := os.Stat(src + "/python"); err != nil {
		t.Fatal("original affected", err)
	}
	write(moved.Path+"/python", "new")
	changed := run("clean", moved, "", "", false)
	fresh := find(changed, "environment", one)
	plan.Assets = plan.Assets[1:]
	if locs := run("clean", fresh, "", "", true); len(locs) != 1 {
		t.Fatal("detached cleanup", locs)
	}
	item := find(initial, "input", "")
	single := find(run("copy", item, "dev", one, true), "input", one)
	if data, err := os.ReadFile(single.Path); err != nil || string(data) != "external" {
		t.Fatal("single file", err)
	}
	write(item.Path, "replaced")
	plan.From = item
	stale := runner.Work{Request: runner.Request{Action: "copy", Target: runner.Target{Node: "remote", Storage: two}}, StorageWork: plan}
	_, err := runStorage(t.Context(), cfg, nil, runner.Job{ID: "33333333-3333-3333-3333-333333333333", Request: stale})
	if err == nil || !strings.Contains(err.Error(), "来源已变化") {
		t.Fatal("missing source diagnostic", err)
	}
	if err := os.Symlink(src, filepath.Join(filepath.Dir(single.Path), "extra")); err != nil {
		t.Fatal(err)
	}
	// An unexpected extra file may not be removed along with the managed payload.
	plan.From = single
	r, err := runStorage(t.Context(), cfg, nil, runner.Job{Request: runner.Work{Request: runner.Request{Action: "clean"}, StorageWork: plan}})
	if err == nil || r.Inventory == nil || r.Inventory.Errors["dev"] == "" {
		t.Fatal("unexpected entry was not rejected", err)
	}
	if _, err := os.Stat(src + "/python"); err != nil {
		t.Fatal("original affected", err)
	}
	if _, err := os.Stat(single.Path); err != nil {
		t.Fatal("unverified copy was deleted", err)
	}
}
