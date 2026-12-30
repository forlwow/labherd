package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/term"

	"github.com/forlwow/labherd/internal/common/onboarding"
)

type initNode struct {
	ManagedKey bool            `json:"labherd_key,omitempty" yaml:"labherd_key,omitempty"`
	ID         string          `json:"node_id" yaml:"id"`
	Account    string          `json:"account" yaml:"account"`
	SSH        string          `json:"ssh,omitempty" yaml:"ssh,omitempty"`
	Local      bool            `json:"local,omitempty" yaml:"local,omitempty"`
	Storage    []initDirectory `json:"storage" yaml:"storage"`
}
type initDirectory struct {
	Mount string `json:"mount" yaml:"mount"`
	Path  string `json:"path" yaml:"path"`
}
type initPlan struct {
	JSON       bool                `json:"-" yaml:"-"`
	WriteTest  bool                `json:"write_test" yaml:"-"`
	Synced     map[string]bool     `json:"synced,omitempty" yaml:"-"`
	Path       string              `json:"path" yaml:"-"`
	Controller string              `json:"controller" yaml:"controller"`
	ID         string              `json:"user_id" yaml:"workspace_id"`
	Nodes      map[string]initNode `json:"nodes" yaml:"nodes"`
	Confirm    string              `json:"confirm,omitempty" yaml:"-"`
	Written    bool                `json:"written" yaml:"-"`
	Reports    []report            `json:"reports,omitempty" yaml:"-"`
}

func newConfigFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".labherd-init-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// A concurrent init (or an existing symlink) must never be replaced.
	return os.Link(f.Name(), path)
}

