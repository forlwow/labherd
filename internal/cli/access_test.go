package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type denyAction action

func (deny denyAction) authorize(_ principal, op action, _ resource) error {
	if op == action(deny) {
		return errors.New("denied by test policy")
	}
	return nil
}

func TestRun_AuthorizationBeforeProbe(t *testing.T) {
	serve(t, exampleNodes)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	marker := filepath.Join(bin, "called")
	t.Setenv("PROBE_MARKER", marker)
	for _, name := range []string{"ssh", "python3"} {
		// #nosec G306 -- 仅当前用户可执行的测试替身。
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > \"$PROBE_MARKER\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"local: true", "ssh: gpu"} {
		for _, row := range []struct {
			role, owner string
			policy      authorizer
		}{
			{"viewer", "me", personalPolicy{}},
			{"user", "other", personalPolicy{}},
			{"user", "me", denyAction(probeNode)},
			{"user", "me", denyAction(checkStorage)},
			{"user", "me", denyAction(testWrite)},
			{"user", "me", denyAction(testGPU)},
		} {
			writeConfig(t, "user: {id: me, role: "+row.role+"}\nnodes: {a: {id: work, "+mode+
				", storage: [{mount: /data, path: /data/jobs, owner_id: "+row.owner+"}]}}")
			if _, err := invoke(t, "nodes"); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := run(t.Context(), []string{"doctor", "--all", "--write-test", "--gpu-test", "image"}, &out, io.Discard, policies{authorizer: row.policy})
			if err == nil || !strings.Contains(out.String(), "denied") {
				t.Fatalf("%+v: %v %s", row, err, &out)
			}
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("unauthorized connection: %v", err)
	}
}

func TestConfig_PersonalIdentity(t *testing.T) {
	for _, user := range []string{"{id: a}", "{role: viewer}", "{id: a, role: admin}", "{id: a, role: operator}", "{id: a, role: unknown}"} {
		if _, err := readConfig(writeConfig(t, "user: "+user)); err == nil {
			t.Fatal(user)
		}
	}
	cfg, err := readConfig(writeConfig(t, "user: {id: researcher, role: user}\nnodes: {a: {id: work, ssh: alice@gpu, account: alice, storage: [{mount: /data, path: /data/jobs}]}}"))
	if err != nil || cfg.Nodes["a"].Storage[0].OwnerID != "researcher" || cfg.Nodes["a"].Account != "alice" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if (personalPolicy{}).authorize(cfg.identity(), "unknown", resource{NodeID: "work", OwnerID: "researcher"}) == nil {
		t.Fatal("unexpected permission")
	}
}

func TestRun_AccountMismatch(t *testing.T) {
	serve(t, exampleNodes)
	writeConfig(t, "nodes: {a: {id: work, local: true, account: deliberately-mismatched-user}}")
	out, err := invoke(t, "doctor", "--all", "--write-test", "--gpu-test", "image", "--json")
	if err == nil || !strings.Contains(out, "与配置") || strings.Contains(out, "recommended_path") {
		t.Fatalf("%s %v", out, err)
	}
}
