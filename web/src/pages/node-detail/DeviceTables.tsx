import { Progress, Group, Table, Text } from '@mantine/core';
import type { BlockMetrics, NetworkMetrics } from '../../api/types';
import { formatPercent, formatRate } from '../../utils/format';

function Activity({ ratio }: { ratio: number | null }) {
  if (ratio == null) return '—';
  return (
    <Group gap="xs" wrap="nowrap">
      <Progress size="sm" w={88} value={ratio * 100} color={ratio >= 0.9 ? 'orange' : 'blue'} />
      {formatPercent(ratio)}
    </Group>
  );
}

function linkUsage(n: NetworkMetrics) {
  if (!n.speed_mbps || n.receive_bytes_per_second == null || n.transmit_bytes_per_second == null)
    return null;
  return Math.min(
    1,
    (Math.max(n.receive_bytes_per_second, n.transmit_bytes_per_second) * 8) / (n.speed_mbps * 1e6),
  );
}

export function NetworkTable({ networks }: { networks: NetworkMetrics[] }) {
  if (!networks.length)
    return (
      <Text size="sm" c="dimmed">
        暂无网卡数据
      </Text>
    );
  return (
    <Table.ScrollContainer minWidth={620}>
      <Table verticalSpacing="xs" highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>网卡</Table.Th>
            <Table.Th>接收 ↓</Table.Th>
            <Table.Th>发送 ↑</Table.Th>
            <Table.Th>链路速率</Table.Th>
            <Table.Th>带宽利用率（较忙方向）</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody ff="monospace">
          {networks.map((n) => (
            <Table.Tr key={n.device}>
              <Table.Td>{n.device}</Table.Td>
              <Table.Td>{formatRate(n.receive_bytes_per_second)}</Table.Td>
              <Table.Td>{formatRate(n.transmit_bytes_per_second)}</Table.Td>
              <Table.Td>{n.speed_mbps ? n.speed_mbps + ' Mbps' : '—'}</Table.Td>
              <Table.Td>
                <Activity ratio={linkUsage(n)} />
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  );
}

export function BlockTable({ devices }: { devices: BlockMetrics[] }) {
  if (!devices.length)
    return (
      <Text size="sm" c="dimmed">
        暂无块设备数据
      </Text>
    );
  return (
    <Table.ScrollContainer minWidth={720}>
      <Table verticalSpacing="xs" highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>设备</Table.Th>
            <Table.Th>挂载点</Table.Th>
            <Table.Th>读取</Table.Th>
            <Table.Th>写入</Table.Th>
            <Table.Th>平均耗时</Table.Th>
            <Table.Th>繁忙时间占比</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody ff="monospace">
          {devices.map((b) => (
            <Table.Tr key={b.device}>
              <Table.Td>
                {b.device}{' '}
                <Text span size="xs" c="dimmed">
                  {b.kind}
                </Text>
              </Table.Td>
              <Table.Td>{b.mount_points.join('、') || '—'}</Table.Td>
              <Table.Td>{formatRate(b.read_bytes_per_second)}</Table.Td>
              <Table.Td>{formatRate(b.write_bytes_per_second)}</Table.Td>
              <Table.Td>{b.await_ms == null ? '—' : b.await_ms.toFixed(1) + ' ms'}</Table.Td>
              <Table.Td>
                <Activity ratio={b.busy_ratio} />
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  );
}
