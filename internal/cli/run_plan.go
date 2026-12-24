package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forlwow/labherd/internal/runner"
)

type runRoot struct {
	root
	Device  *uint64 `json:"device,omitempty"`
	MountID string  `json:"mount_id,omitempty"`
}

type runSession struct {
	memoryRequested bool
	cfg             config
	run             runner.Run
	allowed         map[string]os.FileInfo
	send            func(runner.RunUpdate)
	target          target
	dirs            map[string]runRoot
	disks           map[string]storage
	endpoints       []endpoint
	expected        map[int]string
	inventory       *runner.Report
}

func (s *runSession) progress(p runner.Progress) {
	state := "preparing"
	if s.run.State == "inspecting" {
		state = "inspecting"
	} else if p.Stage == "building" || p.Stage == "starting" {
		state = p.Stage
	}
	s.send(runner.RunUpdate{State: state, Progress: &p, Inventory: s.inventory})
}

// Resolve every writable path independently, including implicit defaults. A
// missing or disallowed volume must never silently select another directory.
func (s *runSession) authorize(ctx context.Context, recovery bool) error {
	r := s.run
	t := r.Work.Target
	for _, dest := range s.cfg.Nodes {
		if dest.ID == t.Node {
			s.target = dest
			break
		}
	}
	if s.target.ID == "" || t.Storage == "" || t.GPU == "" || !runID.MatchString(r.ID) || !runID.MatchString(r.Owner) || !runID.MatchString(r.Work.ProjectID) {
		return errors.New("实验编号、节点、显卡或磁盘授权无效")
	}
	if s.target.Image == "" {
		s.target.Image = "ubuntu:22.04"
	}
	paths := map[string]string{"code": t.Storage}
	if !recovery {
		if t.Cache != "" && (!s.cfg.transfers || t.Cache != "memory" && t.Cache != "tmpfs") {
			return errors.New("未协商该实验输入缓存策略，请升级 Runner 后重新预览")
		}
		if s.allowed[r.Work.Source] == nil || r.Work.StorageWork != nil {
			return errors.New("请重新核对 --source 源码授权")
		}
		paths["cache"], paths["output"] = t.Storage, t.Storage
		for _, a := range r.Assets {
			use := a.Kind
			if use == "input" {
				use = "dataset"
			}
			if use != "environment" && use != "dataset" {
				return errors.New("未知的实验输入用途")
			}
			paths[use] = t.Storage
		}
		for use, path := range t.Paths {
			if use == "code" || !validPurpose(use) || path == "" {
				return errors.New("无效的实验磁盘用途")
			}
			paths[use] = path
		}
	}
	policy := policies{authorizer: personalPolicy{}}
	s.dirs = map[string]runRoot{}
	user := s.cfg.identity()
	for use, path := range paths {
		selected, err := policy.prepare(ctx, user, s.target, options{gpu: -1, storage: path, purpose: use})
		if err != nil {
			return fmt.Errorf("%s %s: %w", use, path, err)
		}
		d := selected.Storage[0]
		if err = policy.authorize(user, runExperiment, d.resource(t.Node)); err != nil {
			return err
		}
		if !recovery && s.target.Local && (strings.HasPrefix(path+"/", r.Work.Source+"/") || strings.HasPrefix(r.Work.Source+"/", path+"/")) {
			return errors.New("实验存储目录与源码不能相互包含")
		}
		s.dirs[use] = runRoot{root: d}
	}
	return nil
}

func runDevices(nodes []node, id string) map[int]string {
	for _, n := range nodes {
		if n.ID != id || n.Status != "online" || n.Sample != "fresh" {
			continue
		}
		expected := map[int]string{}
		for _, g := range n.GPUs {
			if g.UUID == "" || g.Index < 0 || expected[g.Index] != "" {
				return nil
			}
			expected[g.Index] = g.UUID
		}
		return expected
	}
	return nil
}

func (s *runSession) probe(ctx context.Context) error {
	nodes, err := fetchNodes(ctx, s.cfg)
	if err != nil {
		return err
	}
	s.expected = runDevices(nodes, s.target.ID)
	if len(s.expected) == 0 {
		return errors.New("目标设备清单不可用")
	}
	selected := s.target
	selected.Storage = nil
	for _, d := range s.dirs {
		if !slices.ContainsFunc(selected.Storage, func(v root) bool { return v.Path == d.Path }) {
			selected.Storage = append(selected.Storage, d.root)
		}
	}
	p, err := runProbe(ctx, selected, options{gpu: -1}, s.expected)
	if err != nil {
		return err
	}
	if p.GPU.Status != "pass" || p.Docker.Status == "fail" {
		return errors.New("目标机设备或 Docker 不可用，请执行 labherd doctor 检查")
	}
	s.target.Account = p.Account
	s.disks = map[string]storage{}
	for _, disk := range p.Storage {
		if disk.Status == "fail" || disk.Device == nil || disk.MountID == "" || disk.Usable == 0 {
			return fmt.Errorf("磁盘 %s 不可用，%s", disk.Path, disk.Message)
		}
		s.disks[disk.Path] = disk
	}
	for use, d := range s.dirs {
		disk := s.disks[d.Path]
		d.Device, d.MountID = disk.Device, disk.MountID
		s.dirs[use] = d
	}
	s.endpoints, err = storageEndpoints(s.cfg, runner.Work{}, personalPolicy{})
	if err != nil {
		return err
	}
	for i := range s.endpoints {
		ep := &s.endpoints[i]
		ep.Expected = runDevices(nodes, ep.ID)
		if ep.ID == s.target.ID {
			ep.Account = p.Account
			for k, d := range ep.Roots {
				ep.Roots[k].MountID = s.disks[d.Path].MountID
			}
		}
	}
	return nil
}

