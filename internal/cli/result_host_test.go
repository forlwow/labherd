package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestExecuteResult_RunningThenCleanup(t *testing.T) {
	cfg, allowed, r, bin := exampleRun(t)
	dest := filepath.Join(t.TempDir(), "out")
	box := cfg.Nodes["box"]
	box.Storage = append(box.Storage, root{Path: dest, Mount: box.Storage[0].Mount, Uses: []string{"output"}})
	cfg.Nodes["box"] = box
	r.Work.Target.Paths = map[string]string{"output": dest}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	run := func() runner.RunUpdate { return executeRun(t.Context(), cfg, allowed, r, func(runner.RunUpdate) {}) }
	pre := run()
	if pre.State != "ready" {
		t.Fatalf("preview %+v", pre)
	}
	r.Confirmed, r.State, r.Plan = true, "preparing", pre.Plan
	launch := run()
	if launch.State != "running" {
		t.Fatalf("launch %+v", launch)
	}
	r.Container, r.State, r.OutputPath = launch.Container, launch.State, launch.OutputPath
	path := r.OutputPath
	logs := filepath.Join(filepath.Dir(path), "logs")
	code := filepath.Join(r.Work.Target.Storage, ".labherd", "runs", r.ID)
	local := filepath.Join(r.Work.Source, ".labherd", "results", r.ID)
	exec := func(req runner.FileRequest) (runner.FileResult, error) {
		return executeResult(t.Context(), cfg, allowed, runner.ResultTask{RunID: r.ID, Run: &r, Request: req}, nil)
	}
	check := func(req runner.FileRequest) runner.FileResult {
		t.Helper()
		v, err := exec(req)
		if err != nil {
			t.Fatalf("request %+v: %v", req, err)
		}
		return v
	}
	reject := func(req runner.FileRequest) {
		t.Helper()
		if v, err := exec(req); err == nil {
			t.Fatalf("unsafe request accepted %+v: %+v", req, v)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(path, text string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Clean(path)); err != nil || string(b) != text {
			t.Fatalf("bad contents in %s (%d bytes, %v)", path, len(b), err)
		}
	}
	text := filepath.Join(path, "train.log")
	write(text, "first\nsecond\n")
	write(filepath.Join(logs, "stderr.log"), "error")
	write(filepath.Join(path, "x.bin"), "old")
	f := check(runner.FileRequest{Action: "files", Limit: 1})
	if len(f.Entries) != 1 || f.Entries[0].Name != "train.log" || f.Cursor == "" {
		t.Fatalf("listing %+v", f)
	}
	f = check(runner.FileRequest{Action: "files", Cursor: f.Cursor})
	if len(f.Entries) != 1 || f.Entries[0].Name != "x.bin" || f.Cursor != "" {
		t.Fatalf("page %+v", f)
	}
	f = check(runner.FileRequest{Action: "stat", Area: "logs", Path: "stderr.log"})
	if f.Entry == nil || f.Entry.Size != 5 {
		t.Fatalf("stat %+v", f)
	}
	read := runner.FileRequest{Action: "read", Path: "train.log", Tail: 1}
	f = check(read)
	if string(f.Data) != "second\n" || f.NextOffset != 13 || !f.EOF || f.Entry.Size != 13 {
		t.Fatalf("tail %+v", f)
	}
	read.Tail, read.Offset, read.Cursor = 0, f.NextOffset, f.Cursor
	app, err := os.OpenFile(filepath.Clean(text), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.WriteString("third\n")
	if app.Close() != nil || err != nil {
		t.Fatal("append")
	}
	if f = check(read); string(f.Data) != "third\n" || f.Reset {
		t.Fatalf("append %+v", f)
	}
	// Equal-length in-place edits in the middle escape both boundary samples.
	write(text, strings.Repeat("a", 8192))
	middle := runner.FileRequest{Action: "read", Path: "train.log"}
	f = check(middle)
	middle.Cursor, middle.Offset = f.Cursor, f.NextOffset
	write(text, strings.Repeat("a", 1024)+"b"+strings.Repeat("a", 7167))
	if f = check(middle); !f.Reset || len(f.Data) != 8192 || f.Data[1024] != 'b' {
		t.Fatal("missed an in-place edit")
	}
	write(text, "new file which grew rapidly\n")
	if f = check(read); !f.Reset || !strings.HasPrefix(string(f.Data), "new") {
		t.Fatalf("rewrite %+v", f)
	}
	if _, err = os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("read created a local copy %v", err)
	}
	reject(runner.FileRequest{Action: "read", Path: "../manifest.json"})
	reject(runner.FileRequest{Action: "read", Path: "/etc/passwd"})
	if err = os.Symlink(text, filepath.Join(path, "link")); err != nil {
		t.Fatal(err)
	}
	reject(runner.FileRequest{Action: "read", Path: "link"})
	reject(runner.FileRequest{Action: "pull"})
	if err = os.Remove(filepath.Join(path, "link")); err != nil {
		t.Fatal(err)
	}
	single := runner.FileRequest{Action: "pull", Path: "train.log"}
	preview := check(single)
	if preview.Version == "" || preview.Files != 1 || preview.Destination != filepath.Join(local, "output", "train.log") {
		t.Fatalf("pull preview %+v", preview)
	}
	if _, err = os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("preview wrote files %v", err)
	}
	write(text, "new file which grew rapidly\nlater\n")
	single.Version = preview.Version
	check(single)
	expect(preview.Destination, "new file which grew rapidly\n")
	pull := runner.FileRequest{Action: "pull"}
	f = check(pull)
	if f.Conflicts != 1 || f.Files != 2 {
		t.Fatalf("conflicts %+v", f)
	}
	pull.Version = f.Version
	reject(pull)
	pull.Overwrite, pull.Version = true, ""
	pull.Version = check(pull).Version
	write(filepath.Join(path, "x.bin"), "updated")
	reject(pull)
	pull.Version = ""
	pull.Version = check(pull).Version
	check(pull)
	expect(preview.Destination, "new file which grew rapidly\nlater\n")
	expect(filepath.Join(local, "output", "x.bin"), "updated")
	clean := runner.FileRequest{Action: "clean"}
	reject(clean)
	write(filepath.Join(bin, "exit"), "0")
	done := run()
	if done.State != "succeeded" {
		t.Fatalf("status %+v", done)
	}
	r.State, r.Finished = done.State, done.Finished
	clean.Version = check(clean).Version
	write(filepath.Join(code, "tmp", "new"), "keep")
	reject(clean)
	clean.Version = ""
	clean.Version = check(clean).Version
	check(clean)
	expect(text, "new file which grew rapidly\nlater\n")
	check(runner.FileRequest{Action: "read", Path: "train.log"})
	if _, err = os.Stat(filepath.Join(code, "tmp")); !os.IsNotExist(err) {
		t.Fatalf("temp dir still exists %v", err)
	}
	if _, err = os.Stat(filepath.Join(code, "owner.json")); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteResult_Resume(t *testing.T) {
	cfg, allowed, r, _ := exampleRun(t)
	run := func() runner.RunUpdate { return executeRun(t.Context(), cfg, allowed, r, func(runner.RunUpdate) {}) }
	r.Plan = run().Plan
	r.Confirmed, r.State = true, "preparing"
	launch := run()
	if launch.State != "running" {
		t.Fatalf("launch %+v", launch)
	}
	r.State, r.Container, r.OutputPath = launch.State, launch.Container, launch.OutputPath
	bytesToCopy := bytes.Repeat([]byte("12345678"), 256*1024)
	file := filepath.Join(r.OutputPath, "metrics.jsonl")
	if err := os.WriteFile(file, bytesToCopy, 0o600); err != nil {
		t.Fatal(err)
	}
	task := runner.ResultTask{RunID: r.ID, Run: &r, Request: runner.FileRequest{Action: "pull", Path: "metrics.jsonl"}}
	preview, err := executeResult(t.Context(), cfg, allowed, task, nil)
	if err != nil {
		t.Fatal(err)
	}
	task.Request.Version = preview.Version
	cfg.pullRate = 1024 * 1024
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err = executeResult(ctx, cfg, allowed, task, func(p runner.Progress) {
		if p.Bytes > 0 {
			cancel()
		}
	}); err == nil {
		t.Fatal("interrupted pull succeeded")
	}
	if _, err = os.Stat(preview.Destination); !os.IsNotExist(err) {
		t.Fatal("partial file published")
	}
	parts, err := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(preview.Destination)), ".part-*"))
	if err != nil || len(parts) != 1 {
		t.Fatalf("no staged file %v %v", parts, err)
	}
	if data, err := os.Stat(parts[0]); err != nil || data.Size() <= 0 || data.Size() >= int64(len(bytesToCopy)) {
		t.Fatalf("unexpected partial file %v %v", data, err)
	}
	cfg.pullRate = 0
	// A new preview after an append should reuse the already received prefix.
	bytesToCopy = append(bytesToCopy, '\n')
	if err = os.WriteFile(file, bytesToCopy, 0o600); err != nil {
		t.Fatal(err)
	}
	task.Request.Version = ""
	newPreview, err := executeResult(t.Context(), cfg, allowed, task, nil)
	if err != nil || newPreview.Version == preview.Version {
		t.Fatalf("new preview after append: %+v %v", newPreview, err)
	}
	task.Request.Version = newPreview.Version
	if _, err = executeResult(t.Context(), cfg, allowed, task, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Clean(preview.Destination))
	if err != nil || !bytes.Equal(got, bytesToCopy) {
		t.Fatalf("corrupt after resume %v", err)
	}
	if _, err = os.Stat(parts[0]); !os.IsNotExist(err) {
		t.Fatalf("staging remained after transfer %v", err)
	}
}
