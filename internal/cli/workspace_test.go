package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestWorkspaceClient_SessionScope(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/workspace/projects" {
			t.Error("followed redirect outside the workspace")
			return
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c, err := newWorkspaceClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	c.User, c.Token = "id", strings.Repeat("s", 43)
	if err := c.persist(); err != nil {
		t.Fatal(err)
	}
	client, err := newWorkspaceClient(srv.URL+"/", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.request(t.Context(), "GET", "projects", nil, nil); err == nil {
		t.Fatal("redirect accepted")
	}
	if _, err := newWorkspaceClient(srv.URL+"/another", false); err == nil {
		t.Fatal("reused session for a different Controller")
	}
	// #nosec G302 -- deliberately weaken a dummy credential file under t.TempDir.
	if err := os.Chmod(c.path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newWorkspaceClient(srv.URL, false); err == nil {
		t.Fatal("accepted readable credential")
	}
}

func TestResolveDisk_Manual(t *testing.T) {
	n := runner.Node{Storage: []runner.Directory{
		{Mount: "/data", Path: "/data/code"},
		{Mount: "/data", Path: "/data/output", Uses: []string{"output"}},
	}}
	if path, err := resolveDisk(n, "/data", "code"); err != nil || path != "/data/code" {
		t.Fatalf("path %q error %v", path, err)
	}
	if _, err := resolveDisk(n, "/data", "output"); err == nil {
		t.Fatal("picked one of two authorized directories without confirmation")
	}
	if _, err := resolveDisk(n, "/data/output", "code"); err == nil {
		t.Fatal("ignored directory purpose")
	}
	for _, flag := range []string{"--disk", "--gpu", "--node", "--sync"} {
		if _, err := invoke(t, "prepare", "demo", flag, ""); err == nil || !strings.Contains(err.Error(), flag) {
			t.Errorf("empty %s: %v", flag, err)
		}
	}
}
