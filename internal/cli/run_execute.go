package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

func executeRun(ctx context.Context, cfg config, allowed map[string]os.FileInfo, r runner.Run, send func(runner.RunUpdate)) runner.RunUpdate {
	s := runSession{cfg: cfg, allowed: allowed, run: r, send: send}
	recovery := r.CancelRequested || r.State != "preparing" && r.State != "inspecting"
	u, err := s.process(ctx, recovery)
	if err != nil {
		u.State = "failed"
		if recovery || ctx.Err() != nil {
			u.State = "unknown"
		}
		u.Message = err.Error()
	}
	if u.State == "missing" || u.State == "canceled" && !r.CancelRequested || u.State == "" {
		u = runner.RunUpdate{State: "unknown", Message: "未核实实验容器，不会自动重跑，请核实或取消实验"}
	}
	if err != nil && u.State == "failed" && r.State == "preparing" && s.memoryRequested {
		// No launch was attempted. Release any earlier verified inputs if a
		// later input or pre-launch check failed. Unknown launches retain pins.
		if _, releaseErr := s.host(ctx, "unpin", nil); releaseErr != nil {
			u.Message += "。内存副本引用未能核实，请检查目标机"
		}
	}
	if u.Inventory == nil {
		u.Inventory = s.inventory
	} else if s.inventory != nil {
		// A small input can finish publishing between preparation and launch.
		// Prefer the latest observation if both phases saw the same copy.
		for _, loc := range s.inventory.Locations {
			if !slices.ContainsFunc(u.Inventory.Locations, func(other runner.Location) bool {
				return loc.Node == other.Node && loc.Path == other.Path && loc.ID == other.ID && loc.Kind == other.Kind
			}) {
				u.Inventory.Locations = append(u.Inventory.Locations, loc)
			}
		}
	}
	u.Message = strings.ReplaceAll(u.Message, "\x00", "�")
	if u.Finished != nil && (u.Started == nil || u.Finished.Before(*u.Started)) {
		u.Started, u.Finished = nil, nil
	}
	return u
}

func (s *runSession) process(ctx context.Context, recovery bool) (runner.RunUpdate, error) {
	var u runner.RunUpdate
	if err := s.authorize(ctx, recovery); err != nil {
		return u, err
	}
	if recovery {
		op := "status"
		if s.run.CancelRequested {
			op = "cancel"
		}
		reply, err := s.host(ctx, op, nil)
		return reply.RunUpdate, err
	}
	if err := s.probe(ctx); err != nil {
		return u, err
	}
	if s.run.State == "inspecting" {
		return s.preview(ctx)
	}
	plan := s.run.Plan
	if plan == nil || plan.Binding == "" || plan.Binding != s.binding(*plan) {
		return u, errors.New("磁盘、设备、执行配置或预览已变化，请重新预览")
	}
	if short := s.capacity(plan); short > 0 {
		return u, fmt.Errorf("磁盘空间或写入预算至少还缺 %d 字节", short)
	}
	s.progress(runner.Progress{Stage: "freeze"})
	code, err := s.code(ctx)
	if err != nil {
		return u, err
	}
	if code.SourceDigest != plan.Digest || code.SnapshotID != plan.SnapshotID || code.Inventory == nil {
		return u, errors.New("未能固定预览版本的代码，请重新预览")
	}
	s.inventory = code.Inventory
	s.progress(runner.Progress{Stage: "verify"})
	// Once frozen, source modifications cannot affect this run, including
	// during a long wait for the selected device.
	copied := false
	for {
		if s.run.Hold {
			if err = s.waitFree(ctx); err != nil {
				return u, err
			}
		}
		u, err = s.attempt(ctx, &copied)
		if err != nil || u.State != "waiting" {
			return u, err
		}
		u.Inventory = s.inventory
		s.send(u)
		select {
		case <-ctx.Done():
			return u, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *runSession) waitFree(ctx context.Context) error {
	for {
		nodes, err := fetchNodes(ctx, s.cfg)
		if err == nil && maps.Equal(runDevices(nodes, s.target.ID), s.expected) {
			for _, n := range nodes {
				if n.ID != s.target.ID {
					continue
				}
				for _, g := range n.GPUs {
					if g.UUID == s.run.Work.Target.GPU && g.Load == "free" {
						return nil
					}
				}
			}
		}
		s.send(runner.RunUpdate{State: "waiting", Inventory: s.inventory, Message: "等待所选 GPU 空闲和有效采样，不会换卡"})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(4 * time.Second):
		}
	}
}

// A heartbeat only guards pre-launch work and the optional temporary hold.
// Once started the detached training container survives Runner restarts.
func (s *runSession) keep(ctx context.Context) func() {
	live, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-live.Done():
				return
			case <-tick.C:
				_, _ = s.host(live, "renew", nil)
			}
		}
	}()
	return func() {
		stop()
		<-done
		if s.run.Hold {
			release, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			_, _ = s.host(release, "release", nil)
		}
	}
}

func (s *runSession) attempt(ctx context.Context, copied *bool) (runner.RunUpdate, error) {
	var u runner.RunUpdate
	args := s.hostArgs(s.run.Plan)
	if s.run.Hold {
		reply, err := s.host(ctx, "hold", args)
		if err != nil {
			return u, err
		}
		if reply.State != "starting" {
			return reply.RunUpdate, nil
		}
		defer s.keep(ctx)()
	}
	s.memoryRequested = s.run.Work.Target.Cache == "memory" || s.run.Work.Target.Cache == "tmpfs"
	assets, err := s.bridge(ctx, "prepare", !*copied)
	if err != nil {
		return u, err
	}
	if len(assets.Mounts) != len(s.run.Assets) {
		return u, errors.New("输入准备不完整")
	}
	if !*copied {
		s.inventory = &runner.Report{Locations: slices.Concat(s.inventory.Locations, assets.Locations)}
		*copied = true
	}
	args["inputs"] = assets.Mounts
	if !s.run.Hold {
		if err = s.waitFree(ctx); err != nil {
			return u, err
		}
		defer s.keep(ctx)()
	}
	s.send(runner.RunUpdate{State: "starting", Message: "正在目标机核对单卡、环境和启动条件", Inventory: s.inventory})
	reply, err := s.host(ctx, "launch", args)
	if err != nil {
		return runner.RunUpdate{State: "unknown", Message: "启动结果待核实，" + err.Error()}, nil
	}
	return reply.RunUpdate, nil
}
