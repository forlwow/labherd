import { Alert, Badge, Button, Group, Paper, Skeleton, Stack, Text, Title } from '@mantine/core';
import { isFinished, isPreview } from '../../api/runs';
import { useNodeList } from '../../api/useNodeList';
import type { RunsQuery } from '../../api/useRuns';
import { RunHistory } from './RunHistory';
import { workspaceError, type Project } from '../../api/workspace';
import { ActionHint } from './ActionHint';
import { RunActivity, RunStatus, RunTarget } from './RunDetails';
import type { RunDialogSelection } from './RunDialog';
import classes from './ProjectsPage.module.css';

interface Props {
  query: RunsQuery;
  projects: Project[];
  userID: string;
  initialProject?: string;
  onHistory: (project?: string) => void;
  onError: (error: unknown) => void;
  onOpen: (dialog: RunDialogSelection) => void;
}

export function RunsPanel({ query, onOpen, onHistory, initialProject, ...history }: Props) {
  const showHistory = initialProject != null;
  const nodes = useNodeList();
  if (query.isPending) return <Skeleton height={100} />;
  if (query.data === null) return <Alert>当前 Controller 不支持实验，请先核对版本。</Alert>;
  const { runner, runs = [] } = query.data ?? {};
  const active = runs.filter((run) => !isFinished(run) && !isPreview(run));
  const previews = runs.filter(isPreview);
  const results = query.data?.results;
  const previous = runs.filter((run) => isFinished(run) && (!results || run.confirmed));
  const oldPreviews = results ? runs.filter((run) => isFinished(run) && !run.confirmed) : [];
  return (
    <Stack gap="md">
      <Group justify="space-between" gap="xs">
        <Group gap="xs">
          <Title order={3} size="md">
            我的实验
          </Title>
          <Text size="sm" c="dimmed">
            进行中 {active.length} · 预览 {previews.length}
          </Text>
        </Group>
        {results && (
          <Button size="xs" variant="light" onClick={() => onHistory(showHistory ? undefined : '')}>
            {showHistory ? '返回最近实验' : '全部历史与筛选'}
          </Button>
        )}
        <Badge
          tt="none"
          color={query.isError ? 'orange' : runner?.execution ? 'teal' : 'gray'}
          variant="light"
        >
          {query.isError
            ? '状态待核实'
            : !runner
              ? '个人 Runner 离线'
              : runner.execution
                ? runner.name + ' · 已授权执行'
                : 'Runner 仅准备文件'}
        </Badge>
      </Group>
      {query.isError ? (
        <Alert color="orange" title={runs.length ? '未能刷新实验，以下为上次记录' : '未能读取实验'}>
          {workspaceError(query.error)}
          <Button size="xs" variant="subtle" onClick={() => void query.refetch()}>
            重试
          </Button>
        </Alert>
      ) : (
        !runner?.execution && (
          <Alert color="orange">
            请在开发机启用 <code>labherd runner --execute --source 项目绝对路径</code>。
            {active.length > 0 && '远端训练可能仍在运行，重连后再核实。'}
          </Alert>
        )
      )}
      {showHistory && results ? (
        <RunHistory {...history} initialProject={initialProject} onOpen={onOpen} />
      ) : (
        <>
          {!runs.length && !query.isError && (
            <Paper withBorder p="xl">
              <Text ta="center" fw={600}>
                暂无实验
              </Text>
              <Text ta="center" mt={6} size="sm" c="dimmed">
                在项目卡片点击「运行实验」，选定显卡与磁盘后预览。
              </Text>
            </Paper>
          )}
          {[
            { label: '进行中', entries: active },
            { label: '运行前预览', entries: previews },
            { label: '最近结束', entries: previous },
            { label: '未启动的预览记录', entries: oldPreviews },
          ].map(({ label, entries }) =>
            !entries.length ? null : (
              <Stack gap="xs" key={label}>
                <Text size="sm" fw={600}>
                  {label}
                </Text>
                <div className={classes.storageCards}>
                  {entries.map((run) => (
                    <Paper
                      component="article"
                      withBorder
                      radius="md"
                      p="md"
                      key={run.id}
                      className={classes.card}
                    >
                      <Stack gap="xs">
                        <Group gap="xs">
                          <Title order={4} size="md">
                            {run.work.project_name} · {run.name && run.name + ' · '}#
                            {run.id.slice(0, 8)}
                          </Title>
                          <RunStatus run={run} />
                        </Group>
                        <RunTarget run={run} nodes={nodes.data} />
                        <Text size="xs" ff="monospace" c="dimmed">
                          {run.work.target.storage}
                        </Text>
                        <RunActivity run={run} />
                        <Group gap={6} justify="space-between" className={classes.footer}>
                          <ActionHint
                            text={
                              run.confirmed
                                ? '查看训练状态和输出。可按需浏览文件，预览后取回开发机。'
                                : '查看实验编号、本次命令、挂载、版本和独立输出目录。'
                            }
                          >
                            <Button
                              variant={run.state === 'ready' ? 'filled' : 'light'}
                              size="xs"
                              onClick={() =>
                                onOpen({
                                  id: run.id,
                                  cancel: false,
                                  detail: !!results && !isPreview(run),
                                })
                              }
                            >
                              {run.state === 'ready' ? '核对预览' : '实验详情'}
                            </Button>
                          </ActionHint>
                          {!isFinished(run) && !run.cancel_requested && (
                            <ActionHint text="只取消本次实验，保留已写入的结果和完整副本。下一步核对编号。">
                              <Button
                                size="xs"
                                variant="subtle"
                                color="red"
                                disabled={query.isError}
                                onClick={() =>
                                  onOpen({ id: run.id, cancel: true, previewOnly: isPreview(run) })
                                }
                              >
                                {isPreview(run) ? '取消预览' : '取消实验'}
                              </Button>
                            </ActionHint>
                          )}
                        </Group>
                      </Stack>
                    </Paper>
                  ))}
                </div>
              </Stack>
            ),
          )}
        </>
      )}
    </Stack>
  );
}
