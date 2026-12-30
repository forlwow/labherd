import {
  Alert,
  Badge,
  Button,
  Group,
  Modal,
  NativeSelect,
  Paper,
  Skeleton,
  Stack,
  Text,
  TextInput,
  Title,
} from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { JOB_STATES } from '../../api/preparations';
import {
  actions,
  fetchStorage,
  kinds,
  projectNames,
  queueStorage,
  storagePlan,
  type Asset,
  type Location,
  type Operation,
  type Plan,
  type Selection,
  type StorageView,
} from '../../api/storage';
import { workspaceError, type Project } from '../../api/workspace';
import { formatBytes } from '../../utils/format';
import { ActionHint } from './ActionHint';
import { TaskCard, WorkspaceActivity } from './TaskProgress';
import { TransferCacheField, TransferCacheSummary } from './TransferCacheField';
import classes from './ProjectsPage.module.css';

interface Props {
  userID: string;
  projects: Project[];
  initialFilter: { project?: string; asset?: string };
  onViewTransfer: (id: string) => void;
  onError: (e: unknown) => void;
}

type Selected = { action: Operation; loc: Location; asset: Asset };
const explanations = {
  copy: '将所选位置的完整文件复制到另一块盘或服务器，校验新副本并保留来源。',
  move: '先复制并读回校验，成功后清理选中的原副本。保留只读原件和项目的默认选盘。',
  clean: '永久清理这一个托管副本。保留原件、其他副本和项目关联。',
};

function originCode(l: Location) {
  return l.kind === 'code' && !l.copy_id;
}