func initialize(ctx context.Context, o privateOptions, out, stderr io.Writer) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	if o.config == "" {
		o.config = filepath.Join(dir, "labherd", "config.yaml")
	}
	path, err := filepath.Abs(o.config)
	if err != nil {
		return err
	}
	var input *bufio.Scanner
	if term.IsTerminal(0) && !o.json && !o.dryRun && o.confirm == "" {
		input = bufio.NewScanner(os.Stdin)
	}
	var cfg config
	info, err := os.Lstat(path)
	existing := err == nil
	if existing {
		if input == nil || !info.Mode().IsRegular() || len(o.inputs) > 0 || len(o.sources) > 0 || o.node != "" {
			return errors.New("配置已存在，已保留原文件。请用 --config 指定新路径，核对后手动合并")
		}
		cfg, err = readConfig(path)
		if err != nil {
			return err
		}
		if cfg.WorkspaceID == "" || cfg.identity().Role != roleUser || len(cfg.Nodes) == 0 {
			return errors.New("原配置未绑定个人工作区或不适合向导，已保留。请用 --config 指定新文件后手动合并")
		}
		if o.controller == "" {
			o.controller = cfg.Controller
		}
		old, e := newWorkspaceClient(cfg.Controller, true)
		requested, err := newWorkspaceClient(o.controller, true)
		if e != nil || err != nil || old.Controller != requested.Controller {
			return errors.New("已绑定的 Controller 与本次登录地址不一致")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if o.controller == "" {
		if saved, e := readCredential(filepath.Join(dir, "labherd", "session.json")); e == nil {
			o.controller = saved.Controller
		} else if input != nil {
			o.controller = "http://127.0.0.1:8080"
		} else {
			return e
		}
	}
	c, accounts, err := initLogin(ctx, o.controller, cfg.WorkspaceID, input, stderr)
	if err != nil {
		return err
	}
	nodes, err := fetchNodes(ctx, config{Controller: c.Controller})
	if err != nil {
		return err
	}
	p := initPlan{JSON: o.json, Path: path, ID: c.User, Controller: c.Controller, Nodes: map[string]initNode{}, WriteTest: o.writeTest}
	if existing {
		if err = p.reuse(cfg, accounts); err != nil {
			return err
		}
	} else if err = p.selectNodes(accounts, nodes, o, input, stderr); err != nil {
		return err
	}
	revisions := map[string]string{}
	for _, a := range accounts {
		if _, ok := p.Nodes[a.NodeID]; ok {
			revisions[a.NodeID] = a.Revision
		}
	}
	data, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	if !existing {
		if err = yaml.Unmarshal(data, &cfg); err != nil {
			return err
		}
		if err = cfg.validate(); err != nil {
			return err
		}
	}
	// Include the account revisions and write scope in a non-interactive approval.
	approval, err := json.Marshal([]any{p, revisions})
	if err != nil {
		return err
	}
	p.Confirm = fmt.Sprintf("%x", sha256.Sum256(approval))
	if !o.json {
		title := "新建配置"
		if existing {
			title = "复查原配置（文件保持不变）"
		}
		if _, err = fmt.Fprintf(out, "%s %s\n%s", title, safe(path), data); err != nil {
			return err
		}
		if p.WriteTest {
			_, _ = fmt.Fprintln(out, "包含临时试写、读回及清理。")
		}
	}
	if input != nil {
		action := "新建以上配置"
		if existing {
			action = "使用已有配置"
		}
		if !ask(input, stderr, "确认"+action+"并检查所列节点？将同步检查状态与挂载点到本人网页。") {
			return errors.New("已取消，未修改配置")
		}
	} else if o.confirm == "" {
		if o.json {
			return json.NewEncoder(out).Encode(p)
		}
		_, err = fmt.Fprintf(out, "只预览。核对后保留相同参数，将 --dry-run 换成 --confirm %s\n", p.Confirm)
		return err
	} else if p.Confirm != o.confirm {
		return errors.New("预览已变化，请重新核对账号、SSH 目标和目录")
	}
	if !existing {
		if err = newConfigFile(path, data); err != nil {
			return err
		}
		p.Written = true
		if !o.json {
			_, _ = fmt.Fprintln(out, "已保存个人配置。")
		}
	}
	p.Confirm = ""
	return p.finish(ctx, c, cfg, nodes, revisions, input, out, stderr)
}

func (p *initPlan) reuse(cfg config, accounts []onboarding.Account) error {
	byID := map[string]onboarding.Account{}
	for _, a := range accounts {
		byID[a.NodeID] = a
	}
	for _, t := range cfg.Nodes {
		a := byID[t.ID]
		if !a.Valid() || t.Account != a.Login || !t.Local && t.SSH != a.Login+"@"+a.Host {
			return errors.New("已有配置与网页登记不一致。用 --config 指定新文件核对，原配置不会被覆盖")
		}
		n := initNode{ID: t.ID, Local: t.Local, SSH: t.SSH, Account: t.Account, ManagedKey: t.ManagedKey}
		for _, r := range t.Storage {
			n.Storage = append(n.Storage, initDirectory{Mount: r.Mount, Path: r.Path})
		}
		p.Nodes[t.ID] = n
	}
	return nil
}

func (p *initPlan) selectNodes(accounts []onboarding.Account, nodes []node, o privateOptions, input *bufio.Scanner, prompt io.Writer) error {
	mounts := map[string][]string{}
	for _, n := range nodes {
		mounts[n.ID] = nil
		for _, d := range n.Host.Disks {
			if filepath.IsAbs(d.Mount) && filepath.Clean(d.Mount) == d.Mount && safe(d.Mount) == d.Mount {
				mounts[n.ID] = append(mounts[n.ID], d.Mount)
			}
		}
	}
	for _, a := range accounts {
		if !a.Valid() {
			return errors.New("网页登记的账号或 SSH 别名无效")
		}
		if len(o.sources) > 0 && !slices.Contains(o.sources, a.NodeID) {
			continue
		}
		if _, ok := p.Nodes[a.NodeID]; ok {
			return errors.New("节点登记重复")
		}
		t := initNode{ManagedKey: a.NodeID != o.node, ID: a.NodeID, Account: a.Login, SSH: a.Login + "@" + a.Host, Storage: []initDirectory{}}
		if t.ID == o.node {
			t.Local = true
			t.SSH = ""
		}
		if input != nil {
			dest := t.SSH
			if t.Local {
				dest = "本机 " + t.Account
			}
			_, _ = fmt.Fprintf(prompt, "%s → %s，导入此节点？[y/N] ", t.ID, dest)
			if !input.Scan() {
				return errors.New("输入已结束，未保存")
			}
			if !strings.EqualFold(strings.TrimSpace(input.Text()), "y") {
				continue
			}
			if len(o.inputs) == 0 {
				for _, m := range mounts[t.ID] {
					_, _ = fmt.Fprintf(prompt, "挂载点 %s 的个人目录（绝对路径，回车跳过） ", m)
					if !input.Scan() {
						return errors.New("输入已结束，未保存")
					}
					if path := strings.TrimSpace(input.Text()); path != "" {
						t.Storage = append(t.Storage, initDirectory{Mount: m, Path: path})
					}
				}
			}
		}
		p.Nodes[t.ID] = t
	}
	if len(p.Nodes) == 0 {
		return errors.New("没有选中服务器，请先在网页的账号设置中登记服务器账号")
	}
	for _, id := range o.sources {
		if _, ok := p.Nodes[id]; !ok {
			return errors.New("所选节点没有登记或未确认")
		}
	}
	if o.node != "" && !p.Nodes[o.node].Local {
		return errors.New("本机节点未选中")
	}
	for _, s := range o.inputs {
		id, dir, _ := strings.Cut(s, "=")
		m, path, ok := strings.Cut(dir, ":")
		t, found := p.Nodes[id]
		if !ok || !found || !slices.Contains(mounts[id], m) {
			return errors.New("请按 NODE=MOUNT:PATH 指定已选节点上有新鲜采样的挂载点")
		}
		t.Storage = append(t.Storage, initDirectory{Mount: m, Path: path})
		p.Nodes[id] = t
	}
	for id, t := range p.Nodes {
		for _, d := range t.Storage {
			if strings.Contains(d.Path+"/", "/.labherd/") || safe(d.Path) != d.Path {
				return errors.New("请指定个人工作目录，不能使用内部 .labherd 路径")
			}
			for _, other := range mounts[id] {
				if len(other) > len(d.Mount) && (d.Path == other || strings.HasPrefix(d.Path, other+"/")) {
					return errors.New("个人目录所在挂载点与选择不符")
				}
			}
		}
	}
	return nil
}
