package cli

import (
	"os/exec"
	"strings"
	"testing"
)

func TestConfig_StoragePolicy(t *testing.T) {
	for _, entry := range []string{"uses: [unknown]", "uses: [code, code]", "uses: []", "max_write: -1", "budget: {}", "max_write_bytes: 42"} {
		if _, err := readConfig(writeConfig(t, "nodes: {a: {id: work, local: true, storage: [{mount: /a, path: /a/x, "+entry+"}]}}")); err == nil {
			t.Fatal(entry)
		}
	}
}

func TestPolicies_FilterBeforeAuthorization(t *testing.T) {
	user := principal{ID: "owner", Role: roleUser}
	node := target{ID: "worker", Storage: []root{
		{Path: "/data/input", OwnerID: "other", Uses: []string{"dataset"}},
		{Path: "/data/results", OwnerID: user.ID, Uses: []string{"output"}},
	}}
	policy := policies{authorizer: personalPolicy{}}
	selected, err := policy.prepare(t.Context(), user, node, options{purpose: "output", write: true})
	if err != nil || len(selected.Storage) != 1 || selected.Storage[0].Path != "/data/results" {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	for _, option := range []options{{storage: "/data/input"}, {purpose: "code"}} {
		if _, err := policy.prepare(t.Context(), user, node, option); err == nil {
			t.Fatalf("unexpected access for %+v", option)
		}
	}
}

func testMount(t *testing.T, dir string) string {
	t.Helper()
	findMount := exec.CommandContext(t.Context(), "findmnt", "-no", "TARGET", "-T", ".")
	findMount.Dir = dir
	mount, err := findMount.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(mount))
}
