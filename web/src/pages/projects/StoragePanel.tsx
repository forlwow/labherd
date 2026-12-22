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
import classes from './ProjectsPage.module.css';

interface Props {
  userID: string;
  projects: Project[];
  initialProject: string;
  onError: (e: unknown) => void;
}

type Selected = { action: Operation; loc: Location; asset: Asset };
const names = { ...actions, scan: '盘点' };

function originCode(l: Location) {
  return l.kind === 'code' && !l.copy_id;
}

export function StoragePanel({ userID, projects, initialProject, onError }: Props) {
  const [project, setProject] = useState(initialProject);
  const [kind, setKind] = useState('');
  const [selectedNode, setNode] = useState('');
  const [selected, setSelected] = useState<Selected | null>(null);
  const [filter, setFilter] = useState('');
  const [pending, setPending] = useState(false);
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
  const groups = data.assets.flatMap((asset) => {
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
    try {
      await queueStorage(userID, request);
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
        <Button
          size="sm"
          loading={pending || data.busy}
          disabled={!canStart}
          onClick={() => void submit({ action: 'scan' })}
        >
          盘点已授权位置
        </Button>
      </Group>
      <Text size="sm" c="dimmed">
        原件只读。源码通过「准备代码」增量同步。复制环境只保存文件，运行前仍需验证 Conda 路径和 CUDA
        扩展。
      </Text>
      {error && <Alert color="red">{error}</Alert>}
      {job && (
        <Alert color={job.state === 'failed' ? 'red' : job.state === 'done' ? 'teal' : 'blue'}>
          {names[job.request.action]} ·{' '}
          {job.result?.message ?? (job.state === 'queued' ? '等待 Runner 领取' : '正在执行')}
        </Alert>
      )}
      {Object.entries(data.errors ?? {}).map(([id, msg]) => (
        <Alert key={id} color="orange" title={id + ' · 部分位置未核实'} className={classes.wrap}>
          {msg}
        </Alert>
      ))}
      <Group gap="sm" align="end">
        <NativeSelect
          label="关联项目"
          value={project}
          onChange={(e) => setProject(e.currentTarget.value)}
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
          onChange={(e) => setKind(e.currentTarget.value)}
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
      {groups.map(({ asset, rows }) => (
        <Paper key={asset.kind + asset.asset_id} withBorder p="md" className={classes.wrap}>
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
            <Text size="sm" c="dimmed">
              {projectNames(asset.projects)}
            </Text>
            {!rows.length && (
              <Text size="sm">
                未发现已核实的位置 · {asset.source} · 请检查 Runner 的原件授权并盘点
              </Text>
            )}
            {rows.map((loc) => (
              <Group
                key={loc.id}
                justify="space-between"
                gap="sm"
                pt="sm"
                style={{ borderTop: '1px solid var(--mantine-color-default-border)' }}
              >
                <Stack gap={3} style={{ flex: '1 1 320px', minWidth: 0 }}>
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
                        <Button
                          key={action}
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
                      ))}
                  </Group>
                )}
              </Group>
            ))}
          </Stack>
        </Paper>
      ))}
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
}) {
  const { action, loc, asset } = selected;
  const [target, setTarget] = useState('');
  const [plan, setPlan] = useState<Plan | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const source = plan?.from ?? loc;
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
          {source.node_id} · {source.path} · {formatBytes(source.bytes)}
        </Text>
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
        {plan && (
          <>
            <Text size="sm">关联项目 · {projectNames(plan.projects)}</Text>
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
          </>
        )}
        {error && <Alert color="red">{error}</Alert>}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose}>
            取消
          </Button>
          {plan ? (
            <Button
              color={action === 'clean' ? 'red' : 'blue'}
              disabled={disabled}
              onClick={() =>
                void onSubmit({
                  action,
                  id: loc.id,
                  node_id: plan.node_id,
                  root: plan.root,
                  confirm: plan.confirm,
                })
              }
            >
              确认{actions[action]}
            </Button>
          ) : (
            <Button
              disabled={disabled || (action !== 'clean' && !choice)}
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
