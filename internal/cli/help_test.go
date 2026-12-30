package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"slices"
	"strings"
	"testing"

	"github.com/forlwow/labherd/internal/common/version"
)

func TestRun_HelpOffline(t *testing.T) {
	t.Setenv("LABHERD_CONFIG", "/private/missing-file")
	t.Setenv("LABHERD_CONTROLLER_URL", "http://private.invalid")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "help-agent"},
		{[]string{"-h"}, "help-agent"},
		{[]string{"--help"}, "help-agent"},
		{[]string{"help"}, "help-agent"},
		{[]string{"help"}, "run PROJECT --dry-run"},
		{[]string{"help", "init"}, "labherd init --controller URL"},
		{[]string{"init", "--help"}, "--write-test"},
		{[]string{"help-agent", "init", "--json"}, "synced"},
		{[]string{"help", "nodes"}, "--min-vram SIZE"},
		{[]string{"nodes", "-h"}, "--min-vram SIZE"},
		{[]string{"help", "doctor"}, "--storage PATH"},
		{[]string{"help", "run"}, "--confirm ID"},
		{[]string{"help", "run"}, "--json -- python train.py --lr"},
		{[]string{"help", "run"}, "LABHERD_OUTPUT"},
		{[]string{"help", "runner"}, "labherd runner --execute --source"},
		{[]string{"help", "status"}, "output_path"},
		{[]string{"help", "cancel"}, "labherd status ID"},
		{[]string{"runner", "--help"}, "--execute"},
		{[]string{"help", "logs"}, "--stderr"},
		{[]string{"tail", "--help"}, "-f"},
		{[]string{"pull", "--help"}, "--confirm TASK_ID"},
		{[]string{"clean", "--help"}, "保留日志"},
		{[]string{"help", "rerun"}, "NEW_ID"},
		{[]string{"help", "runs"}, "--history"},
		{[]string{"runner", "--help"}, "--job-timeout DURATION"},
		{[]string{"doctor", "--all", "--write-test", "--help"}, "--gpu-test IMAGE"},
		{[]string{"help-agent"}, "result.status"},
		{[]string{"help", "help-agent"}, "recommended_path"},
		{[]string{"help-agent", "--help"}, "load=free"},
		{[]string{"help-agent", "--json"}, "schema_version"},
	} {
		var out, stderr bytes.Buffer
		err := Run(t.Context(), tc.args, &out, &stderr)
		if err != nil || stderr.Len() != 0 || strings.Contains(out.String(), "private") ||
			!strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: %v stderr=%q stdout=%q", tc.args, err, &stderr, &out)
		}
	}
	for _, name := range []string{"nodes", "doctor", "runner", "run", "runs", "status", "cancel"} {
		a, _ := invoke(t, "help", name)
		b, _ := invoke(t, name, "--help")
		if a != b {
			t.Errorf("%s help differs", name)
		}
	}
}

func TestRun_AgentGuide(t *testing.T) {
	text, err := invoke(t, "help-agent", "--json")
	var g agentGuide
	if err != nil || json.Unmarshal([]byte(text), &g) != nil || g.Schema != 1 ||
		g.Version != version.Version || len(g.Commands) != 2+len(workspaceCommands) || len(g.Guidance) == 0 {
		t.Fatalf("invalid guide: %v %s", err, text)
	}
	for _, cmd := range workspaceCommands {
		topic, err := invoke(t, "help", cmd)
		d := g.Commands[cmd]
		if err != nil || !strings.Contains(topic, "labherd "+cmd) || d.Usage == "" || d.Output == "" || len(d.Example) < 2 {
			t.Errorf("invalid topic %s", cmd)
		}
		if cmd == "prepare" && !slices.ContainsFunc(d.Flags, func(f flagHelp) bool { return f.Name == "--sync" && f.Effect == "publish_snapshot" }) {
			t.Fatal("missing sync warning")
		}
	}
	for i := range 3 {
		if g.ExitCodes[i] == "" {
			t.Errorf("missing exit code %d", i)
		}
	}
	for _, want := range []string{"runner.execution", "state=ready", "run --confirm ID --json", "cancel_requested", "state=succeeded", "LABHERD_OUTPUT"} {
		if !strings.Contains(strings.Join(g.Guidance, "\n"), want) {
			t.Errorf("missing guidance for %s", want)
		}
	}
	for _, tc := range []struct{ cmd, name, effect string }{
		{"runner", "--execute", "authorize_execution"},
		{"run", "--confirm", "launch_experiment"},
		{"run", "--hold", "hold_gpu_memory"},
		{"pull", "--confirm", "retrieve_results"},
		{"clean", "--confirm", "clean_experiment"},
		{"pull", "--overwrite", "allow_replace_on_confirmation"},
	} {
		if !slices.ContainsFunc(g.Commands[tc.cmd].Flags, func(f flagHelp) bool {
			return f.Name == tc.name && f.Effect == tc.effect
		}) {
			t.Errorf("missing warning for %s %s", tc.cmd, tc.name)
		}
	}
	effects := map[string]string{"--write-test": "temporary_write", "--gpu-test": "run_container"}
	for cmd, result := range map[string]string{"nodes": "nodes[]", "doctor": "reports[]"} {
		c := g.Commands[cmd]
		if !strings.Contains(c.Output, result) || len(c.Example) < 3 || c.Example[0] != "labherd" || c.Example[1] != cmd {
			t.Fatalf("bad guide for %s: %+v", cmd, c)
		}
		var o options
		fs := commandFlags(cmd, &o)
		if err := fs.Parse(c.Example[2:]); err != nil || fs.NArg() != 0 || !o.json || o.write || o.image != "" {
			t.Fatalf("invalid or active example: %v", c.Example)
		}
		fs.VisitAll(func(f *flag.Flag) {
			if !slices.ContainsFunc(c.Flags, func(a flagHelp) bool {
				return a.Name == "--"+f.Name && a.Description != "" && a.Effect == effects[a.Name]
			}) {
				t.Errorf("missing %s --%s", cmd, f.Name)
			}
		})
	}
}

func TestRun_HelpErrors(t *testing.T) {
	t.Setenv("LABHERD_CONFIG", "/private/config")
	for _, args := range [][]string{
		{"help", "unrecognized"},
		{"help", "doctor", "--all"},
		{"help-agent", "--all"},
		{"help-agent", "--json", "--write-test"},
		{"nodes", "--bad-option"},
	} {
		var out, stderr bytes.Buffer
		err := Run(t.Context(), args, &out, &stderr)
		if err == nil || out.Len() != 0 || strings.Contains(stderr.String()+err.Error(), "private") {
			t.Errorf("%v: err=%v stderr=%q stdout=%q", args, err, &stderr, &out)
		}
	}
}

func TestRun_ExplicitFlagsOverrideEnvironment(t *testing.T) {
	url := serve(t, exampleNodes)
	path := writeConfig(t, "nodes: {worker: {id: work, local: true}}")
	t.Setenv("LABHERD_CONFIG", "/missing")
	t.Setenv("LABHERD_CONTROLLER_URL", "bad")
	out, err := invoke(t, "nodes", "--node", "worker", "--config", path, "--controller", url)
	if err != nil || !strings.Contains(out, "GPU") || !strings.Contains(out, "worker") {
		t.Fatalf("%v %s", err, out)
	}
}
