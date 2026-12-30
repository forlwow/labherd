package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/forlwow/labherd/internal/common/onboarding"
)

func ask(input *bufio.Scanner, w io.Writer, question string) bool {
	if input == nil {
		return false
	}
	if _, err := fmt.Fprint(w, question, " [y/N] "); err != nil {
		return false
	}
	return input.Scan() && strings.EqualFold(strings.TrimSpace(input.Text()), "y")
}

type accountList struct {
	UserID   string               `json:"user_id"`
	Username string               `json:"username"`
	Accounts []onboarding.Account `json:"accounts"`
	Online   bool                 `json:"runner_online"`
}

func initLogin(ctx context.Context, addr, expected string, input *bufio.Scanner, w io.Writer) (*workspaceClient, []onboarding.Account, error) {
	var reply accountList
	c, err := newWorkspaceClient(addr, false)
	if err == nil {
		err = c.request(ctx, "GET", "accounts", nil, &reply)
		var api *responseError
		if err != nil && (!errors.As(err, &api) || api.Code != 401) {
			return nil, nil, err
		}
	}
	if err != nil {
		if input == nil {
			return nil, nil, err
		}
		c, err = newWorkspaceClient(addr, true)
		if err != nil {
			return nil, nil, err
		}
		_, _ = fmt.Fprintf(w, "登录 %s。仅输入 LabHerd 网页账号，内网 HTTP 未加密，请勿复用服务器密码。\n网页用户名 ", safe(c.Controller))
		if !input.Scan() {
			return nil, nil, errors.New("未登录")
		}
		if err = c.login(ctx, strings.TrimSpace(input.Text()), expected, w); err != nil {
			return nil, nil, err
		}
		if err = c.request(ctx, "GET", "accounts", nil, &reply); err != nil {
			return nil, nil, err
		}
	}
	if reply.UserID != c.User || expected != "" && c.User != expected {
		return nil, nil, errors.New("服务器登记或本机配置与当前登录不匹配，请核对工作区")
	}
	if input != nil {
		_, _ = fmt.Fprintf(w, "当前工作区 %s · %s\n", safe(reply.Username), safe(c.Controller))
	}
	return c, reply.Accounts, nil
}

func checkSummary(r report, local bool) onboarding.Check {
	s := onboarding.Check{Local: local, Connection: r.Connection.Status, GPU: "unknown", Docker: "unknown", Rsync: "unknown", Disks: []onboarding.Disk{}}
	if p := r.Probe; p != nil {
		s.GPU, s.Docker, s.Rsync = p.GPU.Status, p.Docker.Status, p.Rsync.Status
		if r.SourceRsync.Status == "fail" {
			s.Rsync = "fail"
		}
		for _, d := range p.Storage {
			status := d.Status
			if status == "unknown" && d.Usable > 0 {
				status = "access"
			}
			item := onboarding.Disk{Mount: d.Mount, Status: status}
			if d.Code != "" {
				item.Code = onboarding.DiskCode(d.Code)
			}
			s.Disks = append(s.Disks, item)
		}
	}
	return s
}