func (s *runSession) binding(plan runner.RunPlan) string {
	plan.Binding = ""
	r := s.run
	// Include effective login, local policy and device identity. Free space is
	// deliberately rechecked separately since it changes between requests.
	data, err := json.Marshal([]any{r.Owner, r.ID, r.Work, r.Assets, r.Hold, r.Command, r.Argv, plan, s.dirs, s.target, s.cfg.Experiments[r.Work.Source], s.expected})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *runSession) capacity(plan *runner.RunPlan) uint64 {
	// A private writable worktree is required even if no files changed.
	need := map[string]uint64{}
	code := s.dirs["code"].Path
	need[code] = plan.Bytes
	if plan.SnapshotID == s.run.ID {
		need[code] += plan.Bytes
	}
	for _, i := range plan.Inputs {
		if i.Copy {
			need[i.Root] += i.From.Bytes
		}
	}
	perDevice := map[uint64]uint64{}
	for path, n := range need {
		perDevice[*s.disks[path].Device] += n
	}
	var short uint64
	for path, d := range s.disks {
		n := need[path]
		if n > d.Usable {
			short = max(short, n-d.Usable)
		}
		if d.Available != nil {
			limit := *d.Available - min(*d.Available, d.Reserve)
			if sum := perDevice[*d.Device]; sum > limit {
				short = max(short, sum-limit)
			}
		}
	}
	return short
}

func (s *runSession) hostArgs(plan *runner.RunPlan) map[string]any {
	r := s.run
	w := r.Work
	hooks := s.cfg.Experiments[w.Source]
	var env string
	for _, input := range plan.Inputs {
		if input.From.Kind == "environment" {
			env = input.Dest
		}
	}
	return map[string]any{
		"expected": s.expected, "image": s.target.Image, "image_id": plan.ImageID, "libraries_digest": plan.LibrariesDigest, "source": w.Source, "output": w.Output,
		"env_prefix": env, "inputs": plan.Inputs, "cache_root": s.dirs["cache"], "output_root": s.dirs["output"],
		"snapshot": filepath.Join(w.Target.Storage, ".labherd", "snapshots", w.ProjectID, plan.SnapshotID), "digest": plan.Digest,
		"snapshot_bytes": plan.Bytes, "hold": r.Hold, "argv": plan.Argv, "build": hooks.Build, "test": hooks.Test, "libraries": s.target.Libraries,
	}
}

func (s *runSession) code(ctx context.Context) (runner.Result, error) {
	w := s.run.Work
	w.Action = "preview"
	if s.run.State == "preparing" {
		w.Action, w.Selected, w.Digest = "sync", w.Target.Storage, s.run.Plan.SyncDigest
	}
	// Exclusion of locally granted originals must not mutate the immutable spec.
	w.Inputs = slices.Clone(w.Inputs)
	job := runner.Job{ID: s.run.ID, Request: w, Report: s.progress}
	if w.Action == "sync" && s.run.Plan.SnapshotID == job.ID {
		d := s.dirs["code"]
		job.Pin = &runner.SnapshotPin{Digest: s.run.Plan.Digest, Account: s.target.Account, Device: *d.Device, MountID: d.MountID}
	}
	return executeJob(ctx, s.cfg, s.allowed, job)
}

func (s *runSession) preview(ctx context.Context) (runner.RunUpdate, error) {
	var u runner.RunUpdate
	code, err := s.code(ctx)
	if code.Shortfall > 0 {
		return u, fmt.Errorf("代码快照超出磁盘空间或写入预算，还缺 %d 字节", code.Shortfall)
	}
	if err != nil {
		return u, err
	}
	res, err := s.bridge(ctx, "inspect", false)
	if err != nil {
		return u, err
	}
	p := &runner.RunPlan{Argv: res.Argv, Inputs: res.Inputs, Image: s.target.Image, Digest: code.SourceDigest, SyncDigest: code.Digest, SnapshotID: code.SnapshotID, Bytes: code.Bytes, CodeBytes: code.Transfer, Transfer: code.Transfer}
	for _, i := range p.Inputs {
		if i.Copy {
			p.Transfer += i.From.Bytes
		}
	}
	host, err := s.host(ctx, "inspect", s.hostArgs(p))
	if err != nil {
		return u, err
	}
	p.ImageID, p.OutputPath = host.ImageID, host.OutputPath
	p.LibrariesDigest = host.LibrariesDigest
	p.Shortfall = s.capacity(p)
	p.Binding = s.binding(*p)
	if p.Shortfall > 0 {
		return runner.RunUpdate{State: "failed", Plan: p, Message: fmt.Sprintf("目标磁盘或写入预算至少还缺 %d 字节", p.Shortfall)}, nil
	}
	if p.Binding == "" || p.Digest == "" || p.ImageID == "" || p.LibrariesDigest == "" || p.OutputPath == "" || len(p.Inputs) != len(s.run.Assets) || !runner.ValidArgv(p.Argv) {
		return u, errors.New("实验预览不完整")
	}
	return runner.RunUpdate{State: "ready", Plan: p, Message: "预览已就绪，确认后才写入和运行"}, nil
}
