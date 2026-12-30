import { Badge, Group, Stack, Text } from '@mantine/core';
import type { LatestCheck } from '../../api/accounts';

const reasons: Record<string, string> = {
  no_space: '可用空间不足',
  quota_exceeded: '配额不足',
  permission_denied: '无写入权限',
  read_only: '只读挂载',
  io_error: '读写错误',
  unsafe_path: '路径不安全',
  missing_path: '路径缺失',
  mount_changed: '挂载已变化',
  no_inodes: '无可用 inode',
  cleanup_failed: '清理失败，请核对残留',
  short_write: '写入不完整',
  budget_unavailable: '配额未核实',
  limit_exceeded: '超过单次写入上限',
};
const labels = { pass: '通过', fail: '失败', unknown: '未核实', access: '权限通过 · 未试写' };
const colors = { pass: 'teal', fail: 'red', unknown: 'gray', access: 'blue' };
export function AccountCheck({ latest }: { latest?: LatestCheck }) {
  if (!latest)
    return (
      <Text mb="sm" size="xs" c="dimmed">
        尚无检查结果，请在开发机运行 labherd init
      </Text>
    );
  const { check, checked_at } = latest;
  const items = [
    [check.local ? '本机账号' : 'SSH 免密', check.connection],
    ['GPU 身份', check.gpu],
    ['Docker', check.docker],
    ['rsync', check.rsync],
  ] as const;
  return (
    <Stack gap={6} mb="sm">
      <Text size="xs" c="dimmed">
        最近检查 · {new Date(checked_at).toLocaleString()}
      </Text>
      <Group gap={5}>
        {items.map(([name, status]) => (
          <Badge key={name} size="sm" tt="none" variant="light" color={colors[status]}>
            {name} {labels[status]}
          </Badge>
        ))}
      </Group>
      {check.disks.map(({ mount, status, code }, i) => (
        <Group gap="xs" key={mount + i} justify="space-between">
          <Text size="xs" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
            {mount}
          </Text>
          <Text size="xs" c={colors[status]}>
            {status === 'pass' ? '试写通过' : (code && reasons[code]) || labels[status]}
          </Text>
        </Group>
      ))}
      {!check.disks.length && (
        <Text size="xs" c="dimmed">
          {check.connection === 'pass' ? '未选择个人目录' : '未检查磁盘'}
        </Text>
      )}
    </Stack>
  );
}
