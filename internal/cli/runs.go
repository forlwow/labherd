package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/forlwow/labherd/internal/runner"
)

var runID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func (c *workspaceClient) queryRuns(ctx context.Context, cmd string, pos []string) (any, error) {
	if cmd == "runs" {
		var list runner.Runs
		err := c.request(ctx, "GET", "runs", nil, &list)
		return list, err
	}
	if len(pos) != 1 || !runID.MatchString(pos[0]) {
		return nil, fmt.Errorf("use labherd %s ID", cmd)
	}
	return c.runAction(ctx, pos[0], cmd)
}

func (c *workspaceClient) runAction(ctx context.Context, id, action string) (runner.Run, error) {
	var r runner.Run
	if !runID.MatchString(id) {
		return r, errors.New("请指定完整的实验编号")
	}
	path := "runs/" + id
	if action == "status" {
		err := c.request(ctx, "GET", path, nil, &r)
		return r, err
	}
	err := c.request(ctx, "POST", path+"/"+action, struct{}{}, &r)
	return r, err
}

func (c *workspaceClient) submitRun(ctx context.Context, cfg config, pos []string, o privateOptions, stderr io.Writer) (runner.Run, error) {
	var r runner.Run
	if o.confirm != "" {
		if len(pos) > 0 || o.node+o.disk+o.gpu+o.name+o.cache != "" || len(o.paths)+len(o.argv) > 0 || o.hold || o.dryRun {
			return r, errors.New("确认时沿用预览，单独使用 labherd run --confirm ID")
		}
		return c.runAction(ctx, o.confirm, "confirm")
	}
	if len(pos) != 1 {
		return r, errors.New("use labherd run PROJECT [options] [-- PROGRAM ARG...]")
	}
	var cat catalog
	if err := c.request(ctx, "GET", "projects", nil, &cat); err != nil {
		return r, err
	}
	item, err := lookup(cat["projects"], pos[0])
	if err != nil {
		return r, err
	}
	var project struct {
		ID       string
		Target   runner.Target
		Revision int64
	}
	data, err := json.Marshal(item)
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(data, &project); err != nil {
		return r, err
	}
	var view runner.Overview
	if err = c.request(ctx, "GET", "preparations?latest=1", nil, &view); err != nil {
		return r, err
	}
	if view.Runner == nil || !view.Runner.Execution {
		return r, errors.New("请在开发机用 labherd runner --execute --source 项目绝对路径 授权实验执行")
	}
	if o.original != nil {
		project.Target = o.original.Work.Target
	}
	target, err := resolveTarget(ctx, cfg, view.Runner, project.Target, o)
	if err != nil {
		return r, err
	}
	if o.cache == "disk" {
		target.Cache = ""
	} else if o.cache != "" {
		target.Cache = o.cache
	}
	if target.Cache != "" && !view.Runner.Transfers {
		return r, errors.New("当前 Runner 不支持内存暂存，请先升级 Controller 和个人 Runner")
	}
	if target.GPU == "" || target.Storage == "" {
		return r, errors.New("运行实验需明确指定 --gpu 和 --disk 或保存对应的默认目标")
	}
	req := runner.RunRequest{Name: o.name, ProjectID: project.ID, Revision: project.Revision, Target: target, Argv: o.argv, Hold: o.hold}
	if err = c.request(ctx, "POST", "runs/preview", req, &r); err != nil {
		return r, err
	}
	if !runID.MatchString(r.ID) {
		return r, errors.New("未收到有效实验编号，请用 labherd runs 核对")
	}
	_, _ = fmt.Fprintf(stderr, "正在预览 %s，可用 labherd status %s 查询\n", r.ID, r.ID)
	for r.State == "inspecting" {
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case <-time.After(time.Second):
		}
		if r, err = c.runAction(ctx, r.ID, "status"); err != nil {
			return r, err
		}
	}
	if o.original != nil && r.Plan != nil && r.Plan.Digest != o.original.Plan.Digest {
		_, _ = fmt.Fprintf(stderr, "源码版本已改变，原摘要 %.12s，本次 %.12s，请核对新预览。\n", safe(o.original.Plan.Digest), safe(r.Plan.Digest))
	}
	if r.State != "ready" || r.Plan == nil || o.dryRun || o.json || !term.IsTerminal(0) || !term.IsTerminal(2) {
		return r, nil
	}
	if err = displayRun(stderr, r); err != nil {
		return r, err
	}
	_, _ = fmt.Fprint(stderr, "确认按这份预览准备文件并启动训练？[y/N] ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || !strings.EqualFold(strings.TrimSpace(line), "y") {
		return r, nil
	}
	return c.runAction(ctx, r.ID, "confirm")
}

