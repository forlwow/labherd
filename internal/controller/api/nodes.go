package api

import (
	"math"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
	"github.com/forlwow/labherd/internal/controller/registry"
)

// 以下类型是接口返回的 JSON 结构。字段名用小写下划线，单位写进字段名，与 proto 保持一致。
// 读不到或尚无采样的数值用指针，输出为 null，以便前端与 0 区分。

// nodeListResponse 是 GET /api/v1/nodes 的响应。
type nodeListResponse struct {
	Nodes []nodeJSON `json:"nodes"`
}

// nodeJSON 是一个节点的静态信息、在线状态和最近一次采样。
type nodeJSON struct {
	NodeID       string `json:"node_id"`
	InstanceID   string `json:"instance_id"`
	Hostname     string `json:"hostname"`
	IP           string `json:"ip"`
	AgentVersion string `json:"agent_version"`

	Status         string     `json:"status"`
	ConnectedAt    time.Time  `json:"connected_at"`
	LastSeenAt     time.Time  `json:"last_seen_at"`
	DisconnectedAt *time.Time `json:"disconnected_at"`
	// SampledAt 是最近一次采样的时刻；尚未收到指标时为 null。
	SampledAt           *time.Time `json:"sampled_at"`
	SampleReceivedAt    *time.Time `json:"sample_received_at"`
	CollectionMS        *uint64    `json:"collection_ms"`
	ProcessesAt         *time.Time `json:"processes_at"`
	ProcessesSampledAt  *time.Time `json:"processes_sampled_at"`
	ProcessesReceivedAt *time.Time `json:"processes_received_at"`
	FreshnessSource     string     `json:"freshness_source"`
	SampleStatus        string     `json:"sample_status"`
	ProcessesStatus     string     `json:"processes_status"`

	Host hostJSON  `json:"host"`
	GPUs []gpuJSON `json:"gpus"`
}

// hostJSON 是主机的静态信息与最近一次采样的主机指标。
type hostJSON struct {
	OS               string `json:"os"`
	KernelVersion    string `json:"kernel_version"`
	CPUModel         string `json:"cpu_model"`
	CPULogicalCores  uint32 `json:"cpu_logical_cores"`
	MemoryTotalBytes uint64 `json:"memory_total_bytes"`
	GPUDriverVersion string `json:"gpu_driver_version"`

	CPUUtilizationRatio  *float64      `json:"cpu_utilization_ratio"`
	Load1                *float64      `json:"load1"`
	Load5                *float64      `json:"load5"`
	Load15               *float64      `json:"load15"`
	IOWaitRatio          *float64      `json:"io_wait_ratio"`
	SwapTotalBytes       *uint64       `json:"swap_total_bytes"`
	SwapUsedBytes        *uint64       `json:"swap_used_bytes"`
	UptimeSeconds        *uint64       `json:"uptime_seconds"`
	Networks             []networkJSON `json:"networks"`
	BlockDevices         []blockJSON   `json:"block_devices"`
	MemoryAvailableBytes *uint64       `json:"memory_available_bytes"`
	MemoryUsedBytes      *uint64       `json:"memory_used_bytes"`
	Disks                []diskJSON    `json:"disks"`
}

type networkJSON struct {
	Device                 string   `json:"device"`
	ReceiveBytesTotal      uint64   `json:"receive_bytes_total"`
	TransmitBytesTotal     uint64   `json:"transmit_bytes_total"`
	ReceiveBytesPerSecond  *float64 `json:"receive_bytes_per_second"`
	TransmitBytesPerSecond *float64 `json:"transmit_bytes_per_second"`
	SpeedMbps              *uint64  `json:"speed_mbps"`
}

type blockJSON struct {
	Device              string   `json:"device"`
	Kind                string   `json:"kind"`
	MountPoints         []string `json:"mount_points"`
	ReadBytesPerSecond  *float64 `json:"read_bytes_per_second"`
	WriteBytesPerSecond *float64 `json:"write_bytes_per_second"`
	BusyRatio           *float64 `json:"busy_ratio"`
	AwaitMS             *float64 `json:"await_ms"`
}

