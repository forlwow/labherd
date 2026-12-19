// Package registry 维护 Controller 已知的节点及其在线状态。
//
// 全部状态保存在内存中，Controller 重启后清空，Agent 重连后重新登记。
package registry

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// ErrSuperseded 是旧会话被同一节点的新会话取代时，其 ctx 的取消原因。
var ErrSuperseded = errors.New("session superseded by a newer one")

// Status 是节点的在线状态。
type Status string

// 节点状态。取值直接用于 JSON 输出，修改时注意兼容前端。
const (
	// StatusOnline 表示会话存在，且超时时间内收到过消息。
	StatusOnline Status = "online"
	// StatusLost 表示会话超时没有消息，或会话异常断开（网络中断、Agent 崩溃）。
	StatusLost Status = "lost"
	// StatusOffline 表示 Agent 正常结束了会话（如停止服务）。
	StatusOffline Status = "offline"
)

// Node 是某一时刻节点信息的副本。
//
// 其中的 proto 消息与注册表共享，调用方只能读取，不得修改。
type Node struct {
	NodeID     string
	InstanceID string
	Hostname   string
	// IP 仅用于显示：Agent 指定的地址，或 Controller 看到的连接来源地址。
	IP           string
	AgentVersion string
	Host         *agentv1.HostInfo
	GPUs         []*agentv1.GpuInfo

	Status Status
	// ConnectedAt 是最近一次会话建立的时刻。
	ConnectedAt time.Time
	// LastSeenAt 是最近一次收到该节点任意消息的时刻。
	LastSeenAt time.Time
	// DisconnectedAt 是最近一次会话结束的时刻；会话仍在时为零值。
	DisconnectedAt time.Time
	// LastSample 是当前 Agent 实例最新批次的最后一次采样；尚未收到指标时为 nil。
	LastSample *agentv1.MetricsSample
	// SampleReceivedAt 仅跟随被接受的最新指标，进程消息与心跳不会推进它。
	SampleReceivedAt time.Time
	// Processes 仅在当前会话有完整且未过期的快照时提供。
	Processes *agentv1.ProcessSnapshot
	// ProcessesReceivedAt 包括采集失败的快照，不随指标或心跳更新。
	ProcessesReceivedAt time.Time
	// FreshnessSource 是会话确认计时（session）或旧版采样时间检查（timestamp）。
	FreshnessSource string
	// SampleStatus 与 ProcessesStatus 由读取时刻决定，与节点在线状态分开。
	SampleStatus    string
	ProcessesStatus string
	// ProcessesSampledAt 保留最近一次快照的原始时间，过期后不返回进程列表。
	ProcessesSampledAt time.Time
	// GPUStates 按 UUID 索引。缺失表示无法判断。
	GPUStates map[string]GPUState
}

// Registry 保存所有节点。可被多个协程同时使用。
type Registry struct {
	timeout time.Duration
	now     func() time.Time

	mu     sync.Mutex
	nodes  map[string]*entry
	nextID uint64
}

// entry 是注册表内部的节点记录。
type entry struct {
	node Node // Status 字段不使用，读取时由 status 计算

	lastSeq       uint64 // 最近一次接受的指标批次序号，作用域为 Agent 实例。
	sampleFrom    time.Time
	processesFrom time.Time
	sessionID     uint64 // 当前会话的编号，用于识别已被取代的旧会话
	connected     bool
	cleanExit     bool
	cancel        context.CancelCauseFunc
}

// New 返回空的注册表。会话超过 timeout 没有收到消息时，节点视为失联。
func New(timeout time.Duration) *Registry {
	return &Registry{
		timeout: timeout,
		now:     time.Now,
		nodes:   make(map[string]*entry),
	}
}

// Session 是注册表中的一条会话。会话结束时必须调用 Close。
type Session struct {
	r      *Registry
	refs   *sampleRefs
	nodeID string
	id     uint64
	cancel context.CancelCauseFunc
}

// Connect 为 hello 对应的节点登记一条新会话。
//
// 返回的 ctx 派生自 parent。同一节点再次 Connect 时，旧会话的 ctx 以 ErrSuperseded 取消，
// 持有旧会话的一方应据此结束会话。按协议，同一节点同一时刻只保留一个会话：
// 断网后旧连接可能尚未被发现断开，新会话总要能顶替它。
func (r *Registry) Connect(parent context.Context, hello *agentv1.Hello) (*Session, context.Context) {
	ctx, cancel := context.WithCancelCause(parent)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.nextID++
	now := r.now()
	e, ok := r.nodes[hello.GetNodeId()]
	if !ok {
		e = &entry{}
		r.nodes[hello.GetNodeId()] = e
	} else if e.connected {
		e.cancel(ErrSuperseded)
	}

	// Agent 重启（instance_id 变化）后，旧进程的采样不再代表当前状态。
	lastSample := e.node.LastSample
	receivedAt := e.node.SampleReceivedAt
	if e.node.InstanceID != hello.GetInstanceId() {
		lastSample = nil
		e.lastSeq = 0
		receivedAt = time.Time{}
	}

	e.node = Node{
		NodeID:           hello.GetNodeId(),
		InstanceID:       hello.GetInstanceId(),
		Hostname:         hello.GetHostname(),
		AgentVersion:     hello.GetAgentVersion(),
		Host:             hello.GetHost(),
		GPUs:             hello.GetGpus(),
		ConnectedAt:      now,
		LastSeenAt:       now,
		LastSample:       lastSample,
		SampleReceivedAt: receivedAt,
		IP:               hello.GetIp(),
	}
	e.sessionID = r.nextID
	e.connected = true
	e.cleanExit = false
	e.cancel = cancel

	s := &Session{r: r, nodeID: hello.GetNodeId(), id: r.nextID, cancel: cancel}
	e.processesFrom = time.Time{}
	e.sampleFrom = time.Time{}
	e.node.FreshnessSource = "timestamp"
	if hello.GetSupportsSampleRef() {
		s.refs = &sampleRefs{}
		e.node.FreshnessSource = "session"
	} else if lastSample != nil && lastSample.GetSampleRef() == "" {
		e.sampleFrom = lastSample.GetCollectedAt().AsTime()
	}
	return s, ctx
}

