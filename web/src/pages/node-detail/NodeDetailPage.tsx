import {
  Alert,
  Anchor,
  Group,
  Paper,
  SimpleGrid,
  Skeleton,
  Stack,
  Text,
  Title,
} from '@mantine/core';
import type { ReactNode } from 'react';
import { Link, useParams } from 'react-router';
import { ApiError } from '../../api/client';
import type { Node, SampleStatus } from '../../api/types';
import { useNode } from '../../api/useNode';
import { StatusBadge } from '../../components/StatusBadge';
import { ProcessFilter } from '../../components/ProcessFilter';
import { useProcessFilter } from '../../useProcessFilter';
import {
  formatAgo,
  formatBytes,
  formatClock,
  formatPercent,
  formatSeconds,
} from '../../utils/format';
import { withoutLiveData } from '../../utils/usage';
import { BlockTable, NetworkTable } from './DeviceTables';
import { DiskTable } from './DiskTable';
import { GpuTable } from './GpuTable';
import { ProcessTable } from './ProcessTable';

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Paper withBorder p="md">
      <Stack gap="sm">
        <Title order={4}>{title}</Title>
        {children}
      </Stack>
    </Paper>
  );
}

function Field({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div>
      <Text size="xs" c="dimmed">
        {label}
      </Text>
      <Text size="sm" ff="monospace">
        {value === '' ? '—' : (value ?? '—')}
      </Text>
    </div>
  );
}

const SAMPLE_LABELS: Record<SampleStatus, string> = {
  fresh: '有效',
  waiting: '等待采样',
  stale: '已过期',
  future: '采样时间超前',
  failed: '采集失败',
  disconnected: '连接中断',
};

function receipt(at?: string | null, status?: SampleStatus) {
  return [at && formatClock(Date.parse(at)), status && SAMPLE_LABELS[status]]
    .filter(Boolean)
    .join(' · ');
}

function HostInfo({ node }: { node: Node }) {
  const { host } = node;
  const swap =
    host.swap_total_bytes == null
      ? '—'
      : host.swap_total_bytes === 0
        ? '未启用'
        : (host.swap_used_bytes == null ? '—' : formatBytes(host.swap_used_bytes)) +
          ' / ' +
          formatBytes(host.swap_total_bytes);
  const gapMs =
    node.sample_received_at && node.sampled_at
      ? Date.parse(node.sample_received_at) - Date.parse(node.sampled_at)
      : null;
  const processesAt = node.processes_sampled_at ?? node.processes_at;
  const memory =
    host.memory_used_bytes === null
      ? formatBytes(host.memory_total_bytes)
      : `${formatBytes(host.memory_used_bytes)} / ${formatBytes(host.memory_total_bytes)}`;
  return (
    <SimpleGrid cols={{ base: 2, sm: 3, lg: 4 }} spacing="md" verticalSpacing="sm">
      <Field label="系统" value={host.os} />
      <Field label="内核" value={host.kernel_version} />
      <Field label="CPU" value={host.cpu_model} />
      <Field label="逻辑核数" value={host.cpu_logical_cores} />
      <Field label="CPU 利用率" value={formatPercent(host.cpu_utilization_ratio)} />
      <Field
        label="负载 · 1 / 5 / 15 分钟"
        value={[host.load1, host.load5, host.load15]
          .map((load) => load?.toFixed(2) ?? '—')
          .join(' / ')}
      />
      <Field
        label="每核负载 · 1 分钟"
        value={
          host.load1 != null && host.cpu_logical_cores > 0
            ? (host.load1 / host.cpu_logical_cores).toFixed(2)
            : '—'
        }
      />
      <Field label="CPU 等待 I/O" value={formatPercent(host.io_wait_ratio ?? null)} />
      <Field label="Swap" value={swap} />
      <Field
        label="系统运行时间"
        value={host.uptime_seconds == null ? '—' : formatSeconds(host.uptime_seconds)}
      />
      <Field label="内存" value={memory} />
      <Field label="GPU 驱动" value={host.gpu_driver_version} />
      <Field label="Agent 版本" value={node.agent_version} />
      <Field label="节点 ID" value={node.node_id} />
      <Field label="连接时间" value={new Date(node.connected_at).toLocaleString('zh-CN')} />
      <Field label="指标采样" value={node.sampled_at && formatClock(Date.parse(node.sampled_at))} />
      <Field label="进程采样" value={processesAt && formatClock(Date.parse(processesAt))} />
      <Field label="指标接收" value={receipt(node.sample_received_at, node.sample_status)} />
      {node.gpus.length > 0 && node.processes_status && (
        <Field
          label="进程快照接收"
          value={receipt(node.processes_received_at, node.processes_status)}
        />
      )}
      <Field
        label="采集耗时"
        value={node.collection_ms == null ? '—' : node.collection_ms + ' ms'}
      />
      <Field label="接收与采样时间差" value={gapMs == null ? '—' : gapMs + ' ms'} />
      <Field label="最后消息" value={formatAgo(node.last_seen_at)} />
      {node.freshness_source && (
        <Field
          label="时效判定"
          value={
            node.freshness_source === 'session'
              ? 'Controller 会话计时'
              : 'Agent 采样时间（兼容模式）'
          }
        />
      )}
      {gapMs != null && Math.abs(gapMs) > 5000 && (
        <Text size="sm" c="orange" style={{ gridColumn: '1 / -1' }}>
          指标接收与采样时间相差 {(Math.abs(gapMs) / 1000).toFixed(1)}{' '}
          秒，可能存在时钟偏差。时间差也包含采集和传输耗时。请检查两端时钟同步。
        </Text>
      )}
    </SimpleGrid>
  );
}