func (p *initPlan) finish(ctx context.Context, c *workspaceClient, cfg config, nodes []node, revisions map[string]string, input *bufio.Scanner, out, stderr io.Writer) error {
	blocked := map[string]error{}
	if input != nil {
		hasDisk := false
		for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
			t := cfg.Nodes[alias]
			if !t.Local && t.ManagedKey {
				_, _ = fmt.Fprintln(stderr, "核对 SSH 免密", t.SSH)
				if err := setupSSH(ctx, c.User, &t, input, stderr); err != nil {
					blocked[alias] = err
					_, _ = fmt.Fprintln(stderr, safe(err.Error()))
				}
				cfg.Nodes[alias] = t
			}
			hasDisk = hasDisk || (blocked[alias] == nil && len(t.Storage) > 0)
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if hasDisk && !p.WriteTest {
			p.WriteTest = ask(input, stderr, "是否在核实过的各目标目录临时写入 4 KiB，改名、读回并清理？回车只检查权限。")
		}
		// Password entry and host confirmation can take a long time.
		fresh, err := fetchNodes(ctx, cfg)
		if err != nil {
			return fmt.Errorf("配置已保留，无法刷新设备身份，请重新运行 init。%w", err)
		}
		nodes = fresh
	}
	p.Synced = make(map[string]bool)
	var syncErr, checkErr error
	for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
		if ctx.Err() != nil {
			break
		}
		t := cfg.Nodes[alias]
		var r report
		if failure := blocked[alias]; failure != nil {
			skipped := check{"unknown", "跳过检查"}
			r = report{
				Alias: alias, ID: t.ID, User: cfg.identity(), Monitor: skipped, SourceRsync: skipped,
				Connection: check{"fail", failure.Error()}, Result: check{"fail", "未核实 SSH 免密，跳过设备和磁盘检查"},
			}
		} else {
			r = diagnoseTarget(ctx, cfg, alias, options{gpu: -1, write: p.WriteTest}, nodes, nil, policies{authorizer: personalPolicy{}})
		}
		p.Reports = append(p.Reports, r)
		if r.Result.Status == "fail" {
			checkErr = errors.New("部分节点检查失败，详见报告")
		}
		if !p.JSON {
			if _, err := io.WriteString(out, r.text()); err != nil {
				return err
			}
		}
		v := onboarding.Update{NodeID: r.ID, Revision: revisions[r.ID], Check: checkSummary(r, t.Local)}
		err := c.request(ctx, "POST", "accounts/check", v, nil)
		p.Synced[r.ID] = err == nil
		if err != nil {
			syncErr = errors.Join(syncErr, fmt.Errorf("%s 的检查结果未同步，配置保留。%w", safe(r.ID), err))
		}
	}
	if p.JSON {
		if err := json.NewEncoder(out).Encode(p); err != nil {
			return err
		}
	} else if len(p.Reports) > 0 && syncErr == nil && ctx.Err() == nil {
		_, _ = fmt.Fprintln(out, "已同步到网页「账号设置 → 服务器账号」。")
	}
	if syncErr != nil || ctx.Err() != nil {
		return errors.Join(checkErr, syncErr, ctx.Err())
	}
	if input == nil {
		return checkErr
	}
	if checkErr != nil {
		_, _ = fmt.Fprintln(stderr, "有节点检查失败，请按报告修复。可重新运行 init，原配置保持不变。")
	}
	for _, r := range p.Reports {
		if r.Probe != nil && r.Probe.GPU.Status == "pass" {
			return offerRunner(ctx, c, cfg, input, stderr, checkErr)
		}
	}
	return errors.Join(checkErr, errors.New("没有核实设备身份的节点，跳过启动 Runner"))
}

func offerRunner(ctx context.Context, c *workspaceClient, cfg config, input *bufio.Scanner, w io.Writer, checkErr error) error {
	var current accountList
	if err := c.request(ctx, "GET", "accounts", nil, &current); err != nil {
		return err
	}
	if current.UserID != c.User {
		return errors.New("工作区已变化")
	}
	if current.Online {
		_, _ = fmt.Fprintln(w, "本人 Runner 已在线，保留原实例与授权。")
		return checkErr
	}
	review := initPlan{Nodes: map[string]initNode{}}
	if err := review.reuse(cfg, current.Accounts); err != nil {
		return err
	}
	for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
		for _, origin := range cfg.Nodes[alias].Origins {
			_, _ = fmt.Fprintf(w, "同时授权读取 %s 原件 %s\n", safe(alias), safe(origin.Path))
		}
	}
	if !ask(input, w, "现在启动个人前台 Runner？将使用本机配置的节点及目录，Ctrl+C 停止。") {
		return checkErr
	}
	var o privateOptions
	_ = privateFlags("runner", &o) // keep the same worker defaults as labherd runner
	for {
		_, _ = fmt.Fprint(w, "授权源码目录（每次一个绝对路径，回车结束，留空仅处理检查和存储） ")
		if !input.Scan() {
			return errors.New("已取消启动")
		}
		path := strings.TrimSpace(input.Text())
		if path == "" {
			break
		}
		o.sources = append(o.sources, path)
	}
	if len(o.sources) > 0 {
		o.execute = ask(input, w, "授权在这些源码目录执行本人确认的实验并访问结果？默认只准备代码和存储。")
	}
	return startRunner(ctx, c, cfg, o, w)
}
