import {
  Alert,
  Badge,
  Button,
  Divider,
  Group,
  Modal,
  Paper,
  Skeleton,
  Stack,
  Text,
} from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import {
  fetchPreparations,
  saveTarget,
  submitPreparation,
  type Target,
  type Job,
  type Action,
} from '../../api/preparations';
import { useNodeList } from '../../api/useNodeList';
import { workspaceError, type Project } from '../../api/workspace';
import { formatBytes } from '../../utils/format';
import { TargetFields } from './TargetFields';
import { EXTRAS, targetChoices } from './targetChoices';
import { ActionHint } from './ActionHint';
import { TaskCard } from './TaskProgress';
import classes from './PreparationDialog.module.css';

const LABELS = {
  check: '节点检查',
  preview: '同步预览',
  sync: '代码同步',
  scan: '盘点',
  copy: '复制',
  move: '移动',
  clean: '清理',
};
const STATES = { queued: '排队中', running: '执行中', done: '已完成', failed: '失败' };

function sameTarget(a: Target, b: Target) {
  return (
    a.node_id === b.node_id &&
    a.gpu_uuid === b.gpu_uuid &&
    a.storage === b.storage &&
    EXTRAS.every((key) => (a.paths?.[key] ?? '') === (b.paths?.[key] ?? ''))
  );
}

type Props = {
  userID: string;
  project: Project;
  locked: boolean;
  onSave: (p: Project) => void;
  onError: (e: unknown) => void;
  onClose: () => void;
};

