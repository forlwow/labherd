package collector

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

func TestParseProcesses_MultipleGPUs(t *testing.T) {
	t.Parallel()
	data := `<nvidia_smi_log>
	<gpu><uuid>b</uuid><processes><process_info><pid>13</pid><type>G</type><used_memory>N/A</used_memory></process_info></processes></gpu>
	<gpu><uuid>a</uuid><processes><process_info><pid>13</pid><type>C+G</type><used_memory>12 MiB</used_memory></process_info>
	<process_info><pid>17</pid><used_memory>0 MiB</used_memory></process_info></processes></gpu></nvidia_smi_log>`
	ps, err := parseProcesses([]byte(data), []*agentv1.GpuInfo{{Uuid: "a"}, {Uuid: "b"}})
	if err != nil || len(ps) != 3 {
		t.Fatalf("processes %v: %v", ps, err)
	}
	if !ps[0].GetGraphicsOnly() || ps[0].GpuMemoryUsedBytes != nil || ps[0].GetGpuUuid() != "b" ||
		ps[1].GetGraphicsOnly() || ps[1].GetGpuMemoryUsedBytes() != 12*mib || ps[1].GetGpuUuid() != "a" ||
		ps[2].GpuMemoryUsedBytes == nil || ps[2].GetGraphicsOnly() {
		t.Fatalf("unexpected processes: %v", ps)
	}
}

func TestGPU_Processes(t *testing.T) {
	t.Parallel()
	inv := []*agentv1.GpuInfo{{Uuid: "a"}}
	const report = `<nvidia_smi_log><gpu><uuid>a</uuid><processes>%s</processes></gpu></nvidia_smi_log>`
	g := NewGPU("nvidia-smi")
	g.run = fakeRun(fmt.Sprintf(report, ""), nil, nil)
	if ps, err := g.Processes(t.Context(), inv); err != nil || len(ps) != 0 {
		t.Fatalf("expected empty: %v %v", ps, err)
	}
	body := fmt.Sprintf("<process_info><pid>%d</pid><process_name>/hidden/path --secret</process_name></process_info>", os.Getpid())
	g.run = fakeRun(fmt.Sprintf(report, body), nil, nil)
	ps, err := g.Processes(t.Context(), inv)
	if err != nil || len(ps) != 1 || ps[0].GetCommand() == "" || strings.Contains(ps[0].GetCommand(), "secret") || ps[0].GetStartedAt() == nil {
		t.Fatalf("unexpected self: %v %v", ps, err)
	}
	for _, data := range []string{"bad xml", fmt.Sprintf(report, "N/A"), fmt.Sprintf(report, "<unsupported/>"), fmt.Sprintf(report, "<process_info/>"), "<nvidia_smi_log/>", strings.Replace(fmt.Sprintf(report, ""), "a</uuid>", "b</uuid>", 1)} {
		g.run = fakeRun(data, nil, nil)
		if _, err := g.Processes(t.Context(), inv); err == nil {
			t.Errorf("want error for %s", data)
		}
	}
	g.run = fakeRun("", errors.New("failed"), nil)
	if _, err := g.Processes(t.Context(), inv); err == nil {
		t.Fatal("want query error")
	}
}

func TestReadProcess_Identity(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 64)
	root := fstest.MapFS{
		"12/comm":     {Data: []byte("python\n")},
		"12/status":   {Data: []byte("Name: python\nUid:\t1000 0 0 0\n")},
		"12/loginuid": {Data: []byte("1000")},
		"12/cgroup":   {Data: []byte("0::/system.slice/docker-" + id + ".scope\n")},
		"12/stat":     {Data: []byte(fmt.Sprintf("12 (a ) b) S %s%d", strings.Repeat("0 ", 18), clockTicks()*65))},
		"13/loginuid": {Data: []byte("4294967295")},
	}
	lookup := func(uid uint32) string { return map[uint32]string{0: "root", 1000: "alice"}[uid] }
	boot := time.Unix(100, 0)
	p := &agentv1.GpuProcess{Pid: 12}
	readProcess(root, p, boot, lookup)
	if p.GetCommand() != "python" || p.GetUser() != "root" || p.GetLoginUser() != "alice" || p.GetContainer().GetId() != id || p.GetStartedAt().AsTime().Unix() != 165 {
		t.Fatalf("unexpected: %v", p)
	}
	p = &agentv1.GpuProcess{Pid: 13}
	readProcess(root, p, boot, lookup)
	if p.GetUser() != "" || p.LoginUid != nil || p.StartedAt != nil || p.GetPid() != 13 {
		t.Fatalf("missing proc data: %v", p)
	}
}

func TestFillProcessUtilization_ByDeviceAndPID(t *testing.T) {
	t.Parallel()
	gpus := []*agentv1.GpuInfo{{Index: 1, Uuid: "b"}, {Index: 0, Uuid: "a"}}
	ps := []*agentv1.GpuProcess{
		{GpuUuid: "a", Pid: 17},
		{GpuUuid: "b", Pid: 17},
		{GpuUuid: "a", Pid: 20},
		{GpuUuid: "a", Pid: 21},
		{GpuUuid: "a", Pid: 22},
	}
	fillProcessUtilization([]byte(`#Time gpu pid type sm mem enc dec command
#HH:MM:SS Idx # C/G % % % % name
23:59:59 0 17 C 95 1 0 0 python
23:59:59 0 22 C 1 0 0 0 stopped
23:59:59 1 - - - - - - -
00:00:00 1 17 C 85 1 0 0 python
00:00:00 0 17 C 0 0 0 0 python
00:00:00 0 20 G - - - - Xorg
00:00:00 0 21 C 101 0 0 0 invalid
00:00:00 2 20 C 4 1 0 0 other
`), gpus, ps)
	if ps[0].SmUtilizationRatio == nil || ps[0].GetSmUtilizationRatio() != 0 || ps[1].GetSmUtilizationRatio() != 0.85 {
		t.Fatalf("unexpected utilization: %v", ps)
	}
	for _, p := range ps[2:] {
		if p.SmUtilizationRatio != nil {
			t.Fatalf("unsupported value should be missing: %v", p)
		}
	}
}