// Touch 记录收到了该会话的一条消息。
func (s *Session) Touch() {
	s.update(func(e *entry, now time.Time) {
		e.node.LastSeenAt = now
	})
}

// RecordBatch 只将最新批次中的最后一次采样用于实时展示。
// 同一实例的批次序号单调递增，即使系统校时导致采样时间回退，也能区分新数据与重发。
func (s *Session) RecordBatch(batch *agentv1.MetricsBatch) {
	samples := batch.GetSamples()
	if len(samples) == 0 {
		return
	}
	sample := samples[len(samples)-1]
	s.update(func(e *entry, now time.Time) {
		e.node.LastSeenAt = now
		last := e.node.LastSample
		seq := batch.GetSeq()
		if (seq != 0 || s.refs != nil) && seq <= e.lastSeq {
			return
		}
		start := s.sampleStart(sample.GetSampleRef(), sample.GetCollectedAt())
		if s.refs != nil && !fresh(start, now) {
			return
		}
		if !sample.GetCollectedAt().IsValid() {
			e.sampleFrom = time.Time{}
			e.node.GPUStates = nil
			return
		}
		if s.refs == nil && last != nil && !sample.GetCollectedAt().AsTime().After(last.GetCollectedAt().AsTime()) {
			// 缺少有效序号时只能按时间排序。已编号的新样本回拨后必须重新确认进程。
			if seq == 0 {
				return
			}
			e.node.Processes = nil
			e.node.ProcessesReceivedAt = time.Time{}
			e.processesFrom = time.Time{}
			e.node.GPUStates = nil
		}
		if seq > 0 {
			e.lastSeq = seq
		}
		e.expireGPUStates(now)
		e.sampleFrom = start
		e.node.LastSample = sample
		e.node.SampleReceivedAt = now
		e.updateGPUStates(now)
	})
}

// Close 结束会话。err 为 nil 表示 Agent 正常结束，节点标为离线；否则标为失联。
// 会话已被取代时，只释放资源，不改变节点状态。可以重复调用。
func (s *Session) Close(err error) {
	s.update(func(e *entry, now time.Time) {
		e.connected = false
		e.cleanExit = err == nil
		e.node.DisconnectedAt = now
	})
	s.cancel(context.Canceled)
}

// update 在会话仍是节点的当前会话时，对节点记录执行 fn。
func (s *Session) update(fn func(e *entry, now time.Time)) {
	r := s.r
	r.mu.Lock()
	defer r.mu.Unlock()

	e, ok := r.nodes[s.nodeID]
	if !ok || e.sessionID != s.id || !e.connected {
		return
	}
	now := r.now()
	if now.Sub(e.node.LastSeenAt) > r.timeout {
		e.node.GPUStates = nil
	}
	fn(e, now)
}

// List 返回所有节点，按 NodeID 排序。
func (r *Registry) List() []Node {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	nodes := make([]Node, 0, len(r.nodes))
	for _, e := range r.nodes {
		nodes = append(nodes, r.view(e, now))
	}
	slices.SortFunc(nodes, func(a, b Node) int { return strings.Compare(a.NodeID, b.NodeID) })
	return nodes
}

// Get 返回指定节点；节点不存在时 ok 为 false。
func (r *Registry) Get(nodeID string) (node Node, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	e, ok := r.nodes[nodeID]
	if !ok {
		return Node{}, false
	}
	return r.view(e, r.now()), true
}

// view 返回节点记录的副本，并按当前时刻计算状态。调用方须持有 r.mu。
func (r *Registry) view(e *entry, now time.Time) Node {
	n := e.node
	switch {
	case e.connected && now.Sub(n.LastSeenAt) <= r.timeout:
		n.Status = StatusOnline
	case !e.connected && e.cleanExit:
		n.Status = StatusOffline
	default:
		n.Status = StatusLost
	}
	n.SampleStatus = sampleStatus(e.sampleFrom, n.ConnectedAt, now)
	n.ProcessesStatus = sampleStatus(e.processesFrom, n.ConnectedAt, now)
	if n.Processes != nil {
		n.ProcessesSampledAt = n.Processes.GetCollectedAt().AsTime()
		if n.ProcessesStatus == "fresh" && n.Processes.GetUnavailable() {
			n.ProcessesStatus = "failed"
		}
	}
	if n.Status != StatusOnline {
		n.SampleStatus, n.ProcessesStatus = "disconnected", "disconnected"
	}
	if n.ProcessesStatus != "fresh" {
		n.Processes = nil
	}
	if n.Processes == nil || n.SampleStatus != "fresh" {
		n.GPUStates = nil
	}
	return n
}
