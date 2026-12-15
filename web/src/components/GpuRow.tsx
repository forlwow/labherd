import { Badge, Progress, Text, Tooltip } from '@mantine/core';
import type { Gpu } from '../api/types';
import { formatDuration, formatGiB, formatPercent, shortGpuModel } from '../utils/format';
import { GPU_LOAD_COLOR, GPU_LOAD_LABEL, gpuLoad, visibleProcesses } from '../utils/usage';
import classes from './GpuRow.module.css';

// GpuRow 是节点卡片中一张 GPU 的一行：利用率、显存、空闲标记。
export function GpuRow({
  gpu,
  lastSeen,
  hideLight,
}: {
  gpu: Gpu;
  lastSeen: string;
  hideLight: boolean;
}) {
  const load = gpuLoad(gpu);
  const processes = visibleProcesses(gpu, hideLight);
  const hidden = (gpu.processes?.length ?? 0) - processes.length;
  const owners = [
    ...new Set(
      processes.filter((p) => !p.graphics_only).map((p) => p.login_user || p.user || '未知用户'),
    ),
  ].join('、');
  const summary =
    owners ||
    (load === 'free' && gpu.load_since ? '已空闲 ' + formatDuration(gpu.load_since, lastSeen) : '');
  const note = [summary, hidden > 0 && `已隐藏 ${hidden} 个轻量进程`].filter(Boolean).join(' · ');
  const color = GPU_LOAD_COLOR[load];
  const memRatio =
    gpu.memory_used_bytes !== null && gpu.memory_total_bytes > 0
      ? gpu.memory_used_bytes / gpu.memory_total_bytes
      : null;

  return (
    <div className={classes.row} data-testid="gpu-row">
      <Text ff="monospace" size="sm" c="dimmed">
        #{gpu.index}
      </Text>
      <Tooltip label={gpu.model} openDelay={400}>
        <Text size="sm" truncate>
          {shortGpuModel(gpu.model)}
        </Text>
      </Tooltip>
      <div className={classes.metric}>
        <Text size="xs" ff="monospace">
          {formatPercent(gpu.utilization_ratio)}
        </Text>
        <Progress value={(gpu.utilization_ratio ?? 0) * 100} color={color} size="sm" />
      </div>
      <div className={classes.metric}>
        <Text size="xs" ff="monospace">
          {gpu.memory_used_bytes === null ? '—' : formatGiB(gpu.memory_used_bytes)} /{' '}
          {formatGiB(gpu.memory_total_bytes)} GB
        </Text>
        <Progress value={(memRatio ?? 0) * 100} color={color} size="sm" />
      </div>
      <Badge className={classes.badge} color={color} variant="light" size="sm" radius="sm">
        {GPU_LOAD_LABEL[load]}
      </Badge>
      {note && (
        <Text size="xs" c="dimmed" className={classes.note} truncate title={note}>
          {note}
        </Text>
      )}
    </div>
  );
}
