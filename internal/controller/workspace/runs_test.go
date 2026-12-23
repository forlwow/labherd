package workspace

import (
	"strings"
	"testing"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func TestRunPlan_BindsArgumentsAndDisks(t *testing.T) {
	t.Parallel()
	const id = "410166b8-4928-4623-9df8-9dd2e46c713b"
	asset := runner.Asset{Kind: "input", ID: "pretrained", Source: "/model"}
	r := runner.Run{ID: id, Argv: []string{"python", "train.py", "two words", ""}, Assets: []runner.Asset{asset}}
	r.Work.Target = runner.Target{Node: "gpu", Storage: "/work", Paths: map[string]string{"dataset": "/datasets", "output": "/results"}}
	input := runner.RunInput{From: runner.Location{Asset: asset}, Dest: "/model", Root: "/datasets", Copy: true, CopyID: id, Content: "hash"}
	for _, tc := range []struct {
		name string
		edit func(*runner.RunPlan)
	}{
		{"arguments", func(p *runner.RunPlan) { p.Argv = r.Argv[:3] }},
		{"empty executable", func(p *runner.RunPlan) { p.Argv = []string{" "} }},
		{"snapshot", func(p *runner.RunPlan) { p.SnapshotID = "../" }},
		{"source", func(p *runner.RunPlan) { p.Inputs[0].From.Source = "/other" }},
		{"version", func(p *runner.RunPlan) { p.SyncDigest = "" }},
		{"unverified", func(p *runner.RunPlan) { p.Inputs[0].From.Unverified = true }},
		{"wrong disk", func(p *runner.RunPlan) { p.Inputs[0].Root = "/work" }},
		{"mutable original", func(p *runner.RunPlan) { p.Inputs[0].Copy = false }},
		{"output", func(p *runner.RunPlan) { p.OutputPath = "/results" }},
		{"capacity", func(p *runner.RunPlan) { p.Shortfall = 1 }},
	} {
		p := runner.RunPlan{
			Argv: r.Argv, SnapshotID: id, Inputs: []runner.RunInput{input}, ImageID: "image",
			Digest: "source", SyncDigest: "base", Binding: "plan", OutputPath: "/results/.labherd/runs/" + id + "/output",
		}
		if !validRunPlan(r, &p) {
			t.Fatal("valid plan rejected")
		}
		tc.edit(&p)
		if validRunPlan(r, &p) {
			t.Errorf("accepted changed %s", tc.name)
		}
	}
	if !runner.ValidArgv([]string{strings.Repeat("a", 8191)}) || runner.ValidArgv([]string{strings.Repeat("a", 8192)}) ||
		runner.ValidArgv([]string{"python", "line\nbreak"}) || runner.ValidArgv([]string{""}) {
		t.Error("incorrect argument limits")
	}
}

func TestRunUpdate_RecoveryCannotLaunchAgain(t *testing.T) {
	t.Parallel()
	now := time.Now()
	zero, failed := 0, 1
	v := storedRun{Run: runner.Run{State: "unknown", Container: "one", Plan: &runner.RunPlan{}}, confirmed: &now}
	for _, u := range []runner.RunUpdate{
		{State: "preparing"},
		{State: "starting"},
		{State: "waiting"},
		{State: "building"},
		{State: "running", Container: "two"},
		{State: "running", ExitCode: &zero},
		{State: "succeeded"},
		{State: "succeeded", ExitCode: &failed},
		{State: "canceled"},
		{State: "failed", OutputPath: "/other"},
	} {
		if validRunUpdate(v, u) {
			t.Errorf("accepted invalid recovery %+v", u)
		}
	}
	v.CancelRequested = true
	for _, u := range []runner.RunUpdate{
		{State: "running", Container: "one"},
		{State: "unknown"},
		{State: "succeeded", ExitCode: &zero},
		{State: "failed", ExitCode: &failed},
		{State: "canceled"},
	} {
		if !validRunUpdate(v, u) {
			t.Errorf("rejected recovery %+v", u)
		}
	}
}

func TestRunUsesCopy_PinsBothEnds(t *testing.T) {
	t.Parallel()
	from := runner.Location{Node: "a", Root: "/src", Copy: "source"}
	to := runner.Location{Node: "b", Root: "/dst", Copy: "dest"}
	r := runner.Run{Plan: &runner.RunPlan{Inputs: []runner.RunInput{{From: from, Root: to.Root, CopyID: to.Copy}}}}
	r.Work.Target.Node = to.Node
	if !runUsesCopy(r, from) || !runUsesCopy(r, to) {
		t.Fatal("unprotected input copy")
	}
	to.Node = "c"
	from.Root = "/unrelated"
	if runUsesCopy(r, from) || runUsesCopy(r, to) || runUsesCopy(r, runner.Location{}) {
		t.Fatal("blocked unrelated copy")
	}
}
