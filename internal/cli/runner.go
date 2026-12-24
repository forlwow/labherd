package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func inventory(cfg config, name string) (runner.Registration, error) {
	v := runner.Registration{Name: name, StorageOps: true}
	if cfg.identity().Role != roleUser || len(cfg.Nodes) == 0 {
		return v, errors.New("个人 Runner 需要个人用户和已授权的节点配置")
	}
	for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
		t := cfg.Nodes[alias]
		n := runner.Node{ID: t.ID, Alias: alias, Storage: []runner.Directory{}}
		for _, d := range t.Storage {
			if d.OwnerID == cfg.identity().ID {
				n.Storage = append(n.Storage, runner.Directory{Path: d.Path, Mount: d.Mount, Uses: d.Uses})
			}
		}
		v.Nodes = append(v.Nodes, n)
	}
	return v, nil
}

func startRunner(ctx context.Context, c *workspaceClient, cfg config, o privateOptions, stderr io.Writer) error {
	cfg.pullRate = o.pullRate
	inv, err := inventory(cfg, o.name)
	if err != nil {
		return err
	}
	allowed := map[string]os.FileInfo{}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, path := range o.sources {
		actual, err := filepath.EvalSymlinks(path)
		if err != nil || !filepath.IsAbs(path) || path == "/" || path == home || actual != path || strings.Contains(path+"/", "/.labherd/") {
			return errors.New("--source 须为已存在、不经过符号链接的项目绝对路径，不能授权根目录或整个家目录")
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return errors.New("授权源码目录不可用")
		}
		allowed[path] = info
	}
	if o.execute && len(allowed) == 0 {
		return errors.New("--execute 需要至少一个明确授权的 --source")
	}
	inv.Execution = o.execute
	var key [32]byte
	rand.Read(key[:])
	c.secret = base64.RawURLEncoding.EncodeToString(key[:])
	var capabilities struct{ Progress, Execution, Results, Transfers bool }
	if err = c.request(ctx, "POST", "runner/register", inv, &capabilities); err != nil {
		return err
	}
	cfg.transfers = capabilities.Transfers
	if cfg.transfers {
		cfg.digests = &digestCache{}
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.request(stop, "POST", "runner/poll", runner.Poll{Stop: true}, nil)
	}()
	_, _ = fmt.Fprintf(stderr, "Runner 已上线，%d 个目标，%d 个授权源码目录。正在等待任务，可在网页或另一终端用 labherd jobs 查看进度。\n", len(inv.Nodes), len(allowed))
	poll := func(ctx context.Context, p runner.Poll) (*runner.Job, error) {
		// Earlier Controllers reject unknown request fields.
		if !capabilities.Progress {
			p.Progress = nil
		}
		return c.exchange(ctx, p)
	}
	execute := func(ctx context.Context, j runner.Job) (runner.Result, error) {
		if o.jobTimeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, o.jobTimeout)
			defer cancel()
		}
		if j.Request.StorageWork != nil && j.Request.StorageWork.Owner != c.User {
			return runner.Result{}, errors.New("存储任务不属于当前工作区")
		}
		result, err := executeJob(ctx, cfg, allowed, j)
		result.SourceDigest, result.SnapshotID = "", "" // Local fields, unknown to older Controllers.
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result, fmt.Errorf("准备任务超过 --job-timeout %s，请检查目标后重试。%w", o.jobTimeout, err)
		}
		return result, err
	}
	if !o.execute {
		return runner.Serve(ctx, poll, execute)
	}
	if !capabilities.Execution {
		return errors.New("当前 Controller 不支持实验执行，请升级后重试")
	}
	_, _ = fmt.Fprintln(stderr, "已授权执行本人确认的单卡实验，可用 labherd runs 查看。")
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 3)
	loops := 2
	if capabilities.Results {
		loops++
		_, _ = fmt.Fprintf(stderr, "已启用实验文件访问，最多并发 %d 个读取、%d 个取回或清理。\n", o.readSlots, o.writeSlots)
		go func() { done <- serveResults(work, c, cfg, allowed, o) }()
	}
	go func() { done <- runner.Serve(work, poll, execute) }()
	go func() { done <- serveRuns(work, c, cfg, allowed, capabilities.Results) }()
	err = <-done
	cancel()
	for i := 1; i < loops; i++ {
		<-done
	}
	return err
}

