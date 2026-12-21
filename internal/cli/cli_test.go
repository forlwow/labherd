package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABHERD_CONFIG", path)
	return path
}

func TestConfig_RequiresExplicitTrustedTargets(t *testing.T) {
	for _, row := range []string{
		"id: work", "id: work, ssh: -oProxyCommand=x", "id: work, ssh: 'a b'", "id: work, local: true, ssh: x",
		"id: work, local: true, typo: hello", "id: work, local: true, storage: [{mount: /a, path: /a}]",
		"id: work, local: true, storage: [{mount: /a, path: /ab/work}]",
		"id: work, local: true, storage: [{mount: /a, path: /a/../work}]",
		"id: work, local: true, storage: [{mount: /a, path: /a/work, reserve: -1}]",
	} {
		if _, err := readConfig(writeConfig(t, "nodes: {gpu: {"+row+"}}")); err == nil {
			t.Fatal(row)
		}
	}
	if _, err := readConfig(writeConfig(t, "nodes: {}\n---\nnodes: {}")); err == nil {
		t.Fatal("accepted multiple documents")
	}
	cfg, err := readConfig(writeConfig(t, "nodes: {gpu: {id: work, ssh: user@alias, storage: [{mount: /a, path: '/a/research files', reserve: 1TiB}]}}"))
	if err != nil || cfg.Nodes["gpu"].Storage[0].ReserveBytes != 1<<40 {
		t.Fatalf("%+v %v", cfg, err)
	}
}