// diskJSON 是一个挂载点的空间。
type diskJSON struct {
	MountPoint     string `json:"mount_point"`
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// gpuJSON 是一张 GPU 的静态信息与最近一次采样的指标。
type gpuJSON struct {
	UUID             string `json:"uuid"`
	Index            uint32 `json:"index"`
	Model            string `json:"model"`
	MemoryTotalBytes uint64 `json:"memory_total_bytes"`

	UtilizationRatio   *float64      `json:"utilization_ratio"`
	MemoryUsedBytes    *uint64       `json:"memory_used_bytes"`
	TemperatureCelsius *float64      `json:"temperature_celsius"`
	PowerWatts         *float64      `json:"power_watts"`
	Load               string        `json:"load"`
	LoadSince          *time.Time    `json:"load_since"`
	LoadDurationMS     *int64        `json:"load_duration_ms"`
	Processes          []processJSON `json:"processes"`
}

type processJSON struct {
	PID                uint32     `json:"pid"`
	User               string     `json:"user"`
	LoginUser          string     `json:"login_user"`
	Command            string     `json:"command"`
	StartedAt          *time.Time `json:"started_at"`
	MemoryUsedBytes    *uint64    `json:"memory_used_bytes"`
	ContainerID        string     `json:"container_id"`
	GraphicsOnly       bool       `json:"graphics_only"`
	SMUtilizationRatio *float64   `json:"sm_utilization_ratio"`
}

// toNodeJSON 把注册表中的节点转换为 JSON 结构。
func toNodeJSON(n registry.Node) nodeJSON {
	h := n.Host
	out := nodeJSON{
		NodeID:          n.NodeID,
		InstanceID:      n.InstanceID,
		Hostname:        n.Hostname,
		AgentVersion:    n.AgentVersion,
		Status:          string(n.Status),
		ConnectedAt:     n.ConnectedAt,
		LastSeenAt:      n.LastSeenAt,
		FreshnessSource: n.FreshnessSource,
		SampleStatus:    n.SampleStatus,
		ProcessesStatus: n.ProcessesStatus,
		IP:              n.IP,
		Host: hostJSON{
			OS:               h.GetOs(),
			KernelVersion:    h.GetKernelVersion(),
			CPUModel:         h.GetCpuModel(),
			CPULogicalCores:  h.GetCpuLogicalCores(),
			MemoryTotalBytes: h.GetMemoryTotalBytes(),
			GPUDriverVersion: h.GetGpuDriverVersion(),
			Disks:            []diskJSON{},
			Networks:         []networkJSON{},
			BlockDevices:     []blockJSON{},
		},
		GPUs: make([]gpuJSON, 0, len(n.GPUs)),
	}
	if !n.DisconnectedAt.IsZero() {
		out.DisconnectedAt = &n.DisconnectedAt
	}

	// GPU 以 Hello 中的清单为准，按 UUID 匹配最近一次采样的指标。
	var gpuMetrics map[string]*agentv1.GpuMetrics
	if s := n.LastSample; s != nil {
		sampledAt := s.GetCollectedAt().AsTime()
		out.SampledAt = &sampledAt
		if !n.SampleReceivedAt.IsZero() {
			out.SampleReceivedAt = &n.SampleReceivedAt
		}
		out.CollectionMS = s.CollectionMs
		fillHostMetrics(&out.Host, s.GetHost())

		gpuMetrics = make(map[string]*agentv1.GpuMetrics, len(s.GetGpus()))
		for _, m := range s.GetGpus() {
			gpuMetrics[m.GetUuid()] = m
		}
	}

	byGPU := make(map[string][]processJSON)
	if !n.ProcessesReceivedAt.IsZero() {
		out.ProcessesReceivedAt = &n.ProcessesReceivedAt
	}
	if !n.ProcessesSampledAt.IsZero() {
		out.ProcessesSampledAt = &n.ProcessesSampledAt
	}
	if n.Processes != nil {
		at := n.Processes.GetCollectedAt().AsTime()
		out.ProcessesAt = &at
		for _, p := range n.Processes.GetProcesses() {
			id := p.GetContainer().GetId()
			proc := processJSON{
				PID: p.GetPid(), User: p.GetUser(), LoginUser: p.GetLoginUser(),
				Command: p.GetCommand(), MemoryUsedBytes: p.GpuMemoryUsedBytes,
				SMUtilizationRatio: p.SmUtilizationRatio,
				GraphicsOnly:       p.GetGraphicsOnly(), ContainerID: id[:min(len(id), 12)],
			}
			if p.GetStartedAt().IsValid() {
				start := p.GetStartedAt().AsTime()
				proc.StartedAt = &start
			}
			byGPU[p.GetGpuUuid()] = append(byGPU[p.GetGpuUuid()], proc)
		}
	}
	for _, g := range n.GPUs {
		gj := gpuJSON{
			UUID:             g.GetUuid(),
			Index:            g.GetIndex(),
			Model:            g.GetModel(),
			MemoryTotalBytes: g.GetMemoryTotalBytes(),
			Load:             "unknown",
		}
		if n.Processes != nil {
			gj.Processes = append([]processJSON{}, byGPU[g.GetUuid()]...)
		}
		if state, ok := n.GPUStates[g.GetUuid()]; ok {
			gj.Load, gj.LoadSince = state.Load, &state.Since
			// 两个时刻都带有 Controller 的单调时钟读数。浏览器只拿到墙上时间。
			gj.LoadDurationMS = new(max(0, n.LastSeenAt.Sub(state.Since).Milliseconds()))
		}
		if m, ok := gpuMetrics[g.GetUuid()]; ok {
			gj.UtilizationRatio = finite(m.UtilizationRatio)
			gj.MemoryUsedBytes = m.MemoryUsedBytes
			gj.TemperatureCelsius = finite(m.TemperatureCelsius)
			gj.PowerWatts = finite(m.PowerWatts)
		}
		out.GPUs = append(out.GPUs, gj)
	}
	return out
}

// 单张卡的非有限读数不能让整个节点列表编码失败。
func finite(v *float64) *float64 {
	if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
		return nil
	}
	return v
}

