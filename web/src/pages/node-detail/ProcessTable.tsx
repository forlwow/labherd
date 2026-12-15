import { Table, Text } from '@mantine/core';
import type { Node } from '../../api/types';
import { formatBytes, formatDuration, formatPercent } from '../../utils/format';
import { visibleProcesses } from '../../utils/usage';

export function ProcessTable({ node, hideLight }: { node: Node; hideLight: boolean }) {
  const at = node.processes_at;
  if (!at) {
    return (
      <Text c="dimmed" size="sm">
        暂无有效进程快照，无法确认 GPU 是否空闲。
      </Text>
    );
  }
  const rows = node.gpus.flatMap((g) =>
    visibleProcesses(g, hideLight).map((p) => (
      <Table.Tr key={g.uuid + '/' + p.pid}>
        <Table.Td>#{g.index}</Table.Td>
        <Table.Td>
          {p.login_user || p.user || '未知用户'}
          {p.login_user && p.user && p.login_user !== p.user && (
            <Text size="xs" c="dimmed">
              运行身份 {p.user}
            </Text>
          )}
        </Table.Td>
        <Table.Td ff="monospace">{p.pid}</Table.Td>
        <Table.Td>
          {p.command || '—'}
          {p.graphics_only && '（图形）'}
        </Table.Td>
        <Table.Td ff="monospace">
          {p.memory_used_bytes === null ? '—' : formatBytes(p.memory_used_bytes)}
        </Table.Td>
        <Table.Td ff="monospace">{formatPercent(p.sm_utilization_ratio ?? null)}</Table.Td>
        <Table.Td title={p.started_at ?? undefined}>
          {p.started_at ? formatDuration(p.started_at, at) : '—'}
        </Table.Td>
        <Table.Td ff="monospace">{p.container_id || '—'}</Table.Td>
      </Table.Tr>
    )),
  );
  const hidden = node.gpus.reduce((sum, g) => sum + (g.processes?.length ?? 0), 0) - rows.length;
  if (!rows.length && !hidden)
    return (
      <Text c="dimmed" size="sm">
        当前没有 GPU 进程
      </Text>
    );
  return (
    <>
      {hidden > 0 && (
        <Text c="dimmed" size="sm">
          已隐藏 {hidden} 个轻量进程
        </Text>
      )}
      {rows.length > 0 && (
        <Table.ScrollContainer minWidth={800}>
          <Table verticalSpacing="xs" highlightOnHover>
            <Table.Thead>
              <Table.Tr>
                {[
                  'GPU',
                  '用户',
                  'PID',
                  '进程名',
                  '显存',
                  'SM 利用率',
                  '进程运行时长',
                  '容器 ID',
                ].map((title) => (
                  <Table.Th key={title}>{title}</Table.Th>
                ))}
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>{rows}</Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
    </>
  );
}