export function StoragePanel({ userID, projects, initialFilter, onError, onViewTransfer }: Props) {
  const [project, setProject] = useState(initialFilter.project ?? '');
  const [assetKey, setAssetKey] = useState(initialFilter.asset ?? '');
  const [kind, setKind] = useState('');
  const [selectedNode, setNode] = useState('');
  const [selected, setSelected] = useState<Selected | null>(null);
  const [filter, setFilter] = useState('');
  const [pending, setPending] = useState(false);
  const [transferID, setTransferID] = useState('');
  const [error, setError] = useState('');
  const query = useQuery({
    queryKey: ['storage', userID],
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      try {
        return await fetchStorage(userID, signal);
      } catch (e) {
        onError(e);
        throw e;
      }
    },
    refetchInterval: (q) => (q.state.data?.busy ? 1500 : 15000),
  });
  const data = query.data;
  if (query.isPending) return <Skeleton height={150} />;
  if (!data || query.isError)
    return (
      <Alert color="orange">
        {workspaceError(query.error)}{' '}
        <Button size="xs" variant="subtle" onClick={() => void query.refetch()}>
          重试
        </Button>
      </Alert>
    );
  const runner = data.runner;
  const canStart = !!runner?.storage_ops && !data.busy && !pending;
  const nodes = Array.from(new Set(data.locations.map((l) => l.node_id))).sort();
  const node = nodes.includes(selectedNode) ? selectedNode : '';
  if (selectedNode !== node) setNode(node);
  const term = filter.trim().toLowerCase();
  const pinned = data.assets.find((a) => a.kind + ':' + a.asset_id === assetKey);
  const groups = data.assets.flatMap((asset) => {
    if (assetKey && asset !== pinned) return [];
    if ((kind && asset.kind !== kind) || (project && !asset.projects.some((p) => p.id === project)))
      return [];
    const items = data.locations.filter(
      (l) => l.asset_id === asset.asset_id && l.kind === asset.kind,
    );
    const common = [asset.name, asset.source, projectNames(asset.projects)]
      .join(' ')
      .toLowerCase()
      .includes(term);
    const rows = items.filter(
      (l) =>
        (!node || l.node_id === node) &&
        (common || [l.path, l.mount, l.node_id].join(' ').toLowerCase().includes(term)),
    );
    if (!rows.length && (node || !common)) return [];
    return [{ asset, rows }];
  });
  const job = data.last_job;
  async function submit(request: { action: 'scan' } | (Selection & { confirm: string })) {
    if (!canStart) return;
    setPending(true);
    setError('');
    setTransferID('');
    try {
      const result = await queueStorage(userID, request);
      if (request.action === 'copy' || request.action === 'move') setTransferID(result.id);
      setSelected(null);
      await query.refetch();
    } catch (e) {
      onError(e);
      setSelected(null);
      setError(workspaceError(e));
    } finally {
      setPending(false);
    }
  }
  return (
    <Stack gap="md">
      <Group justify="space-between" align="center">
        <Stack gap={2}>
          <Title order={3} size="md">
            存储分布
          </Title>
          <Text size="sm" c="dimmed">
            {runner
              ? runner.storage_ops
                ? 'Runner · ' + runner.name
                : '请升级个人 Runner'
              : '个人 Runner 离线'}
            {' · '}
            {data.scanned_at
              ? '位置更新于 ' + new Date(data.scanned_at).toLocaleString('zh-CN')
              : '还未盘点'}
          </Text>
        </Stack>
        <ActionHint text="读取 Runner 已授权的目录，更新原件与托管副本的位置、大小和文件数，不复制文件。">
          <Button
            size="sm"
            loading={
              data.busy &&
              job?.request.action === 'scan' &&
              (job.state === 'running' || job.state === 'queued')
            }
            disabled={!canStart}
            onClick={() => void submit({ action: 'scan' })}
          >
            盘点已授权位置
          </Button>
        </ActionHint>
      </Group>
      <Text size="sm" c="dimmed">
        原件只读。源码通过项目卡片的「同步代码」增量同步。复制环境只保存文件，运行前仍需验证 Conda
        路径和 CUDA 扩展。
      </Text>
      {error && <Alert color="red">{error}</Alert>}
      {transferID && (
        <Group gap="xs">
          <Text size="sm">传输任务 · #{transferID.slice(0, 8)}</Text>
          <Button size="xs" variant="light" onClick={() => onViewTransfer(transferID)}>
            查看传输进度
          </Button>
        </Group>
      )}
      {data.busy && job?.state !== 'running' && job?.state !== 'queued' ? (
        <WorkspaceActivity userID={userID} onError={onError} />
      ) : (
        job && <TaskCard job={job} />
      )}
      {Object.entries(data.errors ?? {}).map(([id, msg]) => (
        <Alert key={id} color="orange" title={id + ' · 部分位置未核实'} className={classes.wrap}>
          {msg}
        </Alert>
      ))}
      {assetKey && (
        <Group gap="xs">
          <Text size="sm" fw={600} className={classes.wrap}>
            {pinned ? kinds[pinned.kind] + ' · ' + pinned.name : '该资源已不在清单中'}
          </Text>
          <Button variant="subtle" size="xs" onClick={() => setAssetKey('')}>
            显示全部资源
          </Button>
        </Group>
      )}
      <Group gap="sm" align="end">
        <NativeSelect
          label="关联项目"
          value={project}
          onChange={(e) => {
            setAssetKey('');
            setProject(e.currentTarget.value);
          }}
          data={[
            { label: '全部项目', value: '' },
            ...projects.map((p) => ({
              label: p.name + (p.archived ? '（已归档）' : ''),
              value: p.id,
            })),
          ]}
        />
        <NativeSelect
          label="资源类型"
          value={kind}
          onChange={(e) => {
            setAssetKey('');
            setKind(e.currentTarget.value);
          }}
          data={[
            { label: '全部类型', value: '' },
            ...Object.entries(kinds).map(([value, label]) => ({ value, label })),
          ]}
        />
        <NativeSelect
          label="服务器"
          value={node}
          onChange={(e) => setNode(e.currentTarget.value)}
          data={[
            { label: '全部服务器', value: '' },
            ...nodes.map((value) => ({ value, label: value })),
          ]}
        />
        <TextInput
          label="搜索"
          placeholder="资源名、挂载点或路径"
          value={filter}
          onChange={(e) => setFilter(e.currentTarget.value)}
          style={{ flex: '1 1 210px' }}
        />
      </Group>
      {!groups.length && (
        <Text ta="center" c="dimmed" py="xl">
          暂无匹配资源
        </Text>
      )}
      <div className={classes.storageCards}>
        {groups.map(({ asset, rows }) => (
          <Paper
            key={asset.kind + asset.asset_id}
            withBorder
            radius="md"
            p="md"
            className={classes.card}
          >
            <Stack gap="xs">
              <Group gap="xs">
                <Badge variant="light" color={asset.detached ? 'gray' : 'blue'}>
                  {kinds[asset.kind]}
                </Badge>
                <Title order={4} size="md">
                  {asset.name}
                </Title>
                {asset.detached && (
                  <Badge color="orange" variant="light">
                    已解除登记
                  </Badge>
                )}
              </Group>
              {asset.projects.length > 1 ? (
                <details className={classes.references}>
                  <summary>关联 {asset.projects.length} 个项目</summary>
                  <ul className={classes.names}>
                    {asset.projects.map((p) => (
                      <li key={p.id}>{projectNames([p])}</li>
                    ))}
                  </ul>
                </details>
              ) : (
                <Text size="sm" c="dimmed">
                  {projectNames(asset.projects)}
                </Text>
              )}
              {!rows.length && (
                <Text size="sm">
                  未发现已核实的位置 · {asset.source} · 请检查 Runner 的原件授权并盘点
                </Text>
              )}
              {!!rows.length && (
                <details className={classes.locations} open>
                  <summary>
                    {rows.length} 个位置 · {rows.filter((l) => !!l.copy_id).length} 个托管副本
                  </summary>
                  {rows.map((loc) => (
                    <Group
                      key={loc.id}
                      justify="space-between"
                      gap={6}
                      className={classes.location}
                    >
                      <Stack gap={3} style={{ flex: '1 1 260px', minWidth: 0 }}>
                        <Group gap="xs">
                          <Text size="sm" fw={600}>
                            {loc.node_id}
                          </Text>
                          <Text ff="monospace" size="sm">
                            {loc.mount}
                          </Text>
                          <Badge variant="light" color={loc.copy_id ? 'teal' : 'gray'}>
                            {loc.current ? '当前快照' : loc.copy_id ? '托管副本' : '只读原件'}
                          </Badge>
                          {loc.unverified && <Badge color="orange">未核实</Badge>}
                          {!originCode(loc) && (
                            <Text size="xs" c="dimmed">
                              {formatBytes(loc.bytes)} · {loc.files} 个文件
                            </Text>
                          )}
                        </Group>
                        <Text size="xs" ff="monospace" c="dimmed">
                          {loc.path}
                        </Text>
                        {loc.source !== undefined && loc.source !== asset.source && (
                          <Text size="xs" c="orange">
                            复制时来源为 {loc.source}
                          </Text>
                        )}
                      </Stack>
                      {!loc.unverified && !originCode(loc) && (
                        <Group gap={4}>
                          {(Object.keys(actions) as Operation[])
                            .filter((op) => op === 'copy' || loc.copy_id)
                            .map((action) => (
                              <ActionHint key={action} text={explanations[action]}>
                                <Button
                                  variant={action === 'clean' ? 'subtle' : 'default'}
                                  color={action === 'clean' ? 'red' : undefined}
                                  size="xs"
                                  disabled={!canStart}
                                  onClick={() => {
                                    setSelected({ action, loc, asset });
                                    setError('');
                                  }}
                                >
                                  {actions[action]}
                                </Button>
                              </ActionHint>
                            ))}
                        </Group>
                      )}
                    </Group>
                  ))}
                </details>
              )}
            </Stack>
          </Paper>
        ))}
      </div>
      {selected && (
        <StorageDialog
          selected={selected}
          data={data}
          userID={userID}
          disabled={!canStart}
          onError={onError}
          onClose={() => {
            if (!pending) setSelected(null);
          }}
          onSubmit={submit}
          onViewTransfer={onViewTransfer}
        />
      )}
    </Stack>
  );
}

