import {
  Anchor,
  Badge,
  Button,
  Group,
  NativeSelect,
  Paper,
  Stack,
  Table,
  Text,
  TextInput,
} from '@mantine/core';
import { useClipboard } from '@mantine/hooks';
import { useState } from 'react';
import { Link } from 'react-router';
import type { Node } from '../../api/types';
import {
  formatBytes,
  formatDuration,
  formatGiB,
  formatPercent,
  shortGpuModel,
} from '../../utils/format';
import {
  computeOwners,
  GPU_LOAD_COLOR,
  GPU_LOAD_LABEL,
  gpuLoad,
  nodeLabel,
  sortDisksByFree,
  visibleProcesses,
} from '../../utils/usage';

function CopyCommand({ label, value }: { label: string; value: string }) {
  const { copy, copied, error, reset } = useClipboard();
  // 内网 HTTP 或剪贴板权限受限时，保留可选中的命令文本。
  if (error)
    return (
      <TextInput
        size="xs"
        aria-label={label}
        value={value}
        readOnly
        autoFocus
        onFocus={(e) => e.target.select()}
        onBlur={reset}
      />
    );
  return (
    <Button variant="subtle" size="compact-xs" title={value} onClick={() => copy(value)}>
      {copied ? '已复制' : label}
    </Button>
  );
}

function gpuRows(nodes: Node[]) {
  return nodes.flatMap((node) => {
    const disk = sortDisksByFree(node.host.disks)[0];
    return node.gpus.map((gpu) => {
      const load = gpuLoad(gpu);
      const live = load !== 'unknown';
      const free =
        live && gpu.memory_used_bytes != null && gpu.memory_total_bytes > 0
          ? Math.max(0, gpu.memory_total_bytes - gpu.memory_used_bytes)
          : null;
      const idle =
        load === 'free' && gpu.load_since
          ? Math.max(0, Date.parse(node.last_seen_at) - Date.parse(gpu.load_since))
          : null;
      const computing = live ? gpu.processes?.some((p) => !p.graphics_only) : null;
      return {
        node,
        gpu,
        load,
        free,
        idle,
        computing,
        disk,
        util: live ? gpu.utilization_ratio : null,
      };
    });
  });
}

