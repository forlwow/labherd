package collector

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// Processes 查询计算和图形进程。只读取驱动给出的 PID，不扫描整台机器的进程。
func (g *GPU) Processes(ctx context.Context, inventory []*agentv1.GpuInfo) ([]*agentv1.GpuProcess, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	data, err := g.run(ctx, g.path, "-q", "-x")
	if err != nil {
		// 命令的标准输出可能带有完整路径，不将其写入日志。
		return nil, errors.New("nvidia-smi process query failed")
	}
	procs, err := parseProcesses(data, inventory)
	if err != nil || len(procs) == 0 {
		return nil, err
	}

	root := os.DirFS("/proc")
	boot := bootTime(root)
	names := make(map[uint32]string)
	lookup := func(uid uint32) string {
		if name, ok := names[uid]; ok {
			return name
		}
		name := ""
		if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil {
			name = strings.ToValidUTF8(u.Username, "�")
		}
		names[uid] = name
		return name
	}
	for _, p := range procs {
		readProcess(root, p, boot, lookup)
	}
	// 只在有进程时追加一次有界查询。驱动不支持 pmon 时仍返回完整进程列表。
	if out, err := g.run(ctx, g.path, "pmon", "-s", "u", "-c", "2", "-o", "T"); err == nil {
		fillProcessUtilization(out, inventory, procs)
	}
	return procs, nil
}

// fillProcessUtilization 取 pmon 第二轮的 SM 百分比。第一轮没有完整采样窗口。
// 按 GPU 序号和 PID 联合匹配，同一进程使用多张卡时每张卡的利用率不同。
func fillProcessUtilization(data []byte, inventory []*agentv1.GpuInfo, procs []*agentv1.GpuProcess) {
	indices := make(map[string]uint32, len(inventory))
	for _, g := range inventory {
		indices[g.GetUuid()] = g.GetIndex()
	}
	type key struct{ index, pid uint32 }
	byKey := make(map[key]*agentv1.GpuProcess, len(procs))
	for _, p := range procs {
		if index, ok := indices[p.GetGpuUuid()]; ok {
			byKey[key{index, p.GetPid()}] = p
		}
	}
	var first string
	for line := range strings.SplitSeq(string(data), "\n") {
		// -o T 的列依次为时间、GPU 序号、PID、类型、SM 百分比等。
		fields := strings.Fields(line)
		if len(fields) < 5 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if _, err := time.Parse("15:04:05", fields[0]); err != nil {
			continue
		}
		if first == "" {
			first = fields[0]
		}
		if fields[0] == first {
			continue
		}
		index, indexErr := strconv.ParseUint(fields[1], 10, 32)
		pid, pidErr := strconv.ParseUint(fields[2], 10, 32)
		sm, smErr := strconv.ParseUint(fields[4], 10, 8)
		if indexErr != nil || pidErr != nil || smErr != nil || sm > 100 {
			continue
		}
		if p := byKey[key{uint32(index), uint32(pid)}]; p != nil {
			ratio := float64(sm) / 100
			p.SmUtilizationRatio = &ratio
		}
	}
}

// 只解析需要的字段，尤其不读取可能含有路径的 process_name。
type processList struct {
	Text    string     `xml:",chardata"`
	Unknown []struct{} `xml:",any"`
	Entries []struct {
		PID    uint32 `xml:"pid"`
		Type   string `xml:"type"`
		Memory string `xml:"used_memory"`
	} `xml:"process_info"`
}