function StorageDialog({
  selected,
  data,
  userID,
  onClose,
  onSubmit,
  onViewTransfer,
  disabled,
  onError,
}: {
  selected: Selected;
  data: StorageView;
  userID: string;
  disabled: boolean;
  onError: Props['onError'];
  onClose: () => void;
  onSubmit: (req: Selection & { confirm: string }) => Promise<void>;
  onViewTransfer: Props['onViewTransfer'];
}) {
  const { action, loc, asset } = selected;
  const [target, setTarget] = useState('');
  const [cache, setCache] = useState<Selection['cache']>('');
  const [plan, setPlan] = useState<Plan | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const source = plan?.from ?? loc;
  const existingID = plan?.existing_job_id;
  const use = asset.kind === 'input' ? 'dataset' : asset.kind;
  const targets = (data.runner?.nodes ?? []).flatMap((n) =>
    n.storage
      .filter(
        (d) =>
          (!d.uses?.length || d.uses.includes(use)) &&
          (n.node_id !== loc.node_id || d.path !== loc.root),
      )
      .map((d) => ({
        value: JSON.stringify([n.node_id, d.path]),
        label: n.alias + ' · ' + d.mount + ' · ' + d.path,
        node_id: n.node_id,
        root: d.path,
      })),
  );
  const choice = targets.find((t) => t.value === target);
  const isCacheUnavailable = !!cache && !data.runner?.transfers;
  async function preview() {
    setError('');
    setBusy(true);
    try {
      setPlan(
        await storagePlan(userID, {
          action,
          id: loc.id,
          node_id: choice?.node_id,
          root: choice?.root,
          cache: cache || undefined,
        }),
      );
    } catch (e) {
      setError(workspaceError(e));
      onError(e);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      opened
      onClose={onClose}
      title={actions[action] + ' · ' + asset.name}
      centered
      closeOnClickOutside={false}
    >
      <Stack className={classes.wrap}>
        <Text size="sm">
          来源 · {source.node_id} · {source.path} · {formatBytes(source.bytes)} · {source.files}{' '}
          个文件
        </Text>
        {!plan && (
          <Text size="sm" c="dimmed">
            {explanations[action]}
            {asset.kind === 'environment' &&
              action !== 'clean' &&
              '只复制环境文件，运行前仍需验证 Conda 路径和 CUDA 扩展。'}
          </Text>
        )}
        {action !== 'clean' && (
          <NativeSelect
            label="目标服务器、挂载点和目录"
            value={target}
            disabled={busy || !!plan}
            data={[
              { value: '', label: targets.length ? '请选择目标' : '没有授权该用途的其他目录' },
              ...targets.map(({ value, label }) => ({ value, label })),
            ]}
            onChange={(e) => setTarget(e.currentTarget.value)}
          />
        )}
        {action !== 'clean' && asset.kind !== 'code' && data.runner?.transfers && !plan && (
          <TransferCacheField
            value={cache}
            disabled={busy}
            onChange={(mode) => setCache(mode === 'tmpfs' ? mode : '')}
          />
        )}
        {isCacheUnavailable && (
          <Alert color="orange">
            个人 Runner 已离线或不支持内存接收，请等待重连或重新使用磁盘接收。
            <Button
              size="xs"
              variant="light"
              disabled={busy}
              onClick={() => {
                setPlan(null);
                setCache('');
              }}
            >
              改用磁盘接收
            </Button>
          </Alert>
        )}
        {plan && (
          <>
            {action !== 'clean' && (
              <Text size="sm" fw={600}>
                目标 · {plan.node_id} · {plan.root}
              </Text>
            )}
            {action !== 'clean' && (data.runner?.transfers || !!cache) && (
              <TransferCacheSummary cache={plan.cache ?? ''} />
            )}
            <Text size="sm">关联项目 · {projectNames(plan.projects)}</Text>
            {plan.existing_job_id ? (
              <Alert color="blue">
                已有相同任务 #{plan.existing_job_id.slice(0, 8)}
                {plan.existing_state && ' · ' + JOB_STATES[plan.existing_state]}
                。可在传输页核对或恢复，不重复创建副本。
              </Alert>
            ) : (
              <Alert color={action === 'clean' ? 'red' : 'blue'}>
                {action === 'clean'
                  ? '永久清理这一个托管副本。原件、其他副本和项目关联保留。'
                  : action === 'move'
                    ? '目标读回校验通过后才清理这个副本。项目默认选盘保持不变。'
                    : '将在目标位置创建独立副本，保留来源。'}
                {source.current &&
                  action !== 'copy' &&
                  '移除当前快照后，在原目录同步将重新建立基准。'}
              </Alert>
            )}
          </>
        )}
        {error && <Alert color="red">{error}</Alert>}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose}>
            取消
          </Button>
          {existingID ? (
            <Button onClick={() => onViewTransfer(existingID)}>查看已有任务</Button>
          ) : plan ? (
            <Button
              color={action === 'clean' ? 'red' : 'blue'}
              disabled={disabled || isCacheUnavailable}
              onClick={() =>
                void onSubmit({
                  action,
                  id: loc.id,
                  node_id: plan.node_id,
                  root: plan.root,
                  cache: plan.cache || undefined,
                  confirm: plan.confirm,
                })
              }
            >
              确认{actions[action]}
            </Button>
          ) : (
            <Button
              disabled={disabled || isCacheUnavailable || (action !== 'clean' && !choice)}
              loading={busy}
              onClick={() => void preview()}
            >
              预览{actions[action]}
            </Button>
          )}
        </Group>
      </Stack>
    </Modal>
  );
}