func (c *workspaceClient) exchange(ctx context.Context, p runner.Poll) (*runner.Job, error) {
	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	for {
		var reply struct{ Job *runner.Job }
		err := c.request(ctx, "POST", "runner/poll", p, &reply)
		if err == nil {
			return reply.Job, nil
		}
		var status *responseError
		if errors.As(err, &status) && status.Code < 500 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

func executeJob(ctx context.Context, cfg config, allowed map[string]os.FileInfo, j runner.Job) (runner.Result, error) {
	w := j.Request
	var res runner.Result
	if w.StorageWork != nil {
		return runStorage(ctx, cfg, allowed, j)
	}
	if w.Action != "check" && w.Action != "sync" && w.Action != "preview" {
		return res, errors.New("未知操作")
	}
	if w.Action != "check" {
		info, ok := allowed[w.Source]
		if !ok {
			return res, errors.New("未授权此源码目录，请在开发机用 labherd runner --source 项目绝对路径 启动")
		}
		current, err := os.Lstat(w.Source)
		// A project may have unlinked an in-tree dataset since the last sync.
		// Local original grants remain exclusions even after catalog deletion.
		for _, node := range cfg.Nodes {
			if node.Local {
				for _, o := range node.Origins {
					if strings.HasPrefix(w.Source+"/", o.Path+"/") {
						return res, errors.New("授权原件不能包含源码目录")
					}
					if strings.HasPrefix(o.Path, w.Source+"/") {
						j.Request.Inputs = append(j.Request.Inputs, o.Path)
					}
				}
			}
		}
		if err != nil || !os.SameFile(current, info) {
			return res, errors.New("授权目录已变化，请在开发机重新确认")
		}
	}
	for alias, t := range cfg.Nodes {
		if t.ID != w.Target.Node {
			continue
		}
		return prepareNode(ctx, cfg, alias, t, j, allowed[w.Source])
	}
	return res, errors.New("节点未在本机授权")
}

func prepareNode(ctx context.Context, cfg config, alias string, t target, j runner.Job, identity os.FileInfo) (runner.Result, error) {
	w := j.Request
	var res runner.Result
	opt := options{gpu: -1, purpose: "code", storage: w.Target.Storage}
	if w.Action == "sync" {
		if w.Selected == "" || w.Digest == "" || (opt.storage != "" && opt.storage != w.Selected) {
			return res, errors.New("缺少有效的预览确认")
		}
		opt.storage = w.Selected
	}
	policy := policies{authorizer: personalPolicy{}}
	for use, path := range w.Target.Paths {
		if !validPurpose(use) || use == "code" || path == "" {
			return res, errors.New("未知存储用途")
		}
		if _, err := policy.prepare(ctx, cfg.identity(), t, options{gpu: -1, purpose: use, storage: path}); err != nil {
			return res, err
		}
	}
	selected, err := policy.prepare(ctx, cfg.identity(), t, opt)
	if err != nil {
		return res, err
	}
	nodes, err := fetchNodes(ctx, cfg)
	if err != nil {
		return res, errors.New("无法核对 Controller 设备清单")
	}
	r := report{ID: t.ID, Alias: alias, User: cfg.identity()}
	r.diagnose(ctx, selected, opt, nodes, nil)
	reportText := []rune(r.text())
	res.Report = string(reportText[:min(len(reportText), 4000)])
	res.Status = r.Result.Status
	res.Message = r.Result.Message
	if r.Probe == nil || r.Connection.Status != "pass" {
		return res, errors.New("无法验证目标机和个人账号")
	}
	p := r.Probe
	online := false
	for _, n := range nodes {
		if n.ID != t.ID || n.Status != "online" || n.Sample != "fresh" {
			continue
		}
		online = true
		if len(n.GPUs) > 0 && p.GPU.Status != "pass" {
			return res, errors.New("无法核对目标机 GPU 身份，请检查节点映射")
		}
		for _, g := range n.GPUs {
			if (w.Target.GPU == "" && res.GPU == "" && g.Load == "free") || (w.Target.GPU != "" && g.UUID == w.Target.GPU) {
				res.GPU, res.Free = g.UUID, g.Load == "free"
			}
		}
	}
	if w.Target.GPU != "" && (res.GPU == "" || p.GPU.Status != "pass") {
		return res, errors.New("所选 GPU 与目标机、监控清单不符或采样已过期")
	}
	var chosen *storage
	for i, s := range p.Storage {
		if s.Status == "fail" || s.Usable == 0 {
			continue
		}
		if chosen == nil || s.Usable > chosen.Usable {
			chosen = &p.Storage[i]
		}
	}
	if chosen == nil {
		return res, errors.New("指定磁盘或候选目录不可用，请检查挂载、权限和剩余空间")
	}
	res.Storage, res.Usable = chosen.Path, chosen.Usable
	if w.Action == "check" {
		return res, nil
	}
	if !online || p.GPU.Status != "pass" || p.Rsync.Status != "pass" || r.SourceRsync.Status != "pass" {
		return res, errors.New("无法核实目标机设备清单、监控或 rsync，请先检查环境")
	}
	for _, d := range selected.Storage {
		if d.Path != chosen.Path {
			continue
		}
		if t.Local && (strings.HasPrefix(d.Path+"/", w.Source+"/") || strings.HasPrefix(w.Source+"/", d.Path+"/")) {
			return res, errors.New("本地目标目录和源码目录不能相互包含")
		}
		if w.Action == "sync" {
			if err := policy.authorize(cfg.identity(), syncCode, d.resource(t.ID)); err != nil {
				return res, err
			}
		}
		if chosen.Device == nil || chosen.MountID == "" {
			return res, errors.New("未获得磁盘设备标识")
		}
		return transfer(ctx, t, d, j, res, identity, chosen, p.Account)
	}
	return res, errors.New("目标目录已变化")
}
