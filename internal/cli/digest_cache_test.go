package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/runner"
)

func TestDigestCache_BoundedAndIsolated(t *testing.T) {
	c := &digestCache{}
	for i := range 520 {
		c.remember(map[string]assetDigest{fmt.Sprintf("%064d", i): {Version: strings.Repeat("a", 64), Content: strings.Repeat("b", 64)}})
	}
	snapshot := c.snapshot()
	if len(snapshot) != 512 {
		t.Fatal(len(snapshot))
	}
	clear(snapshot)
	if len(c.snapshot()) != 512 {
		t.Fatal("shared map escaped")
	}
}

func TestDigestCache_PreviewDrift(t *testing.T) {
	cfg, allowed, r, _ := exampleRun(t)
	cfg.transfers, cfg.digests = true, &digestCache{}
	preview := func(hit bool) runner.RunInput {
		t.Helper()
		reused := false
		u := executeRun(t.Context(), cfg, allowed, r, func(update runner.RunUpdate) {
			if update.Progress != nil && update.Progress.Stage == "reuse" {
				reused = true
			}
		})
		if u.State != "ready" || u.Plan == nil || len(u.Plan.Inputs) != 1 || reused != hit {
			t.Fatalf("reuse=%v want %v, state %s message %s", reused, hit, u.State, u.Message)
		}
		return u.Plan.Inputs[0]
	}
	first := preview(false)
	r.ID = exampleRunID
	second := preview(true)
	if first.CopyID != second.CopyID || first.Content != second.Content {
		t.Fatal("identical previews did not share a destination")
	}
	path := r.Work.Dataset
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	changed := preview(false)
	if changed.CopyID == first.CopyID || changed.Content == first.Content || changed.From.Version == first.From.Version {
		t.Fatal("same-size edit with restored mtime incorrectly reused an old digest")
	}
	cfg.digests = &digestCache{}
	if cold := preview(false); cold.CopyID != changed.CopyID {
		t.Fatal("restart lost deterministic transfer identity")
	}
	r.Owner = "1f17aed2-21aa-4884-b6a2-5944f6ddc412"
	if other := preview(false); other.CopyID == changed.CopyID {
		t.Fatal("cross-owner cache hit")
	}
	if _, err := os.Stat(r.Work.Target.Storage); !os.IsNotExist(err) {
		t.Fatalf("preview wrote to disk %v", err)
	}
}
