import { Box, Badge, Group, Loader, Paper, Progress, Stack, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { ApiError } from '../../api/client';
import {
  JOB_STATES,
  fetchPreparations,
  type Job,
  type TransferProgress,
} from '../../api/preparations';
import { actions, kinds } from '../../api/storage';
import { formatBytes, formatRate, formatSeconds } from '../../utils/format';
import classes from './ProjectsPage.module.css';

const LABELS = {
  ...actions,
  scan: '盘点存储',
  check: '节点检查',
  preview: '同步预览',
  sync: '代码同步',
};
const STAGES = {
  inspect: '检查来源与目标',
  transfer: '传输文件',
  resume: '核对已接收的分块',
  receive: '目标机接收中',
  received: '目标机已收齐，等待校验和落盘',
  persist: '正在写入所选磁盘',
  memory: '已校验内存副本，可供训练读取',
  reuse: '复用已校验的内容',
  publish: '发布磁盘副本',
  verify: '校验目标文件',
  clean: '清理托管副本',
  scan: '盘点已授权位置',
  freeze: '固定源码版本',
  building: '构建与验证算子',
  starting: '启动训练容器',
};

export function TaskProgress({
  progress: p,
  queued,
  isRunCleanup,
  isStopped,
}: {
  progress?: TransferProgress;
  queued?: boolean;
  isRunCleanup?: boolean;
  isStopped?: boolean;
}) {
  const isTransferring = p?.stage === 'transfer' || p?.stage === 'receive';
  const bytesPerSecond =
    !isStopped && !queued && (isTransferring || p?.stage === 'persist')
      ? p.bytes_per_second
      : undefined;
  const ratio =
    !queued && (isTransferring || p?.stage === 'persist') && (p.total_bytes || p.total_files)
      ? Math.floor(100 * (p.total_bytes ? p.bytes / p.total_bytes : p.files / p.total_files))
      : null;
  const phase = queued
    ? '等待 Runner 领取'
    : !p
      ? 'Runner 正在执行'
      : isRunCleanup && p.stage === 'clean'
        ? '清理本次实验临时空间'
        : (STAGES[p.stage] ?? 'Runner 正在执行');
  return (
    <Stack gap={6} role="status">
      <Group gap="xs" justify="space-between">
        <Group gap={6}>
          {ratio === null && !isStopped && <Loader size={13} />}
          <Text size="sm">
            {isStopped && '上次进度 · '}
            {phase}
            {ratio !== null && ' · ' + ratio + '%'}
          </Text>
        </Group>
        {p && (!!p.total_bytes || !!p.total_files) && (
          <Text size="xs" c="dimmed" ff="monospace">
            {!!p.total_bytes && formatBytes(p.bytes) + ' / ' + formatBytes(p.total_bytes)}
            {!!p.total_bytes && !!p.total_files && ' · '}
            {!!p.total_files && p.files + ' / ' + p.total_files + ' 个文件'}
          </Text>
        )}
      </Group>
      {ratio !== null && <Progress aria-label="文件传输进度" value={ratio} size={6} />}
      {(bytesPerSecond != null || !!p?.reused_bytes) && (
        <Group gap="sm">
          {bytesPerSecond != null && <Text size="xs">{formatRate(bytesPerSecond)}</Text>}
          {!!p?.reused_bytes && (
            <Text size="xs" c="teal">
              已复用 {formatBytes(p.reused_bytes)}
            </Text>
          )}
          {p && bytesPerSecond != null && bytesPerSecond > 0 && p.total_bytes > p.bytes && (
            <Text size="xs" c="dimmed">
              预计 {formatSeconds(Math.ceil((p.total_bytes - p.bytes) / bytesPerSecond))}
              {p.stage === 'persist' ? '后写入完成' : '后传完'}
            </Text>
          )}
        </Group>
      )}
    </Stack>
  );
}

export function TaskCard({
  job,
  children,
  isStale,
}: {
  job: Job;
  children?: ReactNode;
  isStale?: boolean;
}) {
  const { request: r, state, result } = job;
  const progress = job.progress ?? result?.progress;
  const from = r.storage_work?.from;
  const subject = from ? kinds[from.kind] + ' · ' + from.name : r.project_name;
  const destination = [r.target?.node_id, r.selected || r.target?.storage]
    .filter(Boolean)
    .join(' ');
  const route = [from ? from.node_id + ' ' + from.mount : r.source_path, destination]
    .filter(Boolean)
    .join(' → ');
  const failed = state === 'failed' || (r.action === 'check' && result?.status === 'fail');
  const color = failed
    ? 'red'
    : state === 'done'
      ? 'teal'
      : state === 'paused' || job.control
        ? 'orange'
        : state === 'canceled'
          ? 'gray'
          : 'blue';
  const control =
    job.control === 'pause' ? '等待暂停' : job.control === 'cancel' ? '等待取消' : undefined;
  return (
    <Paper withBorder px="md" py="sm" radius="md" className={classes.wrap}>
      <Stack gap={6}>
        <Group gap="xs">
          <Badge variant="light" color={color}>
            {control ?? (failed ? '失败' : JOB_STATES[state])}
          </Badge>
          <Text size="sm" fw={600}>
            {LABELS[r.action]}
            {subject && ' · ' + subject}
          </Text>
          <Text size="xs" c="dimmed">
            {route}
          </Text>
          <Text size="xs" c="dimmed" ml="auto">
            {new Date(job.created_at).toLocaleString('zh-CN')}
          </Text>
        </Group>
        {!isStale && (state === 'queued' || state === 'running') ? (
          <TaskProgress progress={progress} queued={state === 'queued'} />
        ) : progress && (isStale || state === 'paused' || state === 'failed') ? (
          <TaskProgress isStopped progress={progress} />
        ) : null}
        {result?.message && (
          <Text size="sm" c={failed ? 'red' : 'dimmed'}>
            {result.message}
          </Text>
        )}
        {children}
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
        return await fetchPreparations(userID, signal, 'latest');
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
