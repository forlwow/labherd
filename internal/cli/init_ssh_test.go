package cli

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInit_KeyConsentAndReuse(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("requires OpenSSH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	for cmd, script := range map[string]string{
		"ssh": `if [ -n "$HOST_CHANGED" ]; then echo "REMOTE HOST IDENTIFICATION HAS CHANGED" >&2; exit 255; fi
if [ -f "$HOME/installed" ] && [ -n "$KEY" ]; then
  for arg do if [ "$arg" = "$KEY" ]; then echo alice; exit 0; fi; done
fi
echo "alice@train: Permission denied (publickey)" >&2; exit 255`,
		"ssh-copy-id": `[ "$1" = "-i" ] && [ "$2" = "./id_ed25519.pub" ] && [ -f "$2" ] && [ ! -f "$HOME/installed" ] && cp "$2" "$HOME/installed"`,
	} {
		// #nosec G306 -- executable in a private test directory.
		if err := os.WriteFile(filepath.Join(home, cmd), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dest := target{ID: "gpu", Account: "alice", SSH: "alice@train", ManagedKey: true}
	key := keyPath(home, "owner", dest)
	t.Setenv("KEY", key)
	run := func(reply string) error {
		return setupSSH(t.Context(), "owner", &dest, bufio.NewScanner(strings.NewReader(reply)), io.Discard)
	}
	t.Setenv("HOST_CHANGED", "yes")
	if run("y\n") == nil {
		t.Fatal("ignored host key change")
	}
	t.Setenv("HOST_CHANGED", "")
	if run("n\n") == nil {
		t.Fatal("ignored refusal")
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("generated a key without consent")
	}
	if err := run("y\n"); err != nil {
		t.Fatal(err)
	}
	cfg := config{WorkspaceID: "owner", Nodes: map[string]target{"gpu": dest}}
	dest.keyFile = ""
	cfg.Nodes["gpu"] = dest
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	dest = cfg.Nodes["gpu"]
	if dest.keyFile != key || keyPath(home, "other", dest) == key {
		t.Fatal("wrong key scope")
	}
	if err := run(""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key+".pub", []byte("unrelated key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ensureKey(t.Context(), key) == nil {
		t.Fatal("accepted a replaced public key")
	}
}
