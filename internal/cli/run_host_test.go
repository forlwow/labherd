package cli

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

//go:embed testdata/run_tools.py
var fakeRunTools []byte

func installRunTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"docker", "nvidia-smi"} {
		// #nosec G306 -- The fake commands run only in a private temporary directory.
		if err := os.WriteFile(filepath.Join(dir, name), fakeRunTools, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LABHERD_FAKE_DIR", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestRunHost_Lifecycle(t *testing.T) {
	installRunTools(t)
	test, err := os.ReadFile("testdata/run_host_test.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "python3", "-I", "-B", "-")
	cmd.Stdin = strings.NewReader(strings.Join([]string{probeSource, receiverSource, replicaSource, runHostSource, string(test)}, "\n"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("target helper: %v\n%s", err, out)
	}
}
