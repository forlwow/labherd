import { Alert, Button, Group, Modal, Stack, Tabs, Text, Textarea, TextInput } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { workspaceGet, type ResultAccess } from '../../api/results';
import { isFinished, type Run } from '../../api/runs';
import { useNodeList } from '../../api/useNodeList';
import type { RunsQuery } from '../../api/useRuns';
import { send, workspaceError, type Project } from '../../api/workspace';
import { formatGiB, formatPercent } from '../../utils/format';
import { ActionHint } from './ActionHint';
import { ResultFiles } from './ResultFiles';
import { ResultConfirmation, ResultOperations } from './ResultOperations';
import { RunActivity, RunDetails, RunStatus, RunTarget } from './RunDetails';
import type { RunDialogSelection } from './RunDialog';
import { RunOutput } from './RunOutput';
import { useResultOperations } from './useResultOperations';
import type { OutputWindow } from './terminal';
import classes from './RunOutput.module.css';

interface Props extends ResultAccess {
  projects: Project[];
  initialTasks?: boolean;
  query: RunsQuery;
  locked: boolean;
  onOpen: (selection: RunDialogSelection) => void;
  onClose: () => void;
}

export function RunInspector({
  userID,
  id,
  initialTasks,
  onError,
  projects,
  query,
  locked,
  onOpen,
  onClose,
}: Props) {
  const access = { userID, id, onError };
  const [draft, setDraft] = useState<Draft>();
  const [tab, setTab] = useState<string | null>(initialTasks ? 'tasks' : null);
  const [source, setSource] = useState('combined.log');
  const [streams] = useState(() => new Map<string, OutputWindow>());
  const detail = useQuery({
    queryKey: ['result-run', userID, id],
    enabled: !locked,
    gcTime: 0,
    retry: false,
    queryFn: ({ signal }) => workspaceGet<Run>(access, 'runs/' + encodeURIComponent(id), signal),
    refetchInterval: (q) => (q.state.data && isFinished(q.state.data) ? 15000 : 4000),
  });
  const local = query.data?.runs.find((r) => r.id === id);
  const run = detail.data?.id === id ? detail.data : local;
  const controls = useResultOperations(access, !!run?.confirmed && !locked);
  const nodes = useNodeList();
  if (locked) return null;
  const project = projects.find((p) => p.id === run?.work.project_id && !p.archived);
  const available =
    !!query.data?.runner?.results &&
    !!query.data.runner.execution &&
    !query.isError &&
    !detail.isError;
  const target = run?.work.target;
  const node = nodes.data?.find((n) => n.node_id === target?.node_id);
  const gpu = node?.gpus.find((g) => g.uuid === target?.gpu_uuid);
  const live =
    !nodes.isError && !nodes.isStale && node?.sample_status === 'fresh' && node.status === 'online';
  const panel =
    tab ??
    (run?.started_at || run?.state === 'running'
      ? 'output'
      : run?.confirmed && run.state === 'failed'
        ? 'files'
        : 'config');
  return (
    <Modal
      opened
      size="56rem"
      closeOnClickOutside={false}
      onClose={onClose}
      closeButtonProps={{ 'aria-label': '关闭实验详情' }}
      title={
        <Text fw={650} span className={classes.wrap}>
          {run?.name || run?.work.project_name || '实验详情'} · #{id.slice(0, 8)}
        </Text>
      }
    >
      <Stack gap="sm" className={classes.wrap}>
        {detail.isError && (
          <Alert color="orange">
            {workspaceError(detail.error)} {run && '显示上次记录。'}{' '}
            <Button size="xs" variant="subtle" onClick={() => void detail.refetch()}>
              重试
            </Button>
          </Alert>
        )}
        {!run && detail.isPending && <Text role="status">正在读取实验…</Text>}
        {run && (
          <>
            <Group justify="space-between" gap="xs" className={classes.controls}>
              <Group gap="xs">
                <RunStatus run={run} />
                <RunTarget run={run} nodes={nodes.data} />
              </Group>
              <Group gap="xs">
                {run.confirmed && project && (
                  <ActionHint text="沿用实际参数和目标，使用当前源码与输入重新预览。确认后生成独立实验，原实验不会停止或覆盖。">
                    <Button
                      size="xs"
                      variant="light"
                      disabled={detail.isError || query.isError}
                      onClick={() => onOpen({ project, previous: run })}
                    >
                      复制参数重跑
                    </Button>
                  </ActionHint>
                )}
                {run.confirmed && !isFinished(run) && !run.cancel_requested && (
                  <Button
                    size="xs"
                    color="red"
                    variant="subtle"
                    disabled={detail.isError || query.isError}
                    onClick={() => onOpen({ id, cancel: true })}
                  >
                    取消实验
                  </Button>
                )}
              </Group>
            </Group>
            <RunActivity run={run} />
            {run.diagnosis?.evidence && (
              <Alert color={run.state === 'failed' ? 'red' : 'orange'} title="异常上下文">
                <Text size="sm" ff="monospace" style={{ whiteSpace: 'pre-wrap' }}>
                  {run.diagnosis.evidence}
                </Text>
              </Alert>
            )}
            {run.confirmed && !isFinished(run) && (
              <Text size="xs" c="dimmed">
                {live && gpu
                  ? [
                      '当前整卡利用率 ' + formatPercent(gpu.utilization_ratio),
                      '显存 ' +
                        (gpu.memory_used_bytes == null ? '—' : formatGiB(gpu.memory_used_bytes)) +
                        ' / ' +
                        formatGiB(gpu.memory_total_bytes) +
                        ' GB',
                      gpu.temperature_celsius != null && gpu.temperature_celsius + '°C',
                      gpu.power_watts != null && gpu.power_watts + ' W',
                    ]
                      .filter(Boolean)
                      .join(' · ')
                  : '当前整卡采样不可用'}
              </Text>
            )}
            {run.confirmed && !available && (
              <Alert color="orange">
                暂时无法访问远端结果，请检查新版个人 Runner 是否在线并获得授权。
              </Alert>
            )}
            {run.confirmed && (
              <ResultConfirmation
                controls={controls}
                run={run}
                available={available}
                showLast={panel !== 'tasks'}
              />
            )}
            <Tabs value={panel} onChange={setTab} keepMounted={false}>
              <Tabs.List mb="sm" className={classes.nav}>
                {run.confirmed && (
                  <>
                    <Tabs.Tab value="output">实时输出</Tabs.Tab>
                    <Tabs.Tab value="files">文件</Tabs.Tab>
                    <Tabs.Tab value="tasks">取回与清理</Tabs.Tab>
                  </>
                )}
                <Tabs.Tab value="config">运行配置</Tabs.Tab>
                <Tabs.Tab value="edit">名称与备注</Tabs.Tab>
              </Tabs.List>
              {run.confirmed && (
                <>
                  <Tabs.Panel value="output">
                    {available && (
                      <RunOutput
                        access={access}
                        streams={streams}
                        finished={isFinished(run)}
                        source={source}
                        onSource={setSource}
                      />
                    )}
                  </Tabs.Panel>
                  <Tabs.Panel value="files">
                    {available && (
                      <ResultFiles
                        access={access}
                        finished={isFinished(run)}
                        initialArea={!run.started_at && run.state === 'failed' ? 'logs' : 'output'}
                        busy={controls.unavailable}
                        streams={streams}
                        onPreview={(request) => void controls.submit(request)}
                      />
                    )}
                  </Tabs.Panel>
                  <Tabs.Panel value="tasks">
                    <ResultOperations controls={controls} run={run} available={available} />
                  </Tabs.Panel>
                </>
              )}
              <Tabs.Panel value="config">
                <RunDetails run={run} />
              </Tabs.Panel>
              <Tabs.Panel value="edit" keepMounted>
                <EditRun
                  access={access}
                  run={run}
                  query={query}
                  draft={draft}
                  setDraft={setDraft}
                />
              </Tabs.Panel>
            </Tabs>
          </>
        )}
      </Stack>
    </Modal>
  );
}

