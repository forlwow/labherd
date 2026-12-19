package registry

import (
	"math"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// GPUState 记录连续观测到的状态。Since 仅表示本次会话内的观测起点。
type GPUState struct {
	Load  string
	Since time.Time
}

// RecordProcesses 替换整个快照，空列表清除旧进程，失败快照使空闲判断立即失效。
func (s *Session) RecordProcesses(snapshot *agentv1.ProcessSnapshot) {
	s.update(func(e *entry, now time.Time) {
		e.node.LastSeenAt = now
		last := e.node.Processes
		ts := snapshot.GetCollectedAt()
		start := s.sampleStart(snapshot.GetSampleRef(), ts)
		if s.refs != nil {
			if snapshot.GetSeq() <= last.GetSeq() || !fresh(start, now) {
				return
			}
		} else if last != nil && ts.IsValid() {
			// 相同时刻只允许失败撤销成功，重发成功不能覆盖失败。
			order := ts.AsTime().Compare(last.GetCollectedAt().AsTime())
			if order < 0 || (order == 0 && (!snapshot.GetUnavailable() || last.GetUnavailable())) {
				return
			}
		}
		if !ts.IsValid() {
			e.processesFrom = time.Time{}
			e.node.GPUStates = nil
			return
		}
		e.expireGPUStates(now)
		e.processesFrom = start
		e.node.ProcessesReceivedAt = now
		e.node.Processes = snapshot
		e.updateGPUStates(now)
	})
}

// 收到新消息前检查上一轮是否中断，避免把长时间无数据计为空闲。
func (e *entry) expireGPUStates(now time.Time) {
	if !fresh(e.sampleFrom, now) || !fresh(e.processesFrom, now) {
		e.node.GPUStates = nil
	}
}

func (e *entry) updateGPUStates(now time.Time) {
	n := &e.node
	if !fresh(e.sampleFrom, now) || !fresh(e.processesFrom, now) || n.Processes.GetUnavailable() {
		n.GPUStates = nil
		return
	}
	computing := map[string]bool{}
	for _, p := range n.Processes.GetProcesses() {
		if !p.GetGraphicsOnly() {
			computing[p.GetGpuUuid()] = true
		}
	}
	total := map[string]uint64{}
	for _, g := range n.GPUs {
		total[g.GetUuid()] = g.GetMemoryTotalBytes()
	}
	// 已返回给 API 的映射保持只读，每次生成新映射。
	states := make(map[string]GPUState, len(n.GPUs))
	for _, g := range n.LastSample.GetGpus() {
		id := g.GetUuid()
		if total[id] == 0 || g.UtilizationRatio == nil || g.MemoryUsedBytes == nil {
			continue
		}
		util := g.GetUtilizationRatio()
		if math.IsNaN(util) || util < 0 || util > 1 || g.GetMemoryUsedBytes() > total[id] {
			continue
		}
		mem := float64(g.GetMemoryUsedBytes()) / float64(total[id])
		load := "partial"
		switch {
		case computing[id] && util < 0.1:
			load = "low"
		case max(mem, util) >= 0.8:
			load = "busy"
		case !computing[id] && max(mem, util) < 0.1:
			load = "free"
		}
		state := n.GPUStates[id]
		if state.Load != load {
			state = GPUState{Load: load, Since: now}
		}
		states[id] = state
	}
	n.GPUStates = states
}
