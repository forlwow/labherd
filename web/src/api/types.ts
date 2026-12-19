// 与 Controller 的 GET /api/v1/nodes 响应一一对应，见 internal/controller/api/nodes.go。
// 字段名保持接口中的小写下划线；读不到或尚无采样的数值为 null。

export type NodeStatus = 'online' | 'lost' | 'offline';
export type SampleStatus = 'waiting' | 'fresh' | 'stale' | 'failed' | 'future' | 'disconnected';

export interface Disk {
  mount_point: string;
  total_bytes: number;
  available_bytes: number;
}

export interface NetworkMetrics {
  device: string;
  receive_bytes_total: number;
  transmit_bytes_total: number;
  receive_bytes_per_second: number | null;
  transmit_bytes_per_second: number | null;
  speed_mbps: number | null;
}

export interface BlockMetrics {
  device: string;
  kind: string;
  mount_points: string[];
  read_bytes_per_second: number | null;
  write_bytes_per_second: number | null;
  busy_ratio: number | null;
  await_ms: number | null;
}

export interface Host {
  os: string;
  kernel_version: string;
  cpu_model: string;
  cpu_logical_cores: number;
  memory_total_bytes: number;
  gpu_driver_version: string;

  cpu_utilization_ratio: number | null;
  load1: number | null;
  load5?: number | null;
  load15?: number | null;
  io_wait_ratio?: number | null;
  swap_total_bytes?: number | null;
  swap_used_bytes?: number | null;
  uptime_seconds?: number | null;
  networks?: NetworkMetrics[];
  block_devices?: BlockMetrics[];
  memory_available_bytes: number | null;
  memory_used_bytes: number | null;
  disks: Disk[];
}

export interface GpuProcess {
  sm_utilization_ratio?: number | null;
  pid: number;
  user: string;
  login_user: string;
  command: string;
  started_at: string | null;
  memory_used_bytes: number | null;
  container_id: string;
  graphics_only: boolean;
}

export interface Gpu {
  load: 'free' | 'partial' | 'busy' | 'low' | 'unknown';
  load_since: string | null;
  load_duration_ms?: number | null;
  processes: GpuProcess[] | null;
  uuid: string;
  index: number;
  model: string;
  memory_total_bytes: number;

  utilization_ratio: number | null;
  memory_used_bytes: number | null;
  temperature_celsius: number | null;
  power_watts: number | null;
}

export interface Node {
  node_id: string;
  instance_id: string;
  hostname: string;
  // 节点 IP，大家习惯用它认服务器。Controller 尚未提供时缺省，页面退回显示主机名。
  ip?: string | null;
  agent_version: string;

  status: NodeStatus;
  connected_at: string;
  last_seen_at: string;
  disconnected_at: string | null;
  sampled_at: string | null;
  sample_received_at?: string | null;
  collection_ms?: number | null;
  processes_at: string | null;
  processes_sampled_at?: string | null;
  processes_received_at?: string | null;
  sample_status?: SampleStatus;
  processes_status?: SampleStatus;
  freshness_source?: 'session' | 'timestamp';

  host: Host;
  gpus: Gpu[];
}

export interface NodeListResponse {
  nodes: Node[];
}
