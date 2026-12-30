package cli

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

//go:embed probe.py
var probeSource string

type check struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type device struct {
	Index     int    `json:"index"`
	UUID      string `json:"uuid"`
	Driver    string `json:"driver"`
	Compute   string `json:"compute_cap"`
	Container check  `json:"container"`
}

type storage struct {
	check
	Code      string   `json:"code,omitempty"`
	OwnerID   string   `json:"owner_id"`
	Uses      []string `json:"uses,omitempty"`
	MaxWrite  *uint64  `json:"max_write_bytes,omitempty"`
	Budget    budget   `json:"budget"`
	Inodes    *uint64  `json:"available_inodes,omitempty"`
	Path      string   `json:"path"`
	Mount     string   `json:"mount"`
	Device    *uint64  `json:"device,omitempty"`
	MountID   string   `json:"mount_id,omitempty"`
	Available *uint64  `json:"available_bytes,omitempty"`
	Reserve   uint64   `json:"reserve_bytes"`
	Usable    uint64   `json:"usable_bytes"`
	Shortfall uint64   `json:"shortfall_bytes,omitempty"`
}

type probeResult struct {
	Account string    `json:"account"`
	UID     int       `json:"uid"`
	GID     int       `json:"gid"`
	Rsync   check     `json:"rsync"`
	GPU     check     `json:"gpu"`
	Devices []device  `json:"devices"`
	Docker  check     `json:"docker"`
	Toolkit check     `json:"toolkit"`
	Storage []storage `json:"storage"`
}

type report struct {
	User        principal    `json:"user"`
	Purpose     string       `json:"purpose,omitempty"`
	Alias       string       `json:"alias"`
	ID          string       `json:"node_id"`
	Monitor     check        `json:"monitor"`
	SourceRsync check        `json:"source_rsync"`
	Free        []int        `json:"free_gpus"`
	Connection  check        `json:"connection"`
	Probe       *probeResult `json:"probe,omitempty"`
	Recommended string       `json:"recommended_path,omitempty"`
	Result      check        `json:"result"`
}

// ErrUnverified 表示没有明确失败，但存在尚未验证的必要条件。
var ErrUnverified = errors.New("部分条件未验证，详见报告")

func doctor(ctx context.Context, w io.Writer, cfg config, o options, nodes []node, fetchErr error, policy policies) error {
	reports, err := diagnoseAll(ctx, cfg, o, nodes, fetchErr, policy)
	if reports == nil {
		return err
	}
	if o.json {
		if err := json.NewEncoder(w).Encode(map[string][]report{"reports": reports}); err != nil {
			return err
		}
	} else {
		for _, r := range reports {
			if _, err := io.WriteString(w, r.text()); err != nil {
				return err
			}
		}
	}
	return err
}

func diagnoseAll(ctx context.Context, cfg config, o options, nodes []node, fetchErr error, policy policies) ([]report, error) {
	var reports []report
	failed, incomplete := false, false
	for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
		t := cfg.Nodes[alias]
		if !o.all && alias != o.node && t.ID != o.node {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r := diagnoseTarget(ctx, cfg, alias, o, nodes, fetchErr, policy)
		reports = append(reports, r)
		failed = failed || r.Result.Status == "fail"
		incomplete = incomplete || r.Result.Status == "unknown"
	}
	if len(reports) == 0 {
		return nil, errors.New("no matching personal target, check --config and --node (no automatic SSH from API addresses)")
	}
	if failed {
		return reports, errors.New("部分节点检查失败，详见报告")
	}
	if incomplete {
		return reports, ErrUnverified
	}
	return reports, nil
}

func diagnoseTarget(ctx context.Context, cfg config, alias string, o options, nodes []node, fetchErr error, policy policies) report {
	t := cfg.Nodes[alias]
	r := report{Alias: alias, ID: t.ID, User: cfg.identity(), Free: []int{}, Purpose: o.purpose}
	if selected, err := policy.prepare(ctx, r.User, t, o); err != nil {
		r.Monitor = check{"unknown", "跳过检查"}
		r.SourceRsync = r.Monitor
		r.Connection = check{"fail", "个人策略拒绝检查，未连接目标"}
		r.Result = check{"fail", err.Error()}
	} else {
		r.diagnose(ctx, selected, o, nodes, fetchErr)
	}
	return r
}

