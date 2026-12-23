import { Alert, Badge, Button, Group, Paper, Stack, Text } from '@mantine/core';
import { useEffect, useRef } from 'react';
import type { ResultTask, Operation } from '../../api/results';
import type { useResultOperations } from './useResultOperations';
import { isFinished, type Run } from '../../api/runs';
import { formatBytes } from '../../utils/format';
import { ActionHint } from './ActionHint';
import { TaskProgress } from './TaskProgress';
import classes from './RunOutput.module.css';

type Controls = ReturnType<typeof useResultOperations>;
const LABELS = {
  queued: '排队中',
  running: '执行中',
  ready: '待确认',
  done: '已完成',
  failed: '失败',
};

function operationLabel(request: ResultTask['request']) {
  const action =
    request.action === 'clean'
      ? '释放实验临时空间'
      : '取回 ' + (request.area ?? 'output') + '/' + (request.path ?? '');
  return request.version ? action : '预览 · ' + action;
}
function previewAgain(request: Operation, overwrite = false): Operation {
  return request.action === 'clean'
    ? { action: 'clean' }
    : {
        action: 'pull',
        area: request.area || 'output',
        path: request.path || '',
        ...(overwrite && { overwrite: true }),
      };
}

function Progress({ task }: { task: ResultTask }) {
  if (task.state === 'queued' || task.state === 'running')
    return (
      <TaskProgress
        queued={task.state === 'queued'}
        progress={task.progress}
        isRunCleanup={task.request.action === 'clean'}
      />
    );
  return (
    <Text size="sm" c={task.state === 'failed' ? 'red' : 'dimmed'}>
      {task.error || task.result?.message}
    </Text>
  );
}
interface Props {
  controls: Controls;
  run: Run;
  available: boolean;
}
export function ResultConfirmation({
  controls,
  run,
  available,
  showLast,
}: Props & { showLast: boolean }) {
  const { current: task, last, error, busy, submit, setSelected, tasks } = controls;
  const preview = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!task?.id) return;
    preview.current?.focus({ preventScroll: true });
    preview.current?.scrollIntoView?.({ block: 'nearest' });
  }, [task?.id, task?.state]);
  const result = task?.result;
  const request = task?.request;
  const canConfirm =
    !!task &&
    task.state === 'ready' &&
    !!result?.version &&
    available &&
    !tasks.isError &&
    !controls.unavailable;
  const clean = request?.action === 'clean';
  const blocked = !!result?.conflicts && request?.action === 'pull' && !request.overwrite;
  return (
    <>
      {error && <Alert color="red">{error}</Alert>}
      {tasks.isError && (
        <Alert color="orange">
          任务状态未能刷新。
          <Button variant="subtle" size="xs" onClick={() => void tasks.refetch()}>
            重试
          </Button>
        </Alert>
      )}
      {task && request ? (
        <Paper
          withBorder
          p="sm"
          className={classes.wrap}
          ref={preview}
          tabIndex={-1}
          aria-label="操作预览"
        >
          <Stack gap={6}>
            <Group justify="space-between">
              <Text size="sm" fw={600}>
                {operationLabel(request)} · {LABELS[task.state]}
              </Text>
              <Button
                size="compact-xs"
                variant="subtle"
                disabled={busy}
                onClick={() => setSelected(undefined)}
              >
                收起
              </Button>
            </Group>
            <Text size="xs" c="dimmed">
              目标机 {run.work.target.node_id} · #{run.id.slice(0, 8)}
            </Text>
            {task.state === 'ready' && result && (
              <>
                <Text size="sm">
                  {clean ? '预计释放' : '预计取回'} {formatBytes(result.bytes ?? 0)} ·{' '}
                  {result.files ?? 0} 个文件
                </Text>
                <Text size="xs" c="dimmed">
                  清单版本 {result.version?.slice(0, 12)} · 任务 #{task.id.slice(0, 8)}
                </Text>
                {result.destination && (
                  <Text ff="monospace" size="xs">
                    {clean ? '目标机' : '开发机'} · {result.destination}
                  </Text>
                )}
                <Text size="sm">
                  {clean
                    ? '永久移除本次实验的已退出容器、工作副本和临时目录，含程序在其中另存的文件。保留实验记录、日志、输出目录、源文件及共享快照。'
                    : '复制到开发机并校验，保留目标服务器上的文件。训练过程会继续，文件变化时需重新预览。'}
                </Text>
                {!!result.conflicts && (
                  <Alert color="orange">
                    开发机有 {result.conflicts} 个同名冲突。
                    {blocked ? '需要重新预览才能覆盖。' : '确认后将替换与本次清单冲突的文件。'}
                  </Alert>
                )}
              </>
            )}
            <Progress task={task} />
            {task.state === 'ready' && (
              <Group justify="flex-end" gap={6}>
                <Button
                  size="xs"
                  disabled={busy}
                  variant="default"
                  onClick={() => setSelected(undefined)}
                >
                  暂不执行
                </Button>
                {blocked ? (
                  <Button
                    size="xs"
                    color="orange"
                    disabled={!canConfirm}
                    onClick={() => void submit(previewAgain(request, true))}
                  >
                    重新预览覆盖范围
                  </Button>
                ) : (
                  <Button
                    size="xs"
                    color={clean ? 'red' : request.overwrite ? 'orange' : 'blue'}
                    loading={busy}
                    disabled={!canConfirm || (clean && !isFinished(run))}
                    onClick={() => void submit(task.id)}
                  >
                    {clean
                      ? '确认清理临时空间'
                      : request.overwrite
                        ? '确认覆盖并取回'
                        : '确认取回开发机'}
                  </Button>
                )}
              </Group>
            )}
            {task.state === 'failed' && (
              <Button
                size="xs"
                variant="light"
                disabled={!available || controls.unavailable}
                onClick={() => void submit(previewAgain(request))}
              >
                重新预览
              </Button>
            )}
          </Stack>
        </Paper>
      ) : (
        showLast &&
        last &&
        last.state !== 'ready' && (
          <Paper withBorder p="xs">
            <Text size="sm" fw={600}>
              {operationLabel(last.request)} · {LABELS[last.state]}
            </Text>
            <Progress task={last} />
          </Paper>
        )
      )}
    </>
  );
}