func parseProcesses(data []byte, inventory []*agentv1.GpuInfo) ([]*agentv1.GpuProcess, error) {
	var report struct {
		XMLName xml.Name `xml:"nvidia_smi_log"`
		GPUs    []struct {
			UUID string       `xml:"uuid"`
			List *processList `xml:"processes"`
		} `xml:"gpu"`
	}
	if err := xml.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("decode gpu process list: %w", err)
	}
	expected := make(map[string]bool, len(inventory))
	for _, gpu := range inventory {
		expected[gpu.GetUuid()] = true
	}
	var procs []*agentv1.GpuProcess
	for _, gpu := range report.GPUs {
		if !expected[gpu.UUID] || gpu.List == nil || len(gpu.List.Unknown) > 0 || strings.TrimSpace(gpu.List.Text) != "" {
			return nil, errors.New("incomplete gpu process list")
		}
		delete(expected, gpu.UUID)
		for _, entry := range gpu.List.Entries {
			if entry.PID == 0 {
				return nil, errors.New("invalid gpu process pid")
			}
			p := &agentv1.GpuProcess{GpuUuid: gpu.UUID, Pid: entry.PID, GraphicsOnly: strings.TrimSpace(entry.Type) == "G"}
			fields := strings.Fields(entry.Memory)
			if len(fields) == 2 && fields[1] == "MiB" {
				if size, err := strconv.ParseUint(fields[0], 10, 44); err == nil {
					b := size * mib
					p.GpuMemoryUsedBytes = &b
				}
			}
			procs = append(procs, p)
		}
	}
	if len(expected) > 0 {
		return nil, errors.New("missing gpu in process report")
	}
	return procs, nil
}

var dockerGroup = regexp.MustCompile(`/docker[-/]([a-f0-9]{64})(?:\.scope)?(?:/|\n|$)`)

func procText(root fs.FS, path string) string {
	data, _ := fs.ReadFile(root, path)
	return strings.TrimSpace(strings.ToValidUTF8(string(data), "�"))
}

// 单个进程可能已退出或不可读，保留驱动提供的 PID 和显存。
func readProcess(root fs.FS, p *agentv1.GpuProcess, boot time.Time, lookup func(uint32) string) {
	dir := strconv.FormatUint(uint64(p.GetPid()), 10) + "/"
	p.Command = procText(root, dir+"comm")
	for line := range strings.SplitSeq(procText(root, dir+"status"), "\n") {
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			if id, err := strconv.ParseUint(fields[2], 10, 32); err == nil {
				p.Uid = uint32(id)
				p.User = lookup(p.GetUid())
			}
		}
		break
	}
	if id, err := strconv.ParseUint(procText(root, dir+"loginuid"), 10, 32); err == nil && id != 4294967295 {
		uid := uint32(id)
		p.LoginUid = &uid
		p.LoginUser = lookup(uid)
	}
	if m := dockerGroup.FindStringSubmatch(procText(root, dir+"cgroup")); m != nil {
		p.Container = &agentv1.Container{Runtime: "docker", Id: m[1]}
	}
	p.StartedAt = processStart(procText(root, dir+"stat"), boot)
}

func bootTime(root fs.FS) time.Time {
	for line := range strings.SplitSeq(procText(root, "stat"), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if sec, err := strconv.ParseInt(v, 10, 64); err == nil {
				return time.Unix(sec, 0)
			}
		}
	}
	return time.Time{}
}

// Linux ELF 辅助向量中的 AT_CLKTCK 表示每秒时钟节拍数。
var clockTicks = sync.OnceValue(func() int64 {
	aux, _ := unix.Auxv()
	for _, pair := range aux {
		if pair[0] == 17 {
			if pair[1] >= 1_000_000 {
				return 0
			}
			return int64(pair[1])
		}
	}
	return 0
})

func processStart(stat string, boot time.Time) *timestamppb.Timestamp {
	// 第二列 comm 可能含空格和右括号。跳过它后，第 22 列 starttime 的下标为 19。
	end := strings.LastIndexByte(stat, ')')
	fields := strings.Fields(stat[end+1:])
	if end < 0 || len(fields) < 20 || boot.IsZero() {
		return nil
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	hz := clockTicks()
	if err != nil || ticks < 0 || hz <= 0 {
		return nil
	}
	return timestamppb.New(time.Unix(boot.Unix()+ticks/hz, ticks%hz*1e9/hz))
}