// fillHostMetrics 填入采样中的主机指标。
// 已用内存按 proto 的约定由 Controller 计算：总量减去可用量。
func fillHostMetrics(h *hostJSON, m *agentv1.HostMetrics) {
	if m == nil {
		return
	}
	cpu := m.GetCpuUtilizationRatio()
	load1 := m.GetLoad1()
	available := m.GetMemoryAvailableBytes()
	h.CPUUtilizationRatio = &cpu
	h.Load1 = &load1
	h.Load5, h.Load15, h.IOWaitRatio = m.Load5, m.Load15, m.IoWaitRatio
	h.SwapTotalBytes, h.SwapUsedBytes, h.UptimeSeconds = m.SwapTotalBytes, m.SwapUsedBytes, m.UptimeSeconds
	for _, n := range m.GetNetworks() {
		h.Networks = append(h.Networks, networkJSON{
			Device: n.GetDevice(), ReceiveBytesTotal: n.GetReceiveBytesTotal(), TransmitBytesTotal: n.GetTransmitBytesTotal(),
			ReceiveBytesPerSecond: n.ReceiveBytesPerSecond, TransmitBytesPerSecond: n.TransmitBytesPerSecond, SpeedMbps: n.SpeedMbps,
		})
	}
	for _, b := range m.GetBlockDevices() {
		h.BlockDevices = append(h.BlockDevices, blockJSON{
			Device: b.GetDevice(), Kind: b.GetKind(), MountPoints: append([]string{}, b.GetMountPoints()...),
			ReadBytesPerSecond: b.ReadBytesPerSecond, WriteBytesPerSecond: b.WriteBytesPerSecond, BusyRatio: b.BusyRatio, AwaitMS: b.AwaitMs,
		})
	}
	h.MemoryAvailableBytes = &available
	if h.MemoryTotalBytes >= available {
		used := h.MemoryTotalBytes - available
		h.MemoryUsedBytes = &used
	}
	for _, d := range m.GetDisks() {
		h.Disks = append(h.Disks, diskJSON{
			MountPoint:     d.GetMountPoint(),
			TotalBytes:     d.GetTotalBytes(),
			AvailableBytes: d.GetAvailableBytes(),
		})
	}
}