export function GpuOverview({
  nodes,
  onlyFree,
  hideLight,
}: {
  nodes: Node[];
  onlyFree: boolean;
  hideLight: boolean;
}) {
  const [model, setModel] = useState('');
  const [nodeID, setNodeID] = useState('');
  const [minFree, setMinFree] = useState('');
  const [maxUtil, setMaxUtil] = useState('');
  const [minutes, setMinutes] = useState('');
  const [process, setProcess] = useState('');
  const [sort, setSort] = useState('idle');
  const rows = gpuRows(nodes);
  const models = [...new Set(rows.map((r) => shortGpuModel(r.gpu.model)))].sort();
  const visible = rows.filter(
    (r) =>
      (!onlyFree || r.load === 'free') &&
      (!model || shortGpuModel(r.gpu.model) === model) &&
      (!nodeID || r.node.node_id === nodeID) &&
      (!minFree || (r.free != null && r.free >= Number(minFree) * 1024 ** 3)) &&
      (!minutes || (r.idle != null && r.idle >= Number(minutes) * 60000)) &&
      (!maxUtil || (r.util != null && r.util * 100 <= Number(maxUtil))) &&
      (!process || (r.computing != null && r.computing === (process === 'yes'))),
  );
  visible.sort((a, b) => {
    if (sort === 'memory') return (b.free ?? -1) - (a.free ?? -1);
    if (sort === 'util') return (a.util ?? 2) - (b.util ?? 2);
    if (sort === 'node') return 0;
    return (
      Number(b.load === 'free') - Number(a.load === 'free') ||
      (b.idle ?? -1) - (a.idle ?? -1) ||
      (b.free ?? -1) - (a.free ?? -1)
    );
  });
  return (
    <Paper withBorder p="md">
      <Stack gap="md">
        <Group gap="xs" align="end">
          <NativeSelect
            size="xs"
            label="节点"
            value={nodeID}
            onChange={(e) => setNodeID(e.currentTarget.value)}
            data={[
              { value: '', label: '全部节点' },
              ...nodes.map((n) => ({ label: nodeLabel(n), value: n.node_id })),
            ]}
          />
          <NativeSelect
            size="xs"
            label="型号"
            value={model}
            onChange={(e) => setModel(e.currentTarget.value)}
            data={[{ value: '', label: '全部型号' }, ...models]}
          />
          <TextInput
            w={118}
            size="xs"
            label="剩余显存 ≥ GiB"
            type="number"
            min={0}
            step="any"
            placeholder="不限"
            value={minFree}
            onChange={(e) => setMinFree(e.currentTarget.value)}
          />
          <TextInput
            w={105}
            size="xs"
            label="利用率 ≤ %"
            type="number"
            min={0}
            max={100}
            step="any"
            placeholder="不限"
            value={maxUtil}
            onChange={(e) => setMaxUtil(e.currentTarget.value)}
          />
          <TextInput
            w={110}
            size="xs"
            label="空闲 ≥ 分钟"
            type="number"
            min={0}
            placeholder="不限"
            value={minutes}
            onChange={(e) => setMinutes(e.currentTarget.value)}
          />
          <NativeSelect
            size="xs"
            label="计算进程"
            value={process}
            onChange={(e) => setProcess(e.currentTarget.value)}
            data={[
              { value: '', label: '不限' },
              { value: 'yes', label: '有' },
              { value: 'no', label: '无' },
            ]}
          />
          <NativeSelect
            size="xs"
            label="排序"
            value={sort}
            onChange={(e) => setSort(e.currentTarget.value)}
            data={[
              { value: 'idle', label: '空闲最久' },
              { value: 'memory', label: '剩余显存最多' },
              { value: 'util', label: '利用率最低' },
              { value: 'node', label: '节点顺序' },
            ]}
          />
          <Button
            size="xs"
            variant="subtle"
            onClick={() => {
              setNodeID('');
              setModel('');
              setMinFree('');
              setMinutes('');
              setMaxUtil('');
              setProcess('');
              setSort('idle');
            }}
          >
            重置筛选
          </Button>
        </Group>
        {!visible.length ? (
          <Text c="dimmed" ta="center">
            没有符合条件的 GPU
          </Text>
        ) : (
          <Table.ScrollContainer minWidth={950}>
            <Table verticalSpacing="sm" highlightOnHover>
              <Table.Thead>
                <Table.Tr>
                  {[
                    '节点',
                    'GPU',
                    '剩余显存',
                    '利用率',
                    '状态',
                    '空闲时长',
                    '使用者',
                    '最大可用磁盘',
                    '复制命令',
                  ].map((label) => (
                    <Table.Th key={label}>{label}</Table.Th>
                  ))}
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {visible.map(({ gpu, node, free, util, load, idle, disk }) => {
                  const host = nodeLabel(node);
                  const procs = visibleProcesses(gpu, hideLight);
                  const hidden = (gpu.processes?.length ?? 0) - procs.length;
                  const owners = computeOwners(procs);
                  return (
                    <Table.Tr key={JSON.stringify([node.node_id, gpu.uuid])}>
                      <Table.Td>
                        <Anchor
                          component={Link}
                          to={'/nodes/' + encodeURIComponent(node.node_id)}
                          size="sm"
                          ff="monospace"
                        >
                          {host}
                        </Anchor>
                        {node.status !== 'online' && (
                          <Text size="xs" c="dimmed">
                            {node.status === 'lost' ? '失联' : '离线'}
                          </Text>
                        )}
                      </Table.Td>
                      <Table.Td>
                        #{gpu.index} · {shortGpuModel(gpu.model)}
                      </Table.Td>
                      <Table.Td ff="monospace">
                        {free == null ? '—' : formatGiB(free) + ' GiB'}
                      </Table.Td>
                      <Table.Td ff="monospace">{formatPercent(util)}</Table.Td>
                      <Table.Td>
                        <Badge size="sm" radius="sm" variant="light" color={GPU_LOAD_COLOR[load]}>
                          {GPU_LOAD_LABEL[load]}
                        </Badge>
                      </Table.Td>
                      <Table.Td>
                        {idle != null && gpu.load_since
                          ? formatDuration(gpu.load_since, node.last_seen_at)
                          : '—'}
                      </Table.Td>
                      <Table.Td>
                        {owners || '—'}
                        {hidden > 0 && (
                          <Text size="xs" c="dimmed">
                            已隐藏 {hidden} 个轻量进程
                          </Text>
                        )}
                      </Table.Td>
                      <Table.Td>
                        {disk && load !== 'unknown'
                          ? disk.mount_point + ' · ' + formatBytes(disk.available_bytes)
                          : '—'}
                      </Table.Td>
                      <Table.Td>
                        <Group gap={2} wrap="nowrap">
                          {/^[a-zA-Z0-9:][a-zA-Z0-9.:-]*$/.test(host) && (
                            <CopyCommand label="SSH" value={'ssh ' + host} />
                          )}
                          {load !== 'unknown' && /^GPU-[a-fA-F0-9-]+$/.test(gpu.uuid) && (
                            <CopyCommand
                              label="CUDA"
                              value={'export CUDA_VISIBLE_DEVICES=' + gpu.uuid}
                            />
                          )}
                        </Group>
                      </Table.Td>
                    </Table.Tr>
                  );
                })}
              </Table.Tbody>
            </Table>
          </Table.ScrollContainer>
        )}
      </Stack>
    </Paper>
  );
}