export function ResultOperations({ controls, run, available }: Props) {
  const { entries, tasks, busy, submit, setSelected } = controls;
  return (
    <Stack gap="sm">
      <Group justify="space-between">
        <Text size="sm" fw={600}>
          取回与清理记录
        </Text>
        <Group gap={4}>
          <Button size="xs" variant="subtle" onClick={() => void tasks.refetch()}>
            刷新任务
          </Button>
          {isFinished(run) && (
            <ActionHint text="检查本次实验的工作副本、临时目录与已退出容器。核对空间后再确认删除，日志、检查点和共享资源保留。">
              <Button
                size="xs"
                color="orange"
                variant="light"
                disabled={!available || controls.unavailable}
                onClick={() => void submit({ action: 'clean' })}
              >
                预览可释放空间
              </Button>
            </ActionHint>
          )}
        </Group>
      </Group>
      <Text c="dimmed" size="xs">
        关闭窗口后已确认的任务继续。取回失败不影响训练结果，重新预览可重试。
      </Text>
      {!entries.length && !tasks.isPending && !tasks.isError && <Text size="sm">暂无操作记录</Text>}
      {entries
        .filter((task) => task.id !== controls.current?.id)
        .map((task) => (
          <Paper key={task.id} p="sm" withBorder className={classes.wrap}>
            <Stack gap={6}>
              <Group gap="xs">
                <Badge
                  color={task.state === 'failed' ? 'red' : task.state === 'done' ? 'teal' : 'blue'}
                  variant="light"
                >
                  {LABELS[task.state]}
                </Badge>
                <Text size="sm" fw={500}>
                  {operationLabel(task.request)}
                </Text>
                <Text size="xs" c="dimmed">
                  #{task.id.slice(0, 8)} · {new Date(task.updated_at).toLocaleString('zh-CN')}
                </Text>
                {task.state === 'ready' && (
                  <Button
                    ml="auto"
                    size="compact-xs"
                    variant="light"
                    disabled={busy}
                    onClick={() => setSelected(task)}
                  >
                    核对预览
                  </Button>
                )}
                {task.state === 'failed' && (
                  <Button
                    ml="auto"
                    size="compact-xs"
                    variant="light"
                    disabled={controls.unavailable || !available}
                    onClick={() => void submit(previewAgain(task.request))}
                  >
                    重试预览
                  </Button>
                )}
              </Group>
              {task.result?.destination && (
                <Text size="xs" ff="monospace">
                  {task.result.destination}
                </Text>
              )}
              <Progress task={task} />
            </Stack>
          </Paper>
        ))}
    </Stack>
  );
}