func displayRun(w io.Writer, r runner.Run) error {
	t := r.Work.Target
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s\n节点 %s  GPU %s  工作目录 %s\n", safe(r.ID), safe(runTitle(r)), safe(r.State), safe(t.Node), safe(t.GPU), safe(t.Storage))
	if t.Cache != "" {
		fmt.Fprintf(&b, "输入缓存 %s，空间不足时使用指定磁盘，输出始终写盘\n", safe(t.Cache))
	}
	if r.Note != "" {
		fmt.Fprintf(&b, "备注 %s\n", safe(r.Note))
	}
	if r.Diagnosis != nil {
		fmt.Fprintf(&b, "异常提示 %s · %s\n", safe(r.Diagnosis.Summary), safe(r.Diagnosis.Evidence))
	}
	if r.LastOutput != nil {
		fmt.Fprintf(&b, "最近输出 %s\n", r.LastOutput.Local().Format(time.DateTime))
	}
	if p := r.Plan; p != nil {
		fmt.Fprintf(&b, "参数 %q\n镜像 %s  临时占位 %t\n代码 %s  增量 %d 字节  总传输 %d 字节\n", p.Argv, safe(p.Image), r.Hold, safe(p.Digest), p.CodeBytes, p.Transfer)
		fmt.Fprintf(&b, "快照 %s\n", safe(p.SnapshotID))
		if p.Shortfall > 0 {
			fmt.Fprintf(&b, "磁盘空间或写入预算至少还缺 %d 字节\n", p.Shortfall)
		}
		for _, i := range p.Inputs {
			op := "复用"
			if i.Copy {
				op = "复制"
			}
			fmt.Fprintf(&b, "%s %s  %s %s → %s %s  只读挂载 %s  %d 字节  版本 %.12s\n", op, safe(i.From.Name), safe(i.From.Node), safe(i.From.Path), safe(t.Node), safe(i.Root), safe(i.Dest), i.From.Bytes, safe(i.Content))
		}
		fmt.Fprintf(&b, "独立输出 %s\n", safe(p.OutputPath))
	}
	if r.Operator != "" {
		fmt.Fprintf(&b, "算子 %s\n", safe(r.Operator))
	}
	if r.Container != "" {
		fmt.Fprintf(&b, "容器 %s\n", safe(r.Container))
	}
	if p := r.Progress; p != nil {
		writeTransferProgress(&b, p)
		b.WriteByte('\n')
	}
	if !r.Updated.IsZero() {
		fmt.Fprintf(&b, "最后更新 %s\n", r.Updated.Local().Format(time.DateTime))
	}
	if r.Started != nil {
		end := time.Now()
		if r.Finished != nil {
			end = *r.Finished
		} else if r.State == "unknown" {
			end = r.Updated
		}
		fmt.Fprintf(&b, "已运行 %s\n", max(0, end.Sub(*r.Started)).Round(time.Second))
	}
	if r.CancelRequested {
		b.WriteString("已请求取消，等待核实\n")
	}
	if r.ExitCode != nil {
		fmt.Fprintf(&b, "退出码 %d\n", *r.ExitCode)
	}
	if r.Message != "" {
		fmt.Fprintln(&b, safe(r.Message))
	}
	if r.State == "ready" {
		fmt.Fprintf(&b, "确认运行请使用 labherd run --confirm %s\n", safe(r.ID))
	}
	_, err := io.WriteString(w, b.String())
	return err
}
