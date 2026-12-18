import { Anchor, Badge, Card, Divider, Group, Stack, Text } from '@mantine/core';
import { Link } from 'react-router';
import type { Node } from '../api/types';
import { formatBytes, formatPercent, formatRate } from '../utils/format';
import { isDiskNearlyFull } from '../utils/usage';
import { DiskList } from './DiskList';
import { GpuRow } from './GpuRow';
import { StatusBadge } from './StatusBadge';

function SectionLabel({ children }: { children: string }) {
  return (
    <Text size="xs" c="dimmed" fw={600} tt="uppercase">
      {children}
    </Text>
  );
}

// NodeCard 是首页的一张节点卡片：标题（IP + 主机名）、主机概况、每张 GPU 一行、磁盘列表。
export function NodeCard({ node, hideLight = false }: { node: Node; hideLight?: boolean }) {
  const { host } = node;
  const isOnline = node.status === 'online';
  const network = host.networks
    ?.filter((n) => n.receive_bytes_per_second != null && n.transmit_bytes_per_second != null)
    .sort(
      (a, b) =>
        Math.max(b.receive_bytes_per_second!, b.transmit_bytes_per_second!) -
        Math.max(a.receive_bytes_per_second!, a.transmit_bytes_per_second!),
    )[0];
  const device = host.block_devices
    ?.filter((b) => b.busy_ratio != null)
    .sort((a, b) => b.busy_ratio! - a.busy_ratio!)[0];
  const nearlyFullCount = host.disks.filter(isDiskNearlyFull).length;

  return (
    <Card withBorder padding="md" style={{ opacity: isOnline ? 1 : 0.55 }} data-testid="node-card">
      <Stack gap="sm">
        <Group justify="space-between" gap="xs">
          <Group gap="xs" wrap="nowrap" style={{ minWidth: 0 }}>
            <Anchor
              component={Link}
              to={`/nodes/${encodeURIComponent(node.node_id)}`}
              ff="monospace"
              fw={700}
              size="lg"
              c="bright"
              style={{ flexShrink: 0 }}
            >
              {node.ip || node.hostname}
            </Anchor>
            {node.ip && (
              <Text c="dimmed" size="sm" truncate>
                {node.hostname}
              </Text>
            )}
            <StatusBadge node={node} />
          </Group>
          <Group gap="md" wrap="nowrap" style={{ flexShrink: 0 }}>
            <Text size="xs" c="dimmed">
              CPU{' '}
              <Text span ff="monospace" c="bright">
                {formatPercent(host.cpu_utilization_ratio)}
              </Text>
            </Text>
            <Text size="xs" c="dimmed">
              内存{' '}
              <Text span ff="monospace" c="bright">
                {host.memory_used_bytes === null ? '—' : formatBytes(host.memory_used_bytes)} /{' '}
                {formatBytes(host.memory_total_bytes)}
              </Text>
            </Text>
          </Group>
        </Group>

        {isOnline && (network || device || host.io_wait_ratio != null) && (
          <Group gap="md" fz="xs" c="dimmed">
            {network && (
              <span title="收发峰值最高的网卡">
                {network.device} ↓ {formatRate(network.receive_bytes_per_second)} ↑{' '}
                {formatRate(network.transmit_bytes_per_second)}
              </span>
            )}
            {device && (
              <span title="繁忙时间占比最高的块设备">
                {device.device} 繁忙 {formatPercent(device.busy_ratio)}
              </span>
            )}
            {host.io_wait_ratio != null && (
              <span>CPU 等待 I/O {formatPercent(host.io_wait_ratio)}</span>
            )}
          </Group>
        )}
        <Stack gap={6}>
          <Group justify="space-between">
            <SectionLabel>GPU</SectionLabel>
            {isOnline && node.gpus.length > 0 && !node.processes_at && (
              <Text size="xs" c="dimmed">
                进程数据不可用
              </Text>
            )}
          </Group>
          {node.gpus.length === 0 ? (
            <Text size="xs" c="dimmed">
              没有检测到 GPU
            </Text>
          ) : (
            node.gpus.map((g) => (
              <GpuRow key={g.uuid} gpu={g} lastSeen={node.last_seen_at} hideLight={hideLight} />
            ))
          )}
        </Stack>

        <Divider />

        <Stack gap={6}>
          <Group justify="space-between">
            <SectionLabel>磁盘</SectionLabel>
            {nearlyFullCount > 0 && (
              <Badge color="red" variant="light" size="xs" radius="sm">
                {nearlyFullCount} 块将满
              </Badge>
            )}
          </Group>
          <DiskList disks={host.disks} />
        </Stack>
      </Stack>
    </Card>
  );
}
