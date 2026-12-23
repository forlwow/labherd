package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/forlwow/labherd/internal/runner"
)

func resolveNode(inv *runner.Registration, name string) (runner.Node, error) {
	if inv == nil {
		return runner.Node{}, errors.New("个人 Runner 离线，请先在开发机运行 labherd runner")
	}
	for _, n := range inv.Nodes {
		if n.ID == name || n.Alias == name {
			return n, nil
		}
	}
	return runner.Node{}, errors.New("请指定 Runner 已授权的节点 --node NAME")
}

func resolveDisk(n runner.Node, value, use string) (string, error) {
	if value == "auto" {
		return "", nil
	}
	var path string
	for _, d := range n.Storage {
		if len(d.Uses) > 0 && !slices.Contains(d.Uses, use) {
			continue
		}
		if d.Path == value {
			return d.Path, nil
		}
		if d.Mount == value {
			if path != "" {
				return "", errors.New("该盘有多个候选目录，请指定完整目录")
			}
			path = d.Path
		}
	}
	if path == "" {
		return "", errors.New("指定的磁盘或目录未获得该用途的授权")
	}
	return path, nil
}

func resolveGPU(ctx context.Context, cfg config, id, value string) (string, error) {
	if value == "auto" {
		return "", nil
	}
	nodes, err := fetchNodes(ctx, cfg)
	if err != nil {
		return "", err
	}
	for _, n := range nodes {
		if n.ID != id || n.Status != "online" {
			continue
		}
		for _, g := range n.GPUs {
			if g.UUID != "" && (strconv.Itoa(g.Index) == value || g.UUID == value) {
				return g.UUID, nil
			}
		}
	}
	return "", errors.New("未找到该节点上的 GPU 序号或 UUID")
}

func (c *workspaceClient) prepareProject(ctx context.Context, cfg config, cat catalog, cmd string, pos []string, o privateOptions) (any, error) {
	if len(pos) != 1 || o.check && o.sync != "" {
		return nil, fmt.Errorf("use %s PROJECT [options]", cmd)
	}
	item, err := lookup(cat["projects"], pos[0])
	if err != nil {
		return nil, err
	}
	var p struct {
		ID       string
		Target   runner.Target
		Revision int64
	}
	data, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	var view runner.Overview
	if err = c.request(ctx, "GET", "preparations", nil, &view); err != nil {
		return nil, err
	}
	if o.sync != "" {
		if o.node != "" || o.disk != "" || o.gpu != "" || len(o.paths) > 0 {
			return nil, errors.New("确认同步时沿用预览目标，请勿覆盖")
		}
		i := slices.IndexFunc(view.Jobs, func(j runner.Job) bool {
			return j.ID == o.sync && j.Request.ProjectID == p.ID && j.Request.Action == "preview" && j.State == "done" && j.Confirmable && j.Request.Revision == p.Revision
		})
		if i < 0 {
			return nil, errors.New("未找到可确认的预览，请为当前项目重新预览")
		}
		p.Target = view.Jobs[i].Request.Target
	}
	t, err := resolveTarget(ctx, cfg, view.Runner, p.Target, o)
	if err != nil {
		return nil, err
	}
	var reply record
	if cmd == "target" {
		err = c.request(ctx, "PUT", "targets/"+p.ID, record{"revision": p.Revision, "target": t}, &reply)
	} else {
		action := "preview"
		if o.check {
			action = "check"
		} else if o.sync != "" {
			action = "sync"
		}
		req := runner.Request{ProjectID: p.ID, Revision: p.Revision, Target: t, Action: action, Preview: o.sync}
		err = c.request(ctx, "POST", "preparations", req, &reply)
	}
	return reply, err
}

func resolveTarget(ctx context.Context, cfg config, inv *runner.Registration, original runner.Target, o privateOptions) (runner.Target, error) {
	t := original
	if o.node == "" {
		o.node = t.Node
	}
	n, err := resolveNode(inv, o.node)
	if err != nil {
		return runner.Target{}, err
	}
	if n.ID != t.Node {
		t = runner.Target{Node: n.ID}
	}
	if o.disk != "" {
		if t.Storage, err = resolveDisk(n, o.disk, "code"); err != nil {
			return runner.Target{}, err
		}
	}
	for use, v := range o.paths {
		path, err := resolveDisk(n, v, use)
		if err != nil {
			return runner.Target{}, err
		}
		if t.Paths == nil {
			t.Paths = map[string]string{}
		}
		if path == "" {
			delete(t.Paths, use)
		} else {
			t.Paths[use] = path
		}
	}
	if o.gpu != "" {
		if t.GPU, err = resolveGPU(ctx, cfg, n.ID, o.gpu); err != nil {
			return runner.Target{}, err
		}
	}
	return t, nil
}
