package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const exampleNodes = `{"nodes":[
  {"node_id":"work","alias":"untrusted","status":"online","sample_status":"fresh","processes_status":"fresh",
   "host":{"disks":[{"mount_point":"/a","available_bytes":4194304000},{"mount_point":"/b","available_bytes":2147483648}]},
   "gpus":[{"uuid":"GPU-123","index":0,"model":"NVIDIA GeForce RTX 4090","load":"free","load_duration_ms":3661000,
     "memory_total_bytes":25769803776,"memory_used_bytes":4294967296,"utilization_ratio":0.01},
     {"uuid":"GPU-456","index":1,"model":"RTX 3090","load":"low","memory_total_bytes":24,"memory_used_bytes":1,"utilization_ratio":0}]},
  {"node_id":"other","status":"offline","gpus":[]}
]}`

func serve(t *testing.T, reply string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes" || r.Method != "GET" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(s.Close)
	t.Setenv("LABHERD_CONTROLLER_URL", s.URL)
	t.Setenv("LABHERD_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return s.URL
}

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LABHERD_CONFIG", path)
	return path
}

func invoke(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), args, &out, io.Discard)
	return out.String(), err
}

func TestRun_Nodes(t *testing.T) {
	serve(t, exampleNodes)
	writeConfig(t, "nodes: {gpu: {id: work, ssh: gpu-alias}}")
	out, err := invoke(t, "nodes")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1h01m01s", "低负载", "/a ", "/b ", "offline", "无 GPU", "20.0 GiB", "gpu"} {
		if !strings.Contains(out, v) {
			t.Fatalf("missing %q in %s", v, out)
		}
	}
	if strings.Contains(out, "untrusted") {
		t.Fatal(out)
	}
	out, err = invoke(t, "nodes", "--free", "--node", "gpu", "--model", "rtx 40", "--min-vram", "20G", "--json")
	var got struct{ Nodes []node }
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got.Nodes) != 1 || len(got.Nodes[0].GPUs) != 1 || got.Nodes[0].GPUs[0].UUID != "GPU-123" || *got.Nodes[0].GPUs[0].Free != 20<<30 {
		t.Fatalf("%s %v", out, err)
	}
	for _, args := range [][]string{{"--min-vram", "21G"}, {"--free", "--model", "3090"}} {
		if v, err := invoke(t, append([]string{"nodes", "--json"}, args...)...); err != nil || strings.TrimSpace(v) != `{"nodes":[]}` {
			t.Fatalf("%s %v", v, err)
		}
	}
}