export function PreparationDialog({ project: p, userID, locked, onSave, onError, onClose }: Props) {
  const [selection, setSelection] = useState<{ revision: number; target: Target } | null>(null);
  const target: Target =
    selection?.revision === p.revision
      ? selection.target
      : (p.target ?? { node_id: '', gpu_uuid: '', storage: '' });
  const [busy, setBusy] = useState(false);
  const [savedRevision, setSavedRevision] = useState<number | null>(null);
  const [error, setError] = useState('');
  const [confirm, setConfirm] = useState<string | null>(null);
  const nodes = useNodeList();
  const overview = useQuery({
    queryKey: ['preparations', userID],
    enabled: !locked,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      try {
        return await fetchPreparations(userID, signal);
      } catch (e) {
        onError(e);
        throw e;
      }
    },
    refetchInterval: 2500,
  });
  if (locked) return null;
  const view = overview.data;
  const runner = view?.runner;
  const options = targetChoices(target, runner?.nodes ?? [], nodes.data, nodes.isError);
  const jobs = (view?.jobs ?? []).filter((j) => j.request.project_id === p.id);
  const latest = jobs[0];
  const preview = jobs.find((j) => j.request.action === 'preview');
  const ready =
    runner?.storage_ops &&
    preview?.state === 'done' &&
    preview.confirmable &&
    preview.result?.digest &&
    preview.request.revision === p.revision &&
    preview.request.dataset_path === p.dataset_path &&
    sameTarget(preview.request.target, target);
  const pending = view?.jobs.find((j) => j.state === 'queued' || j.state === 'running');
  const disabled = options.invalid || overview.isError || busy || !!pending;
  function change(next: Target) {
    setSelection({ revision: p.revision, target: next });
    setConfirm(null);
    setSavedRevision(null);
    setError('');
  }
  async function handleAction(action: Action | 'save') {
    if (disabled) return;
    setBusy(true);
    setSavedRevision(null);
    setError('');
    try {
      if (action === 'save') {
        const saved = await saveTarget(userID, p, target);
        onSave(saved);
        setSavedRevision(saved.revision);
      } else {
        await submitPreparation(
          userID,
          p,
          target,
          action,
          action === 'sync' ? preview?.id : undefined,
        );
        setConfirm(null);
        await overview.refetch();
      }
    } catch (e) {
      setError(workspaceError(e));
      onError(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal opened onClose={onClose} size="lg" title={<Text fw={650}>同步代码 · {p.name}</Text>}>
      <Stack gap="md" className={classes.wrap}>
        <div>
          <Group justify="space-between">
            <Text size="sm" fw={600}>
              个人 Runner
            </Text>
            {overview.isPending ? (
              <Skeleton w={90} h={20} />
            ) : (
              <Badge tt="none" color={overview.isError ? 'orange' : runner ? 'teal' : 'gray'}>
                {overview.isError ? '连接中断' : runner ? runner.name + ' · 在线' : '离线'}
              </Badge>
            )}
          </Group>
          <Text size="xs" c="dimmed" mt={4} ff="monospace">
            {p.source_path}
          </Text>
        </div>
        <Text size="sm">
          先对比文件，确认后仅同步代码、配置和未排除的项目文件。已登记的数据集、附加输入和输出目录会跳过。环境和数据集可在「存储」中单独复制。不会启动训练。
        </Text>
        {overview.isError ? (
          <Alert color="orange">{workspaceError(overview.error)}</Alert>
        ) : (
          !overview.isPending &&
          !runner && (
            <Alert title="请在开发机启动个人 Runner">
              先运行 <code>labherd login --user 用户名</code>，再运行{' '}
              <code>labherd runner --source 项目绝对路径</code>，授权上方源码目录。
            </Alert>
          )
        )}
        {runner && (
          <>
            {!runner.storage_ops && (
              <Alert color="orange">
                请升级个人 Runner 后再同步。旧版无法应用完整的代码排除规则，仍可检查节点。
              </Alert>
            )}
            <TargetFields
              options={options}
              target={target}
              loading={nodes.isPending}
              onChange={change}
            />
            <Group gap="xs" justify="space-between">
              <Button
                size="xs"
                disabled={disabled}
                variant="subtle"
                onClick={() => void handleAction('save')}
              >
                保存为默认目标
              </Button>
              <Group gap="xs">
                <ActionHint text="检查节点、磁盘和 GPU 条件，不传输文件，也不验证 Conda 能否运行训练。">
                  <Button
                    size="sm"
                    variant="default"
                    disabled={disabled}
                    onClick={() => void handleAction('check')}
                  >
                    检查节点
                  </Button>
                </ActionHint>
                <ActionHint text="读取源码和目标快照，对比新增、修改与移除的文件，估算传输量。预览不会写入目标。">
                  <Button
                    size="sm"
                    disabled={disabled || !runner.storage_ops}
                    onClick={() => void handleAction('preview')}
                  >
                    预览同步
                  </Button>
                </ActionHint>
              </Group>
            </Group>
          </>
        )}
        {savedRevision === p.revision && (
          <Text size="sm" c="teal" role="status">
            默认目标已保存，CLI 和网页共用。
          </Text>
        )}
        {error && <Alert color="red">{error}</Alert>}
        {pending && !overview.isError && <TaskCard job={pending} />}
        {ready && runner && (
          <Paper withBorder p="sm">
            <Stack gap="xs">
              <Text size="sm" fw={600}>
                待确认的快照 · {formatBytes(preview.result!.transfer_bytes)} 需传输
              </Text>
              <Text size="xs" ff="monospace">
                {preview.result!.storage}
              </Text>
              {confirm === preview.id ? (
                <>
                  <Text size="sm">
                    从 {p.source_path} 同步到 {target.node_id} 的 {preview.result!.storage}
                    。仅传输新增和修改的文件，保留旧快照。没有变化时复用原快照，预览后有变化需重新预览。
                  </Text>
                  <Group justify="flex-end">
                    <Button size="xs" variant="default" onClick={() => setConfirm(null)}>
                      取消
                    </Button>
                    <Button size="xs" disabled={disabled} onClick={() => void handleAction('sync')}>
                      确认同步
                    </Button>
                  </Group>
                </>
              ) : (
                <ActionHint text="下一步核对来源与目标，点击确认同步后才会写入。">
                  <Button size="sm" disabled={disabled} onClick={() => setConfirm(preview.id)}>
                    开始同步
                  </Button>
                </ActionHint>
              )}
            </Stack>
          </Paper>
        )}
        {latest && latest.id !== pending?.id && (
          <>
            <Divider label="最近检查与同步记录" labelPosition="left" />
            <JobReport job={latest} />
            {jobs.slice(1).map((j) => (
              <details className={classes.details} key={j.id}>
                <summary>
                  {LABELS[j.request.action]} · {STATES[j.state]} ·{' '}
                  {new Date(j.created_at).toLocaleString()}
                </summary>
                <JobReport job={j} />
              </details>
            ))}
          </>
        )}
      </Stack>
    </Modal>
  );
}

function JobReport({ job: j }: { job: Job }) {
  const r = j.result;
  const t = j.request.target;
  const problem = j.state === 'failed' || (j.request.action === 'check' && r?.status === 'fail');
  return (
    <Stack gap={6}>
      <Group justify="space-between">
        <Text size="sm" fw={600}>
          {LABELS[j.request.action]} · {t.node_id}
        </Text>
        <Badge color={problem ? 'red' : j.state === 'done' ? 'teal' : 'blue'}>
          {STATES[j.state]}
        </Badge>
      </Group>
      <Text size="xs" c="dimmed">
        {new Date(j.created_at).toLocaleString()} · {j.id}
      </Text>
      {r && (
        <>
          <Text size="sm" c={problem ? 'red' : undefined}>
            {r.message}
          </Text>
          {r.gpu_uuid && (
            <Text size="xs" ff="monospace">
              {r.gpu_uuid} · {r.gpu_free ? '空闲' : '未判定为空闲'}
            </Text>
          )}
          {r.storage && (
            <Text size="xs" ff="monospace">
              {r.storage} · 预算内可用 {formatBytes(r.usable_bytes)}
            </Text>
          )}
          {!!r.shortfall_bytes && (
            <Text size="sm" c="red">
              还差 {formatBytes(r.shortfall_bytes)}
            </Text>
          )}
          {j.request.action !== 'check' && r.digest && (
            <>
              <Text size="sm">
                新增 {r.added} · 修改 {r.changed} · 删除 {r.deleted}
              </Text>
              <Text size="sm">
                预计传输 {formatBytes(r.transfer_bytes)} · 快照 {formatBytes(r.snapshot_bytes)}
              </Text>
              {!!r.changes?.length && (
                <pre className={classes.list}>
                  {r.changes.join('\n')}
                  {r.added + r.changed + r.deleted > r.changes.length ? '\n… 仅展示前 60 项' : ''}
                </pre>
              )}
            </>
          )}
          {r.snapshot && (
            <Text size="sm" ff="monospace" c="teal">
              {r.snapshot}
            </Text>
          )}
          {r.report && (
            <details className={classes.details} open={j.request.action === 'check'}>
              <summary>节点检查明细</summary>
              <pre className={classes.list}>{r.report}</pre>
            </details>
          )}
        </>
      )}
    </Stack>
  );
}
