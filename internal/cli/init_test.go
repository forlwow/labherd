package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/forlwow/labherd/internal/common/onboarding"
)

func TestInit_ReviewAndIsolation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("LABHERD_CONFIG", "")
	marker := filepath.Join(dir, "probe")
	t.Setenv("PROBE_MARKER", marker)
	if err := os.Symlink("/bin/true", filepath.Join(dir, "rsync")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	// #nosec G306 -- executable test fixture in a private directory.
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(`#!/bin/sh
echo "$@" >> "$PROBE_MARKER"
echo '{"account":"alice2","rsync":{"status":"pass"},"gpu":{"status":"pass"},"docker":{"status":"pass"},"devices":[{"index":0,"container":{"status":"unknown"}}],"storage":[{"path":"/a/alice","mount":"/a","status":"unknown","usable_bytes":100}]}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	var disconnected atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/workspace/accounts":
			if r.Header.Get("X-LabHerd-User") != "alice" {
				t.Error("unexpected identity")
			}
			_, _ = io.WriteString(w, `{"user_id":"alice","accounts":[{"node_id":"work","account":"alice2","ssh_host":"compute","revision":"v1"},{"node_id":"other","account":"alice3","ssh_host":"gpu"}]}`)
		case "/api/v1/workspace/accounts/check":
			var update onboarding.Update
			raw, err := io.ReadAll(r.Body)
			if err != nil || r.Method != "POST" || json.Unmarshal(raw, &update) != nil || update.Revision != "v1" ||
				update.NodeID != "work" || strings.Contains(string(raw), "/a/alice") || !update.Check.Valid() ||
				len(update.Check.Disks) != 1 || update.Check.Disks[0].Status != "access" {
				t.Errorf("bad summary %s", raw)
			}
			if disconnected.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, "{}")
		case "/api/v1/nodes":
			_, _ = io.WriteString(w, exampleNodes)
		default:
			t.Errorf("unexpected API call %s", r.URL.Path)
		}
	}))
	defer s.Close()
	t.Setenv("LABHERD_CONTROLLER_URL", s.URL)
	c, err := newWorkspaceClient(s.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	c.User, c.Token = "alice", strings.Repeat("y", 43)
	if err = c.persist(); err != nil {
		t.Fatal(err)
	}
	args := []string{"init", "--json", "--node", "work", "--storage", "work=/a:/a/alice"}
	out, err := invoke(t, args...)
	var plan initPlan
	if err != nil || json.Unmarshal([]byte(out), &plan) != nil || plan.Confirm == "" || plan.Written || plan.Nodes["work"].SSH != "alice2@compute" || len(plan.Nodes) != 1 {
		t.Fatalf("%s %v", out, err)
	}
	if _, err = invoke(t, append(args, "--confirm", "different")...); err == nil {
		t.Fatal("accepted changed plan")
	}
	if _, err = invoke(t, append(args, "--write-test", "--confirm", plan.Confirm)...); err == nil {
		t.Fatal("changed write authorization")
	}
	for _, path := range []string{plan.Path, marker} {
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("side effect before confirmation %s", path)
		}
	}
	out, err = invoke(t, append(args, "--confirm", plan.Confirm)...)
	if err != nil || json.Unmarshal([]byte(out), &plan) != nil || !plan.Written || !plan.Synced["work"] || len(plan.Reports) != 1 {
		t.Fatalf("%v %s", err, out)
	}
	f, err := os.Stat(plan.Path)
	if err != nil || f.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", f, err)
	}
	cfg, err := readConfig(plan.Path)
	if err != nil || cfg.WorkspaceID != "alice" || cfg.identity().ID != "alice" || cfg.Nodes["work"].Storage[0].Path != "/a/alice" {
		t.Fatalf("bad config %v", err)
	}
	data, err := os.ReadFile(filepath.Clean(marker))
	if err != nil || !strings.Contains(string(data), "alice2@compute") || strings.Count(string(data), "\n") != 1 {
		t.Fatalf("unexpected probes %q", data)
	}
	if _, err = invoke(t, args...); err == nil {
		t.Fatal("overwrote existing configuration")
	}
	disconnected.Store(true)
	retry := append(args, "--config", filepath.Join(dir, "separate.yaml"))
	out, err = invoke(t, retry...)
	var second initPlan
	if err != nil || json.Unmarshal([]byte(out), &second) != nil || second.Confirm == "" {
		t.Fatal(err, out)
	}
	out, err = invoke(t, append(retry, "--confirm", second.Confirm)...)
	if err == nil || !strings.Contains(err.Error(), "未同步") || json.Unmarshal([]byte(out), &second) != nil || !second.Written || len(second.Synced) != 1 || second.Synced["work"] {
		t.Fatal(err, out)
	}
	if _, err = readConfig(second.Path); err != nil {
		t.Fatal(err)
	}
	c.User = "bob"
	if err = c.persist(); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"runner", "projects", "runs"} {
		if _, err = invoke(t, cmd); err == nil || !strings.Contains(err.Error(), "其他工作区") {
			t.Fatal(cmd, err)
		}
	}
}

func TestInit_NodeSelections(t *testing.T) {
	list := []onboarding.Account{{NodeID: "work", Login: "one", Host: "my-host"}, {NodeID: "other", Login: "two", Host: "test"}}
	nodes := []node{{ID: "work"}, {ID: "other"}}
	nodes[0].Host.Disks = []disk{{Mount: "/"}, {Mount: "/a"}}
	p := initPlan{Nodes: map[string]initNode{}}
	if err := p.selectNodes(list, nodes, privateOptions{node: "work"}, bufio.NewScanner(strings.NewReader("y\n\n/a/me\ny\n")), io.Discard); err != nil {
		t.Fatal(err)
	}
	if !p.Nodes["work"].Local || p.Nodes["work"].SSH != "" || len(p.Nodes["work"].Storage) != 1 || p.Nodes["other"].SSH != "two@test" {
		t.Fatal(p)
	}
	for _, bad := range []string{"work=/:/a/me", "work=/a:/a/.labherd/x", "unknown=/a:/a/a", "work=/missing:/missing/a"} {
		p.Nodes = map[string]initNode{}
		if err := p.selectNodes(list, nodes, privateOptions{inputs: []string{bad}}, nil, io.Discard); err == nil {
			t.Error(bad)
		}
	}
}
