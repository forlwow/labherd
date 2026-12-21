package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type exampleBudgets struct{}

func (exampleBudgets) budgetFor(_ context.Context, r resource) (budget, error) {
	if r.NodeID != "work" || r.OwnerID != "personal" || r.Mount == "" {
		return budget{}, errors.New("missing identity")
	}
	switch filepath.Base(r.Path) {
	case "unavailable":
		return budget{}, errors.New("unavailable")
	case "exhausted":
		return budget{QuotaRemaining: new(uint64)}, nil
	default:
		return budget{QuotaRemaining: new(uint64(64 << 20)), Committed: 1024}, nil
	}
}

func TestConfig_StoragePolicy(t *testing.T) {
	for _, entry := range []string{"uses: [unknown]", "uses: [code, code]", "uses: []", "max_write: -1", "budget: {}", "max_write_bytes: 42"} {
		if _, err := readConfig(writeConfig(t, "nodes: {a: {id: work, local: true, storage: [{mount: /a, path: /a/x, "+entry+"}]}}")); err == nil {
			t.Fatal(entry)
		}
	}
}

func TestRun_StorageBudgetAndPurpose(t *testing.T) {
	serve(t, exampleNodes)
	base := t.TempDir()
	installTools(t)
	mount := testMount(t, base)
	cfg := "nodes:\n  a:\n    id: work\n    local: true\n    storage:\n"
	for _, name := range []string{"unavailable", "exhausted", "ok", "other"} {
		use := "output"
		if name == "other" {
			use = "dataset"
		}
		cfg += "      - {mount: '" + mount + "', path: '" + filepath.Join(base, name) + "', uses: [" + use + "], max_write: 32M}\n"
	}
	writeConfig(t, cfg)
	policy := policies{personalPolicy{}, exampleBudgets{}}
	check := func(args ...string) (report, error) {
		t.Helper()
		var out bytes.Buffer
		flags := []string{"doctor", "--node", "a", "--json", "--gpu-test", "image", "--gpu", "0", "--write-test", "--need", "1M"}
		err := run(t.Context(), append(flags, args...), &out, io.Discard, policy)
		var got struct{ Reports []report }
		if json.Unmarshal(out.Bytes(), &got) != nil || len(got.Reports) != 1 {
			t.Fatalf("invalid report %q: %v", &out, err)
		}
		return got.Reports[0], err
	}
	r, err := check("--purpose", "output")
	if err != nil || r.Probe == nil || len(r.Probe.Storage) != 3 || r.Recommended != filepath.Join(base, "ok") {
		t.Fatalf("%+v %v", r, err)
	}
	s := r.Probe.Storage
	if s[0].Code != "budget_unavailable" || s[1].Code != "quota_exceeded" || s[2].Usable != 32<<20 || s[2].Budget.Committed != 1024 {
		t.Fatalf("%+v", s)
	}
	for _, name := range []string{"exhausted", "other"} {
		r, err := check("--purpose", "output", "--storage", filepath.Join(base, name))
		if err == nil || r.Recommended != "" || r.Result.Status != "fail" {
			t.Fatalf("unexpected fallback %+v", r)
		}
	}
	if items, err := os.ReadDir(base); err != nil || len(items) != 0 {
		t.Fatalf("leftovers: %v %v", items, err)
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
