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
	ID      string          `json:"node_id" yaml:"id"`
	Account string          `json:"account" yaml:"account"`
	SSH     string          `json:"ssh,omitempty" yaml:"ssh,omitempty"`
	Local   bool            `json:"local,omitempty" yaml:"local,omitempty"`
	Storage []initDirectory `json:"storage" yaml:"storage"`
}
type initDirectory struct {
	Mount string `json:"mount" yaml:"mount"`
	Path  string `json:"path" yaml:"path"`
}
type initPlan struct {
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
	if _, err = os.Lstat(path); err == nil {
		return errors.New("配置已存在，已保留原文件。请用 --config 指定新路径，核对后手动合并")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if o.controller == "" {
		saved, readErr := readCredential(filepath.Join(dir, "labherd", "session.json"))
		if readErr != nil {
			return readErr
		}
		o.controller = saved.Controller
	}
	c, err := newWorkspaceClient(o.controller, false)
	if err != nil {
		return err
	}
	var reply struct {
		UserID   string               `json:"user_id"`
		Accounts []onboarding.Account `json:"accounts"`
	}
	if err = c.request(ctx, "GET", "accounts", nil, &reply); err != nil {
		return err
	}
	if reply.UserID != c.User {
		return errors.New("服务器账号清单与当前登录不匹配")
	}
	nodes, err := fetchNodes(ctx, config{Controller: c.Controller})
	if err != nil {
		return err
	}
	p := initPlan{Path: path, ID: c.User, Controller: c.Controller, Nodes: map[string]initNode{}}
	interactive := term.IsTerminal(0) && !o.json && !o.dryRun && o.confirm == ""
	var input *bufio.Scanner
	if interactive {
		input = bufio.NewScanner(os.Stdin)
	}
	if err = p.selectNodes(reply.Accounts, nodes, o, input, stderr); err != nil {
		return err
	}
	data, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	var cfg config
	if err = yaml.Unmarshal(data, &cfg); err != nil {
		return err
	}
	if err = cfg.validate(); err != nil {
		return err
	}
	p.Confirm = fmt.Sprintf("%x", sha256.Sum256(append([]byte(path+"\x00"), data...)))
	if !o.json {
		if _, err = fmt.Fprintf(out, "新配置 %s\n%s", safe(path), data); err != nil {
			return err
		}
	}
	if interactive {
		if _, err = fmt.Fprint(stderr, "确认新建以上配置并只读检查 SSH、GPU 和目录？[y/N] "); err != nil {
			return err
		}
		if !input.Scan() || !strings.EqualFold(strings.TrimSpace(input.Text()), "y") {
			return errors.New("已取消，未创建配置")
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
	if err = newConfigFile(path, data); err != nil {
		return err
	}
	p.Confirm, p.Written = "", true
	if !o.json {
		_, _ = fmt.Fprintln(out, "配置已保存。以下为只读检查，未试写或启动容器。")
	}
	reports, err := diagnoseAll(ctx, cfg, options{all: true, gpu: -1}, nodes, nil, policies{authorizer: personalPolicy{}})
	p.Reports = reports
	if o.json {
		if encErr := json.NewEncoder(out).Encode(p); encErr != nil {
			return encErr
		}
	} else {
		for _, r := range reports {
			if _, writeErr := io.WriteString(out, r.text()); writeErr != nil {
				return writeErr
			}
		}
	}
	if errors.Is(err, ErrUnverified) {
		return nil
	}
	return err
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
		t := initNode{ID: a.NodeID, Account: a.Login, SSH: a.Login + "@" + a.Host, Storage: []initDirectory{}}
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