// NodeDetailPage 是 /nodes/:nodeID：主机信息、GPU 表格、全部磁盘。
export function NodeDetailPage() {
  const { nodeID = '' } = useParams();
  const [hideLight, setHideLight] = useProcessFilter();
  const { data, error, isPending, isError, dataUpdatedAt, isStale, failureCount } = useNode(nodeID);
  const stale = isError || isStale || failureCount > 0;
  const node = data && (stale || data.status !== 'online' ? withoutLiveData(data) : data);

  const back = (
    <Anchor component={Link} to="/" size="sm">
      ← 全部节点
    </Anchor>
  );

  if (isPending) {
    return (
      <Stack>
        {back}
        <Skeleton h={160} radius="md" />
        <Skeleton h={240} radius="md" />
      </Stack>
    );
  }

  if (!node || (error instanceof ApiError && error.status === 404)) {
    const isNotFound = error instanceof ApiError && error.status === 404;
    return (
      <Stack>
        {back}
        <Alert
          color={isNotFound ? 'gray' : 'red'}
          title={isNotFound ? '节点不存在' : '无法连接 Controller'}
        >
          {isNotFound
            ? `没有 ID 为 ${nodeID} 的节点。页面将自动检查节点是否重新上线。`
            : error?.message}
        </Alert>
      </Stack>
    );
  }

  return (
    <Stack gap="md">
      {back}
      <Group justify="space-between" align="flex-end">
        <Group gap="sm" align="baseline">
          <Title order={2} ff="monospace">
            {node.ip || node.hostname}
          </Title>
          {node.ip && (
            <Text c="dimmed" size="lg">
              {node.hostname}
            </Text>
          )}
          <StatusBadge node={node} />
        </Group>
        <Text size="xs" c={stale ? 'red' : 'dimmed'}>
          {stale
            ? `与服务器断开，显示的是 ${formatClock(dataUpdatedAt)} 的数据`
            : `更新于 ${formatClock(dataUpdatedAt)}`}
        </Text>
      </Group>
      <Section title="主机">
        <HostInfo node={node} />
      </Section>
      <Section title={`GPU（${node.gpus.length}）`}>
        {node.gpus.length > 0 && node.sample_status === 'stale' && (
          <Text size="sm" c="orange">
            GPU 指标已过期，显示的是上次读数，暂时无法判断是否空闲。
          </Text>
        )}
        {node.sample_status === 'fresh' &&
          node.processes_status === 'fresh' &&
          node.gpus.some((g) => g.load === 'unknown') && (
            <Text size="sm" c="orange">
              部分 GPU 缺少有效利用率或显存数据，请检查驱动和 Agent 采集日志。
            </Text>
          )}
        <GpuTable gpus={node.gpus} />
      </Section>
      {node.gpus.length > 0 && (
        <Section title="GPU 进程">
          <ProcessFilter checked={hideLight} onChange={setHideLight} />
          <ProcessTable node={node} hideLight={hideLight} />
        </Section>
      )}
      <Section title={`磁盘（${node.host.disks.length}）`}>
        <DiskTable disks={node.host.disks} />
      </Section>
      <Section title="磁盘 I/O">
        <BlockTable devices={node.host.block_devices ?? []} />
      </Section>
      <Section title="网络">
        <NetworkTable networks={node.host.networks ?? []} />
      </Section>
    </Stack>
  );
}
