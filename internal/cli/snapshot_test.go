package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestExecuteJob_Incremental(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("requires rsync")
	}
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprint("ssh=", remote), func(t *testing.T) { testSnapshot(t, remote) })
	}
}

func testSnapshot(t *testing.T, remote bool) {
	t.Helper()
	serve(t, exampleNodes)
	bin := installTools(t)
	if err := os.Remove(filepath.Join(bin, "rsync")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "工作目录 1")
	tmp := t.TempDir()
	src := filepath.Join(tmp, "project")
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"data/items", "out/best.ckpt", ".env", ".env.dev", "id_rsa", ".git/config", ".labherd/results/example", "cache/__pycache__/x"} {
		write(name, "secret")
	}
	write(".labherdignore", "# generated\nwandb/\noptuna_*.db\n/pdvc/ops/build/\n")
	write("optuna_old.db", "secret")
	write("tools/wandb/log", "secret")
	write("pdvc/ops/build/kernel.so", "secret")
	write("weights/frozen.pth", "extra")
	write("weights/base.ckpt", strings.Repeat("a", 12345))
	write("配置 1.yaml", "old")
	write("src/train.py", "code")
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "external")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	n := target{ID: "work", Local: true, Storage: []root{{Path: dest, Mount: testMount(t, tmp)}}}
	if remote {
		// Exercise rsync's real remote-shell and server protocol with an isolated local transport.
		// #nosec G306 -- executable fixture under a private directory.
		if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(`#!/bin/sh
while [ "$#" -gt 0 ] && [ "$1" != -i ]; do shift; done
[ "$2" = "/private/test key" ] || exit 1
shift 2
if [ "$1" = -- ]; then shift; fi
[ "$1" = worker ] || exit 1
shift
exec /bin/sh -c "$*"
`), 0o700); err != nil {
			t.Fatal(err)
		}
		n.Local, n.SSH, n.keyFile = false, "worker", "/private/test key"
	}
	if !remote {
		write("private/unlinked.pth", "secret")
		n.Origins = []origin{{Kind: "dataset", Path: src + "/private", Mount: testMount(t, tmp)}}
	}
	cfg := config{Controller: os.Getenv("LABHERD_CONTROLLER_URL"), Nodes: map[string]target{"train": n}}
	if err = cfg.validate(); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]os.FileInfo{src: info}
	w := runner.Work{Request: runner.Request{ProjectID: "11111111-1111-1111-1111-111111111111", Revision: 1, Target: runner.Target{Node: "work", GPU: "GPU-123", Storage: dest}}, Source: src, Inputs: []string{src + "/weights/frozen.pth"}, Output: src + "/out", Dataset: src + "/data"}
	seq := 0
	run := func(action string, fail bool) runner.Result {
		t.Helper()
		seq++
		w.Action = action
		stages := map[string]runner.Progress{}
		report := func(p runner.Progress) { stages[p.Stage] = p }
		res, err := executeJob(t.Context(), cfg, allowed, runner.Job{Report: report, ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", seq), Request: w})
		if (err != nil) != fail {
			t.Fatalf("%s %v %+v", action, err, res)
		}
		if action == "sync" && !fail && res.Added+res.Changed+res.Deleted > 0 {
			sent, verified := stages["transfer"], stages["verify"]
			if verified.Stage == "" || sent.Total != res.Transfer || sent.Bytes != res.Transfer || verified.Bytes != res.Transfer {
				t.Fatalf("unexpected rsync progress %+v, expected %d", stages, res.Transfer)
			}
		}
		if action == "preview" && !fail {
			w.Digest, w.Selected = res.Digest, res.Storage
		}
		return res
	}
	preview := run("preview", false)
	if preview.Added != 3 || preview.Transfer != 12352 || !preview.Free || preview.GPU != "GPU-123" {
		t.Fatalf("preview: %+v", preview)
	}
	if _, err = os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("preview wrote to destination")
	}
	first := run("sync", false)
	if first.Snapshot == "" {
		t.Fatal("missing snapshot")
	}
	write("配置 1.yaml", "new")
	if err = os.Remove(src + "/src/train.py"); err != nil {
		t.Fatal(err)
	}
	write("new", "!")
	diff := run("preview", false)
	if diff.Transfer != 4 || diff.Changed != 1 || diff.Added != 1 || diff.Deleted != 1 {
		t.Fatalf("diff: %+v", diff)
	}
	write("new", "?")
	run("sync", true)
	run("preview", false)
	second := run("sync", false)
	read := func(path string) string {
		b, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if first.Snapshot == second.Snapshot || read(first.Snapshot+"/配置 1.yaml") != "old" || read(first.Snapshot+"/src/train.py") != "code" || read(second.Snapshot+"/配置 1.yaml") != "new" || read(second.Snapshot+"/new") != "?" {
		t.Fatal("inconsistent snapshots")
	}
	if _, err = os.Stat(second.Snapshot + "/src/train.py"); !os.IsNotExist(err) {
		t.Fatal("deleted file retained")
	}
	if run("preview", false).Transfer != 0 || run("sync", false).Snapshot != second.Snapshot {
		t.Fatal("unchanged source was not reused")
	}
	write("extra", "data")
	limit := uint64(10)
	n.Storage[0].MaxWriteBytes = &limit
	if run("preview", true).Shortfall == 0 {
		t.Fatal("no budget error")
	}
	n.Storage[0].MaxWriteBytes = nil
	run("preview", false)
	n.Storage[0].OwnerID = "other"
	run("sync", true)
	n.Storage[0].OwnerID = cfg.identity().ID
	diversion := t.TempDir()
	if err := os.Rename(dest, dest+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(diversion, dest); err != nil {
		t.Fatal(err)
	}
	run("sync", true)
	if entries, err := os.ReadDir(diversion); err != nil || len(entries) > 0 {
		t.Fatalf("wrote through a replaced path: %v %v", entries, err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dest+".saved", dest); err != nil {
		t.Fatal(err)
	}
	if !remote {
		// Interrupt a transfer after a partial write to the new staging directory.
		broken := filepath.Join(bin, "rsync")
		// #nosec G306 -- executable fixture under a private directory.
		if err := os.WriteFile(broken, []byte("#!/bin/sh\ncase \"$PWD\" in */.incoming-*) echo part > partial ;; esac\nexit 23\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		run("sync", true)
		if err := os.Remove(broken); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Dir(second.Snapshot)
		left, err := filepath.Glob(filepath.Join(parent, ".incoming-*"))
		if err != nil || len(left) > 0 || read(parent+"/current") != filepath.Base(second.Snapshot) {
			t.Fatalf("interruption affected published state: %v %v", left, err)
		}
		if read(run("sync", false).Snapshot+"/extra") != "data" {
			t.Fatal("retry did not publish new snapshot")
		}
	}
	if !remote {
		// Move a published snapshot, reuse it as the baseline, then clean only that copy.
		targetRoot := filepath.Join(tmp, "new-root")
		n.Storage = append(n.Storage, root{Path: targetRoot, Mount: testMount(t, tmp), OwnerID: cfg.identity().ID})
		cfg.Nodes["train"] = n
		plan := &runner.StorageWork{Owner: "22222222-2222-2222-2222-222222222222", Assets: []runner.Asset{{Kind: "code", ID: w.ProjectID, Name: "demo", Source: src}}}
		manage := func(action string, from *runner.Location) *runner.Location {
			t.Helper()
			seq++
			plan.From = from
			task := runner.Work{Request: runner.Request{Action: action, Target: runner.Target{Node: "work", Storage: targetRoot}}, StorageWork: plan}
			reply, err := executeJob(t.Context(), cfg, allowed, runner.Job{ID: fmt.Sprintf("33333333-3333-3333-3333-%012d", seq), Request: task})
			if err != nil || reply.Inventory == nil || len(reply.Inventory.Errors) > 0 {
				t.Fatalf("manage: %v %+v", err, reply.Inventory)
			}
			for _, loc := range reply.Inventory.Locations {
				if loc.Current {
					return &loc
				}
			}
			return nil
		}
		current := manage("scan", nil)
		if current == nil {
			t.Fatal("missing current snapshot")
		}
		moved := manage("move", current)
		if moved == nil || moved.Root != targetRoot {
			t.Fatalf("snapshot move failed: %+v", moved)
		}
		w.Target.Storage = targetRoot
		if run("preview", false).Transfer != 0 || run("sync", false).Snapshot != moved.Path {
			t.Fatal("moved snapshot cannot be reused")
		}
		if manage("clean", moved) != nil || run("preview", false).Transfer == 0 {
			t.Fatal("stale baseline after cleanup")
		}
		if read(first.Snapshot+"/配置 1.yaml") != "old" {
			t.Fatal("history affected")
		}
		w.Target.Storage = dest
	}
	w.Target.GPU = "GPU-999"
	run("preview", true)
	w.Target.GPU = ""
	w.Target.Storage = "/not-authorized"
	run("preview", true)
	w.Target.Storage = dest
	delete(allowed, src)
	run("preview", true)
}