type Draft = { name?: string; note?: string };
function EditRun({
  access,
  run,
  query,
  draft,
  setDraft,
}: {
  access: ResultAccess;
  run: Run;
  query: RunsQuery;
  draft?: Draft;
  setDraft: (value?: Draft) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const client = useQueryClient();
  async function save() {
    if (busy || !draft) return;
    setBusy(true);
    setError('');
    try {
      const updated = await send<Run>(
        'runs/' + encodeURIComponent(access.id) + '/edit',
        'POST',
        draft,
        access.userID,
      );
      const queryKey = ['result-run', access.userID, access.id];
      await client.cancelQueries({ queryKey });
      client.setQueryData(queryKey, updated);
      if (query.data?.runs.some((r) => r.id === updated.id)) query.remember(updated);
      void client.invalidateQueries({ queryKey: ['run-history', access.userID] });
      setDraft(undefined);
    } catch (e) {
      access.onError(e);
      setError(workspaceError(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Stack gap="sm">
      <TextInput
        label="实验名称"
        maxLength={80}
        value={draft?.name ?? run.name ?? ''}
        disabled={busy}
        onChange={(e) => setDraft({ ...draft, name: e.currentTarget.value })}
      />
      <Textarea
        label="实验备注"
        maxLength={1024}
        rows={5}
        value={draft?.note ?? run.note ?? ''}
        disabled={busy}
        onChange={(e) => setDraft({ ...draft, note: e.currentTarget.value })}
      />
      {error && <Alert color="red">{error}</Alert>}
      <Group justify="flex-end">
        <Button
          size="xs"
          variant="default"
          disabled={!draft || busy}
          onClick={() => {
            setDraft(undefined);
            setError('');
          }}
        >
          放弃修改
        </Button>
        <Button size="xs" disabled={!draft} loading={busy} onClick={() => void save()}>
          保存名称与备注
        </Button>
      </Group>
    </Stack>
  );
}