func (r *report) diagnose(ctx context.Context, t target, o options, nodes []node, fetchErr error) {
	r.Monitor = check{"fail", "Controller 中没有该节点"}
	if path, err := exec.LookPath("rsync"); err == nil {
		r.SourceRsync = check{"pass", path}
	} else {
		r.SourceRsync = check{"fail", "开发机未找到 rsync"}
	}
	expected := map[int]string{}
	if fetchErr != nil {
		r.Monitor.Message = fetchErr.Error()
	}
	for _, n := range nodes {
		if n.ID != t.ID {
			continue
		}
		r.Monitor = check{"fail", fmt.Sprintf("%s，指标 %s，进程 %s", n.Status, n.Sample, n.Processes)}
		if n.Status == "online" && n.Sample == "fresh" && n.Processes == "fresh" {
			r.Monitor.Status = "pass"
		}
		for _, g := range n.GPUs {
			if g.Load == "free" {
				r.Free = append(r.Free, g.Index)
			}
			if g.Load == "unknown" && r.Monitor.Status == "pass" {
				r.Monitor.Status = "unknown"
			}
			expected[g.Index] = g.UUID
		}
		if len(expected) != len(n.GPUs) || n.Status != "online" || n.Sample != "fresh" {
			expected = nil
			r.Monitor.Status = "fail"
		}
	}
	p, err := runProbe(ctx, t, o, expected)
	if err != nil {
		r.Connection = check{"fail", err.Error()}
		r.Result = check{"fail", "请检查目标、SSH 主机密钥、个人账号及 Python 3"}
		return
	}
	r.Probe = p
	mode := "SSH"
	if t.Local {
		mode = "本机"
	}
	r.Connection = check{"pass", fmt.Sprintf("%s %s UID:GID %d:%d", mode, p.Account, p.UID, p.GID)}
	r.Result = r.summarize(o)
}

// 任一候选盘可独立满足需求即可，不合计多个目录，也不让旁路磁盘的故障阻塞可用盘。
func (r *report) summarize(o options) check {
	p := r.Probe
	r.Recommended = ""
	var best *storage
	for i := range p.Storage {
		s := &p.Storage[i]
		if (s.Status != "pass" && s.Status != "unknown") || s.Usable == 0 || s.Usable < o.need {
			continue
		}
		if o.write && s.Status != "pass" {
			continue
		}
		if best == nil || s.Usable > best.Usable {
			best = s
		}
	}
	if best != nil && p.GPU.Status == "pass" {
		r.Recommended = best.Path
	}
	for _, c := range []check{r.Monitor, r.SourceRsync, p.Rsync, p.GPU, p.Docker} {
		if c.Status == "fail" {
			return check{"fail", c.Message}
		}
	}
	if len(p.Storage) > 0 && best == nil && p.GPU.Status == "pass" {
		return check{"fail", "没有符合空间和写入条件的目录"}
	}
	count := 0
	verified := true
	for _, d := range p.Devices {
		if o.gpu >= 0 && d.Index != o.gpu {
			continue
		}
		count++
		if d.Container.Status == "fail" {
			return check{"fail", "容器 GPU 测试失败"}
		}
		verified = verified && d.Container.Status == "pass"
	}
	if count == 0 {
		return check{"fail", "未找到指定设备"}
	}
	if !verified || best == nil || best.Status != "pass" || r.Monitor.Status != "pass" || p.GPU.Status != "pass" ||
		p.Rsync.Status != "pass" || p.Docker.Status != "pass" {
		return check{"unknown", "部分条件未验证，请核对监控、存储和容器测试"}
	}
	return check{"pass", "执行环境检查通过，提交时仍需复查 GPU 和空间"}
}

