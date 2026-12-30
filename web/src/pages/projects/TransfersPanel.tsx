import { Alert, Button, Group, Modal, Paper, Skeleton, Stack, Text, Title } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError } from '../../api/client';
import {
  controlTransfer,
  fetchPreparations,
  type Job,
  type Overview,
  type TransferAction,
} from '../../api/preparations';
import { workspaceError } from '../../api/workspace';
import { actions, kinds } from '../../api/storage';
import type { RunsQuery } from '../../api/useRuns';
import { ActionHint } from './ActionHint';
import { RunActivity, RunStatus } from './RunDetails';
import type { RunDialogSelection } from './RunDialog';
import { TaskCard } from './TaskProgress';
import { TransferCacheSummary } from './TransferCacheField';
import classes from './ProjectsPage.module.css';

const CONTROLS = {
  pause: {
    label: '暂停',
    hint: '暂停本次传输，保留已接收的分块。等 Runner 确认后再恢复。',
  },
  resume: {
    label: '恢复',
    hint: '重新核对来源版本和目标磁盘，复用有效内容并补传缺失的分块。',
  },
  cancel: {
    label: '取消传输',
    hint: '停止本次任务并清理尚未发布的暂存文件，保留原件和已发布的副本。取消后不能恢复此任务。',
  },
};

function controlLabel(job: Job, action: TransferAction) {
  return job.cleanup ? '重试清理' : CONTROLS[action].label;
}

function controlHint(job: Job, action: TransferAction) {
  if (job.cleanup) return '仅重试清理本次传输未发布的暂存文件，保留原件和已发布的副本。';
  if (action === 'resume' && job.request.action === 'move') {
    return CONTROLS.resume.hint + '目标校验成功后会清理选中的来源副本。';
  }
  return CONTROLS[action].hint;
}

function isActive(job: Job) {
  return job.state === 'queued' || job.state === 'running' || !!job.control;
}

function isFinalizing(job: Job) {
  return (
    job.state === 'running' &&
    (job.request.action === 'copy' || job.request.action === 'move') &&
    !!job.resumable &&
    !job.control &&
    ['received', 'verify', 'memory', 'persist', 'publish', 'clean', 'scan'].includes(
      job.progress?.stage ?? '',
    )
  );
}

function availableActions(job: Job): TransferAction[] {
  if (!job.resumable || job.control || job.request.action === 'sync') return [];
  if (job.cleanup) return job.state === 'failed' ? ['cancel'] : [];
  if (isActive(job)) return ['pause', 'cancel'];
  if (job.state === 'paused' || job.state === 'failed') return ['resume', 'cancel'];
  return [];
}

function TransferDetails({ job }: { job: Job }) {
  const { target, storage_work, source_path, action } = job.request;
  const from = storage_work?.from;
  return (
    <Stack gap={4} className={classes.wrap}>
      {from && (action === 'copy' || action === 'move') && (
        <Text size="sm" fw={600}>
          {actions[action]} · {kinds[from.kind]} · {from.name}
        </Text>
      )}
      <Text size="xs" ff="monospace">
        {job.id}
      </Text>
      <Text size="sm">
        来源 · {from ? from.node_id + ' · ' + (from.path || from.mount) : source_path || '开发机'}
      </Text>
      <Text size="sm">
        目标 · {target.node_id} · {job.request.selected || target.storage}
      </Text>
      {action !== 'sync' && <TransferCacheSummary cache={target.cache ?? ''} />}
    </Stack>
  );
}

type Selection = { job: Job; action: TransferAction };