func TestFetchNodes_UntrustedOrStale(t *testing.T) {
	for from, to := range map[string]string{
		`"online"`: `"lost"`, `"sample_status":"fresh"`: `"sample_status":"stale"`,
		`"processes_status":"fresh"`: `"processes_status":"failed"`, `"GPU-123"`: `""`,
		`"utilization_ratio":0.01`: `"utilization_ratio":null`, `"memory_total_bytes":25769803776`: `"memory_total_bytes":1`,
	} {
		t.Run(from, func(t *testing.T) {
			serve(t, strings.Replace(exampleNodes, from, to, 1))
			out, err := invoke(t, "nodes", "--node", "work", "--free", "--json")
			if err != nil || strings.TrimSpace(out) != `{"nodes":[]}` {
				t.Fatalf("%s %v", out, err)
			}
		})
	}
	for _, body := range []string{"{}", "bad", `{"nodes":[{"node_id":"a"},{"node_id":"a"}]}`} {
		serve(t, body)
		if _, err := invoke(t, "nodes"); err == nil {
			t.Fatal(body)
		}
	}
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

func TestRun_RejectBadArgs(t *testing.T) {
	serve(t, exampleNodes)
	for _, args := range [][]string{
		{"nodes", "--min-vram", "-1"},
		{"nodes", "--min-vram", "17179869184G"},
		{"nodes", "--model", "GPU", "extra"},
		{"nodes", "--controller", "file:///tmp/none"},
		{"nodes", "--node", "not-found"},
		{"doctor"},
		{"doctor", "--all", "--node", "work"},
		{"doctor", "--all", "--storage", "/tmp"},
		{"doctor", "--node", "work"},
		{"doctor", "--all", "--gpu-test", "--privileged"},
		{"doctor", "--all", "--gpu", "1"},
		{"doctor", "--all", "--gpu-test", "local", "--gpu", "-1"},
		{"doctor", "--node", "gpu", "--write-test", "--storage", ""},
		{"doctor", "--all", "--need", "xx"},
		{"doctor", "--all", "--purpose", "admin"},
		{"doctor", "--node", "gpu", "--config", "missing.yaml"},
	} {
		if _, err := invoke(t, args...); err == nil {
			t.Error(args)
		}
	}
}

func TestReport_Recommendation(t *testing.T) {
	ok := check{Status: "pass"}
	a := report{Monitor: ok, SourceRsync: ok, Probe: &probeResult{
		GPU: ok, Docker: ok, Rsync: ok, Devices: []device{{Container: ok}},
		Storage: []storage{{Path: "/a", Usable: 100, check: check{Status: "fail"}}, {Path: "/b", Usable: 9, check: ok}, {Path: "/c", Usable: 5, check: ok}},
	}}
	if c := a.summarize(options{need: 8, write: true, gpu: -1}); c.Status != "pass" || a.Recommended != "/b" {
		t.Fatal(a, c)
	}
	if c := a.summarize(options{need: 10, gpu: -1}); c.Status != "fail" {
		t.Fatal(c)
	}
	if c := a.summarize(options{gpu: 42}); c.Status != "fail" {
		t.Fatal(c)
	}
	a.Probe.Devices[0].Container = check{Status: "unknown"}
	if c := a.summarize(options{gpu: -1}); c.Status != "unknown" {
		t.Fatal(c)
	}
}

func installTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nvidia-smi": "echo '0, GPU-123, 550, 8.9'; echo '1, GPU-456, 550, 8.6'",
		"docker":     `case " $* " in *" version "*) echo 25.0.1;; *" device=GPU-123 "*) echo GPU-123;; *) exit 2;; esac`,
		"rsync":      "exit 0",
	} {
		// #nosec G306 -- 仅限当前用户执行的临时测试程序。
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestRun_DoctorLocal(t *testing.T) {
	serve(t, exampleNodes)
	dir := installTools(t)
	path := filepath.Join(dir, "new folder", "cache")
	writeConfig(t, "nodes:\n  gpu:\n    id: work\n    local: true\n    storage:\n      - {mount: '"+testMount(t, dir)+"', path: '"+path+"'}\n")
	out, err := invoke(t, "doctor", "--node", "gpu")
	if !errors.Is(err, ErrUnverified) || !strings.Contains(out, "未实测") {
		t.Fatalf("%s %v", out, err)
	}
	if _, err = invoke(t, "doctor", "--node", "work", "--storage", dir, "--write-test"); err == nil {
		t.Fatal("accepted unconfigured path")
	}
	out, err = invoke(t, "doctor", "--node", "gpu", "--storage", path, "--write-test", "--gpu-test", "trusted", "--gpu", "0", "--json")
	var got struct{ Reports []report }
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got.Reports) != 1 || got.Reports[0].Result.Status != "pass" || got.Reports[0].Recommended != path {
		t.Fatalf("%s %v", out, err)
	}
	if _, err = os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected leftover: %v", err)
	}
}

func TestRun_DoctorAllUsesOnlyPersonalSSHTargets(t *testing.T) {
	serve(t, exampleNodes)
	dir := t.TempDir()
	t.Setenv("SSH_LOG", filepath.Join(dir, "targets"))
	// 以测试程序记录实际传给 SSH 的目标和固定远端命令。
	const fakeSSH = `#!/bin/sh
cat >/dev/null
printf '%s\n' "$*" >> "$SSH_LOG"
echo "connection failed" >&2
exit 255
`
	// #nosec G306 -- 仅限当前用户执行的临时测试程序。
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(fakeSSH), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	writeConfig(t, "nodes: {a: {id: work, ssh: first}, b: {id: missing, ssh: second}}")
	out, err := invoke(t, "doctor", "--all", "--json")
	var got struct{ Reports []report }
	if err == nil || json.Unmarshal([]byte(out), &got) != nil || len(got.Reports) != 2 {
		t.Fatalf("%s %v", out, err)
	}
	for _, r := range got.Reports {
		if r.Result.Status != "fail" || !strings.Contains(r.Connection.Message, "connection failed") {
			t.Fatal(r)
		}
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "targets")))
	if err != nil {
		t.Fatal(err)
	}
	records := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(records) != 2 || !strings.HasSuffix(records[0], "-- first python3 -I -B -") ||
		!strings.HasSuffix(records[1], "-- second python3 -I -B -") ||
		!strings.Contains(records[0], "-oStrictHostKeyChecking=yes") {
		t.Fatal(records)
	}
}