func runProbe(ctx context.Context, t target, o options, expected map[int]string) (*probeResult, error) {
	request, err := json.Marshal(map[string]any{"account": t.Account, "storage": t.Storage, "expected": expected, "write": o.write, "need": o.need, "gpu": o.gpu, "image": o.image})
	if err != nil {
		return nil, err
	}
	// stdin 传送固定程序和独立编码的数据，远端 shell 不解析路径、设备标识或镜像名。
	input := probeSource + "\nimport base64\nprint(json.dumps(probe(json.loads(base64.b64decode('" + base64.StdEncoding.EncodeToString(request) + "')))))\n"
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second+time.Duration(min(len(expected), 8))*18*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if t.Local {
		cmd = exec.CommandContext(ctx, "python3", "-I", "-B", "-")
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	} else {
		// #nosec G204 -- 个人配置已限制目标字符并拒绝前导短横线，目标放在 -- 后，远端命令固定。
		cmd = exec.CommandContext(ctx, "ssh", sshArgs(t, "python3 -I -B -")...)
	}
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("probe: %w: %.500s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("probe: %w", err)
	}
	var p probeResult
	if json.Unmarshal(data, &p) != nil || p.Account == "" {
		return nil, errors.New("invalid account response, check target login and Python")
	}
	if t.Account != "" && p.Account != t.Account {
		return nil, fmt.Errorf("目标账号为 %q，与配置的 %q 不符，已跳过设备和目录检查", p.Account, t.Account)
	}
	if p.Rsync.Status == "" || p.GPU.Status == "" || p.Docker.Status == "" || len(t.Storage) != len(p.Storage) {
		return nil, errors.New("invalid probe response, check remote login output")
	}
	for i, dir := range t.Storage {
		s := &p.Storage[i]
		if s.Path != dir.Path || s.Mount != dir.Mount {
			return nil, errors.New("unexpected probe storage path or mount")
		}
		s.OwnerID, s.Uses = dir.OwnerID, dir.Uses
	}
	return &p, nil
}

func (r report) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s  %s  用户 %s (%s)\n", r.Alias, safe(r.ID), safe(r.User.ID), r.User.Role)
	line := func(name string, c check) {
		mark := map[string]string{"pass": "✓", "fail": "✗", "unknown": "?"}[c.Status]
		fmt.Fprintf(&b, "  %s %s   %s\n", mark, safe(name), safe(c.Message))
	}
	line("监控", r.Monitor)
	fmt.Fprintf(&b, "    监控快照中的空闲 GPU %v\n", r.Free)
	line("开发机 rsync", r.SourceRsync)
	line("连接", r.Connection)
	if p := r.Probe; p != nil {
		line("目标机 rsync", p.Rsync)
		line("GPU", p.GPU)
		line("Docker", p.Docker)
		line("Toolkit CLI", p.Toolkit)
		for _, d := range p.Devices {
			fmt.Fprintf(&b, "    #%d  %s  驱动 %s  算力 %s\n", d.Index, safe(d.UUID), safe(d.Driver), safe(d.Compute))
			line(fmt.Sprintf("容器 #%d", d.Index), d.Container)
		}
		if len(p.Storage) == 0 {
			line("存储", check{"unknown", "没有配置允许使用的目录"})
		}
		for _, s := range p.Storage {
			if s.Code != "" {
				s.Message = "[" + s.Code + "] " + s.Message
			}
			line(s.Path, s.check)
			if len(s.Uses) > 0 {
				fmt.Fprintf(&b, "    用途 %s\n", strings.Join(s.Uses, ", "))
			}
			if s.MaxWrite != nil {
				fmt.Fprintf(&b, "    单次上限 %s\n", capacity(*s.MaxWrite))
			}
			if s.Available != nil {
				fmt.Fprintf(&b, "    %s  剩余 %s  预留 %s  预算内可用 %s\n", safe(s.Mount), capacity(*s.Available), capacity(s.Reserve), capacity(s.Usable))
				if s.Shortfall > 0 {
					fmt.Fprintf(&b, "    距需求还差 %s\n", capacity(s.Shortfall))
				}
			}
		}
		if r.Recommended != "" {
			fmt.Fprintf(&b, "    建议目录  %s\n", safe(r.Recommended))
		}
	}
	line("结论", r.Result)
	return b.String()
}