export function TransfersPanel({
  userID,
  runs,
  selectedID,
  onReset,
  onOpen,
  onError,
}: {
  userID: string;
  runs: RunsQuery;
  selectedID?: string;
  onReset: () => void;
  onOpen: (selection: RunDialogSelection) => void;
  onError: (error: unknown) => void;
}) {
  const [selection, setSelection] = useState<Selection | null>(null);
  const [isPending, setPending] = useState(false);
  const [error, setError] = useState('');
  const client = useQueryClient();
  const queryKey = ['preparations', userID, 'transfers'];
  const query = useQuery({
    queryKey,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      try {
        return await fetchPreparations(userID, signal, 'transfers');
      } catch (e) {
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) onError(e);
        throw e;
      }
    },
    refetchInterval: (q) => (q.state.data?.jobs.some(isActive) || q.state.error ? 2500 : 15000),
  });
  if (query.isPending) return <Skeleton height={150} />;
  const runner = query.data?.runner;
  // Older Controllers return unfiltered preparation history.
  const transfers = (query.data?.jobs ?? []).filter((job) =>
    ['copy', 'move', 'sync'].includes(job.request.action),
  );
  const jobs = selectedID ? transfers.filter((job) => job.id === selectedID) : transfers;
  const hasActiveTransfer = transfers.some(isActive);
  const active = jobs.filter(isActive);
  const paused = jobs.filter((job) => availableActions(job).includes('resume'));
  const cleanup = jobs.filter((job) => job.cleanup && job.state === 'failed' && !job.control);
  const recent = jobs.filter((job) => !isActive(job) && !availableActions(job).length);
  const preparing = selectedID
    ? []
    : (runs.data?.runs.filter((run) => ['inspecting', 'preparing'].includes(run.state)) ?? []);
  function canControl(job: Job, action: TransferAction) {
    return (
      !query.isError &&
      !isFinalizing(job) &&
      (!hasActiveTransfer || isActive(job)) &&
      (isActive(job) || !runner || !!runner.transfers) &&
      (action !== 'resume' || !!runner?.transfers)
    );
  }
  const current = jobs.find((job) => job.id === selection?.job.id);
  const canConfirm =
    selection &&
    current &&
    selection.job.attempt === current.attempt &&
    selection.job.state === current.state &&
    !!selection.job.cleanup === !!current.cleanup &&
    availableActions(current).includes(selection.action) &&
    canControl(current, selection.action);

  async function handleConfirm() {
    if (!selection || !canConfirm || isPending) return;
    setPending(true);
    setError('');
    try {
      const result = await controlTransfer(userID, selection.job, selection.action);
      // A previously started GET must not undo an acknowledged operation.
      void client.cancelQueries({ queryKey, exact: true });
      client.setQueryData<Overview>(
        queryKey,
        (view) =>
          view && {
            ...view,
            jobs: view.jobs.map((job) => (job.id === result.id ? result : job)),
          },
      );
      setSelection(null);
    } catch (e) {
      onError(e);
      setError(
        e instanceof ApiError
          ? workspaceError(e)
          : '未收到操作回执，正在刷新。请核对任务状态后再操作。',
      );
      setSelection(null);
    } finally {
      setPending(false);
      void query.refetch();
    }
  }

  return (
    <Stack gap="md">
      <Group justify="space-between" gap="xs">
        <Group gap="xs">
          <Title order={3} size="md">
            文件传输
          </Title>
          <Text size="sm" c="dimmed">
            进行中 {active.length + preparing.length} · 可恢复 {paused.length}
          </Text>
        </Group>
        <Button
          size="xs"
          variant="default"
          disabled={isPending}
          loading={query.isFetching}
          onClick={() => {
            void query.refetch();
            void runs.refetch();
          }}
        >
          刷新
        </Button>
      </Group>
      <Text size="sm" c="dimmed">
        进度包含已复用的内容，速度只计算本次传输。目标机收齐后还需校验和落盘，移动任务在目标副本发布后才清理来源副本。
      </Text>
      {selectedID && (
        <Group gap="xs">
          <Text size="sm">查看任务 · #{selectedID.slice(0, 8)}</Text>
          <Button size="xs" variant="light" onClick={onReset}>
            显示全部传输
          </Button>
        </Group>
      )}
      {error && <Alert color="red">{error}</Alert>}
      {query.isError ? (
        <Alert color="orange">
          {jobs.length > 0 ? '未能刷新，以下为上次记录。' : '传输状态待核实。'}
          暂不能操作。{workspaceError(query.error)}
        </Alert>
      ) : (
        !runner?.transfers && (
          <Alert color="orange">
            {runner ? '当前 Runner 不支持断点续传和内存接收。' : '个人 Runner 离线。'}
            恢复任务和处理清理请求需要支持传输管理的 Runner 在线。
          </Alert>
        )
      )}
      {!selectedID && runs.isError && <Alert color="orange">暂时无法刷新实验准备进度。</Alert>}
      {hasActiveTransfer && !!(paused.length + cleanup.length) && (
        <Text size="sm" c="dimmed">
          当前传输结束或暂停后，才能恢复或清理其他任务。
        </Text>
      )}
      {selectedID && !jobs.length && !query.isError && (
        <Text size="sm" c="dimmed">
          此任务已不在最近的传输记录中。
        </Text>
      )}
      {!selectedID && !jobs.length && !preparing.length && !query.isError && !runs.isError && (
        <Paper withBorder p="xl">
          <Text ta="center" fw={600}>
            暂无传输任务
          </Text>
          <Text ta="center" mt={6} size="sm" c="dimmed">
            在「存储」中复制或移动副本，或从项目卡片同步代码、运行实验。
          </Text>
        </Paper>
      )}
      {preparing.length > 0 && (
        <div className={classes.storageCards}>
          {preparing.map((run) => (
            <Paper withBorder p="md" radius="md" key={run.id} className={classes.card}>
              <Stack gap="xs">
                <Group gap="xs">
                  <RunStatus run={run} />
                  <Text size="sm" fw={600}>
                    实验准备 · {run.work.project_name} · #{run.id.slice(0, 8)}
                  </Text>
                </Group>
                <Text size="xs" c="dimmed">
                  {run.work.source_path} → {run.work.target.node_id} {run.work.target.storage}
                </Text>
                <RunActivity run={run} />
                <Group justify="flex-end">
                  <Button
                    size="xs"
                    variant="light"
                    onClick={() =>
                      onOpen({
                        id: run.id,
                        cancel: false,
                        detail: !!runs.data?.results && run.state === 'preparing',
                      })
                    }
                  >
                    查看实验清单
                  </Button>
                </Group>
              </Stack>
            </Paper>
          ))}
        </div>
      )}
      {[
        { title: '进行中', entries: active },
        { title: '可恢复', entries: paused },
        { title: '清理失败', entries: cleanup },
        { title: '最近结束', entries: recent },
      ].map(
        ({ title, entries }) =>
          entries.length > 0 && (
            <Stack gap="xs" key={title}>
              <Text size="sm" fw={600}>
                {title}
              </Text>
              <div className={classes.storageCards}>
                {entries.map((job) => (
                  <TaskCard job={job} key={job.id} isStale={query.isError}>
                    {isFinalizing(job) && (
                      <Text size="xs" c="dimmed">
                        目标机已接管后续处理，不能再暂停或取消。
                      </Text>
                    )}
                    <Group gap="xs" justify="space-between" className={classes.footer}>
                      <details className={classes.details}>
                        <summary>任务详情 · #{job.id.slice(0, 8)}</summary>
                        <TransferDetails job={job} />
                      </details>
                      <Group gap={6}>
                        {availableActions(job).map((action) => (
                          <ActionHint key={action} text={controlHint(job, action)}>
                            <Button
                              variant={action === 'cancel' ? 'subtle' : 'light'}
                              color={action === 'cancel' ? 'red' : 'blue'}
                              size="xs"
                              disabled={isPending || !canControl(job, action)}
                              onClick={() => {
                                setError('');
                                setSelection({ job, action });
                              }}
                            >
                              {controlLabel(job, action)}
                            </Button>
                          </ActionHint>
                        ))}
                      </Group>
                    </Group>
                  </TaskCard>
                ))}
              </div>
            </Stack>
          ),
      )}
      {selection && (
        <Modal
          opened
          centered
          title={controlLabel(selection.job, selection.action)}
          onClose={() => {
            if (!isPending) setSelection(null);
          }}
        >
          <Stack>
            <TransferDetails job={selection.job} />
            <Alert color={selection.action === 'cancel' ? 'orange' : 'blue'}>
              {controlHint(selection.job, selection.action)}
              {!runner?.transfers && '需等支持传输管理的 Runner 重新连接后处理。'}
            </Alert>
            {!canConfirm && <Alert color="orange">任务状态已变化，请返回列表重新核对。</Alert>}
            <Group justify="flex-end">
              <Button variant="default" disabled={isPending} onClick={() => setSelection(null)}>
                返回
              </Button>
              <Button
                color={selection.action === 'cancel' ? 'red' : 'blue'}
                disabled={!canConfirm}
                loading={isPending}
                onClick={() => void handleConfirm()}
              >
                确认{controlLabel(selection.job, selection.action)}
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
}
