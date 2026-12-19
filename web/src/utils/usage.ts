import type { Disk, Gpu, GpuProcess, Node, NodeStatus } from '../api/types';

export const LIGHT_PROCESS_MIB = 512;
export const LIGHT_PROCESS_PERCENT = 10;

// 仅过滤展示内容，保留原始快照和 Controller 计算的状态。
export function visibleProcesses(gpu: Gpu, hideLight: boolean) {
  const all = gpu.processes ?? [];
  if (!hideLight || gpuLoad(gpu) === 'unknown') return all;
  return all.filter((p) => {
    if (p.memory_used_bytes == null || p.memory_used_bytes > LIGHT_PROCESS_MIB * 1024 ** 2) {
      return true;
    }
    // 纯图形进程常缺少 SM 采样，不能把同卡训练任务的负载算给它。
    if (p.graphics_only && p.sm_utilization_ratio == null) return false;
    const utilization = p.sm_utilization_ratio ?? gpu.utilization_ratio;
    return utilization == null || utilization >= LIGHT_PROCESS_PERCENT / 100;
  });
}

// 空闲判定统一由 Controller 完成。旧版本、断线和过期数据都不能计为空闲。
export function gpuLoad(gpu: Gpu): Gpu['load'] {
  return gpu.processes == null ? 'unknown' : (gpu.load ?? 'unknown');
}

// 新版用 Controller 的单调时钟计时。仅在旧接口上用两个时间戳相减。
export function idleDurationMs(gpu: Gpu, lastSeen: string) {
  if (gpuLoad(gpu) !== 'free') return null;
  if (gpu.load_duration_ms != null) return gpu.load_duration_ms;
  return gpu.load_since ? Math.max(0, Date.parse(lastSeen) - Date.parse(gpu.load_since)) : null;
}

export function withoutLiveData(node: Node): Node {
  return {
    ...node,
    processes_at: null,
    processes_status: 'disconnected',
    sample_status: 'disconnected',
    host: { ...node.host, networks: [], block_devices: [], io_wait_ratio: null },
    gpus: node.gpus.map((gpu) => ({
      ...gpu,
      processes: null,
      load: 'unknown',
      load_since: null,
      load_duration_ms: null,
    })),
  };
}

export const GPU_LOAD_LABEL: Record<Gpu['load'], string> = {
  free: '空闲',
  partial: '使用中',
  busy: '满载',
  low: '低负载占用',
  unknown: '未知',
};

export const GPU_LOAD_COLOR: Record<Gpu['load'], string> = {
  free: 'teal',
  partial: 'blue',
  busy: 'red',
  low: 'yellow',
  unknown: 'gray',
};

export function diskUsedRatio(disk: Disk): number {
  if (disk.total_bytes <= 0) return 0;
  return 1 - disk.available_bytes / disk.total_bytes;
}

const DISK_WARN_RATIO = 0.9;
const DISK_CRITICAL_RATIO = 0.95;

// diskColor 只在快满时着色，正常的磁盘用中性色。
export function diskColor(disk: Disk): string {
  const ratio = diskUsedRatio(disk);
  if (ratio >= DISK_CRITICAL_RATIO) return 'red';
  if (ratio >= DISK_WARN_RATIO) return 'yellow';
  return 'gray.6';
}

export function isDiskNearlyFull(disk: Disk): boolean {
  return diskUsedRatio(disk) >= DISK_WARN_RATIO;
}

// sortDisksByFree 按剩余空间从多到少排序，找地方放数据时一眼就能看到。
export function sortDisksByFree(disks: Disk[]): Disk[] {
  return [...disks].sort((a, b) => b.available_bytes - a.available_bytes);
}

const STATUS_ORDER: Record<NodeStatus, number> = { online: 0, lost: 1, offline: 2 };

// sortNodes 在线的排前面；同一状态内按 IP（没有 IP 时按主机名）自然排序。
export function sortNodes(nodes: Node[]): Node[] {
  return [...nodes].sort(
    (a, b) =>
      STATUS_ORDER[a.status] - STATUS_ORDER[b.status] ||
      nodeLabel(a).localeCompare(nodeLabel(b), undefined, { numeric: true }),
  );
}

export function nodeLabel(node: Node): string {
  return node.ip || node.hostname || node.node_id;
}

// countGpus 统计在线节点上的空闲 GPU 与全部 GPU。失联和离线节点的数据不可信，不计入。
export function countGpus(nodes: Node[]): { freeCount: number; totalCount: number } {
  let freeCount = 0;
  let totalCount = 0;
  for (const node of nodes) {
    if (node.status !== 'online') continue;
    for (const gpu of node.gpus) {
      totalCount++;
      if (gpuLoad(gpu) === 'free') freeCount++;
    }
  }
  return { freeCount, totalCount };
}

export function computeOwners(processes: GpuProcess[]) {
  return [
    ...new Set(
      processes.filter((p) => !p.graphics_only).map((p) => p.login_user || p.user || '未知用户'),
    ),
  ].join('、');
}
