import { Box, Badge, Group, Loader, Paper, Progress, Stack, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { ApiError } from '../../api/client';
import { fetchPreparations, type Job, type TransferProgress } from '../../api/preparations';
import { actions, kinds } from '../../api/storage';
import { formatBytes } from '../../utils/format';
import classes from './ProjectsPage.module.css';

const labels = {
  ...actions,
  scan: '盘点存储',
  check: '节点检查',
  preview: '同步预览',
  sync: '代码同步',
};
const stages = {
  inspect: '检查来源与目标',
  transfer: '传输文件',
  verify: '校验目标文件',
  clean: '清理托管副本',
  scan: '盘点已授权位置',
  freeze: '固定源码版本',
  building: '构建与验证算子',
  starting: '启动训练容器',
};
const states = { queued: '排队中', running: '执行中', done: '已完成', failed: '失败' };

export function TaskProgress({
  progress: p,
  queued,
  isRunCleanup,
}: {
  progress?: TransferProgress;
  queued?: boolean;
  isRunCleanup?: boolean;
}) {
  const transferring = p?.stage === 'transfer';
  const ratio =
    transferring && (p.total_bytes || p.total_files)
      ? Math.floor(100 * (p.total_bytes ? p.bytes / p.total_bytes : p.files / p.total_files))
      : null;
  const phase = queued
    ? '等待 Runner 领取'
    : !p
      ? 'Runner 正在执行'
      : isRunCleanup && p.stage === 'clean'
        ? '清理本次实验临时空间'
        : stages[p.stage];
  return (
    <Stack gap={6} role="status">
      <Group gap="xs" justify="space-between">
        <Group gap={6}>
          {ratio === null && <Loader size={13} />}
          <Text size="sm">
            {phase}
            {ratio !== null && ' · ' + ratio + '%'}
          </Text>
        </Group>
        {p && (!!p.total_bytes || !!p.total_files) && (
          <Text size="xs" c="dimmed" ff="monospace">
            {formatBytes(p.bytes)} / {formatBytes(p.total_bytes)}
            {!!p.total_files && ' · ' + p.files + ' / ' + p.total_files + ' 个文件'}
          </Text>
        )}
      </Group>
      {ratio !== null && <Progress aria-label="文件传输进度" value={ratio} size={6} />}
    </Stack>
  );
}

export function TaskCard({ job }: { job: Job }) {
  const { request: r, state, result } = job;
  const from = r.storage_work?.from;
  const subject = from ? kinds[from.kind] + ' · ' + from.name : r.project_name;
  const destination = [r.target?.node_id, r.selected || r.target?.storage]
    .filter(Boolean)
    .join(' ');
  const route = [from && from.node_id + ' ' + from.mount, destination].filter(Boolean).join(' → ');
  const failed = state === 'failed' || (r.action === 'check' && result?.status === 'fail');
  return (
    <Paper withBorder px="md" py="sm" radius="md" className={classes.wrap}>
      <Stack gap={6}>
        <Group gap="xs">
          <Badge variant="light" color={failed ? 'red' : state === 'done' ? 'teal' : 'blue'}>
            {failed ? '失败' : states[state]}
          </Badge>
          <Text size="sm" fw={600}>
            {labels[r.action]}
            {subject && ' · ' + subject}
          </Text>
          <Text size="xs" c="dimmed">
            {route}
          </Text>
          <Text size="xs" c="dimmed" ml="auto">
            {new Date(job.created_at).toLocaleString('zh-CN')}
          </Text>
        </Group>
        {state === 'queued' || state === 'running' ? (
          <TaskProgress progress={job.progress} queued={state === 'queued'} />
        ) : (
          <Text size="sm" c={failed ? 'red' : 'dimmed'}>
            {result?.message}
          </Text>
        )}
      </Stack>
    </Paper>
  );
}

export function WorkspaceActivity({
  userID,
  onError,
}: {
  userID: string;
  onError: (e: unknown) => void;
}) {
  const query = useQuery({
    queryKey: ['preparations', userID, 'latest'],
    retry: false,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      try {
        return await fetchPreparations(userID, signal, true);
      } catch (e) {
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) onError(e);
        throw e;
      }
    },
    refetchInterval: (q) => {
      const state = q.state.data?.jobs?.[0]?.state;
      return state === 'queued' || state === 'running' ? 2500 : 15000;
    },
  });
  const job = query.data?.jobs?.[0];
  if (!job && (!query.isError || (query.error instanceof ApiError && query.error.status === 404)))
    return null;
  if (query.isError || !job)
    return (
      <Text c="orange" size="sm">
        暂时无法更新任务进度，正在重试。
      </Text>
    );
  return (
    <Box mb="md">
      <TaskCard job={job} />
    </Box>
  );
}
