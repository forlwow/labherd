import {
  Alert,
  Group,
  SegmentedControl,
  Switch,
  SimpleGrid,
  Skeleton,
  Stack,
  Text,
} from '@mantine/core';
import { useState } from 'react';
import { useNodeList } from '../../api/useNodeList';
import { ListSummary } from '../../components/ListSummary';
import { NodeCard } from '../../components/NodeCard';
import { ProcessFilter } from '../../components/ProcessFilter';
import { useProcessFilter } from '../../useProcessFilter';
import { gpuLoad, sortNodes, withoutLiveData } from '../../utils/usage';
import { GpuOverview } from './GpuOverview';

// NodeListPage 是首页：汇总栏加节点卡片网格。
export function NodeListPage() {
  const [view, setView] = useState('nodes');
  const [onlyFree, setOnlyFree] = useState(false);
  const [hideLight, setHideLight] = useProcessFilter();
  const { data, error, isPending, isError, dataUpdatedAt, isStale, failureCount } = useNodeList();

  if (isPending) {
    return (
      <SimpleGrid cols={{ base: 1, lg: 2 }}>
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} h={320} radius="md" />
        ))}
      </SimpleGrid>
    );
  }

  if (!data) {
    return (
      <Alert color="red" title="无法连接 Controller">
        {error?.message}
      </Alert>
    );
  }

  const stale = isError || isStale || failureCount > 0;
  const nodes = data.map((n) => (stale || n.status !== 'online' ? withoutLiveData(n) : n));
  const visible = onlyFree ? nodes.filter((n) => n.gpus.some((g) => gpuLoad(g) === 'free')) : nodes;
  return (
    <Stack gap="md">
      <ListSummary nodes={nodes} updatedAtMs={dataUpdatedAt} isStale={stale} />
      {data.length > 0 && (
        <Group gap="xl" align="flex-start">
          <SegmentedControl
            size="sm"
            value={view}
            onChange={setView}
            data={[
              { label: '服务器', value: 'nodes' },
              { label: 'GPU 总览', value: 'gpus' },
            ]}
          />
          <Switch
            label={view === 'gpus' ? '只看空闲 GPU' : '只看有空闲 GPU 的节点'}
            checked={onlyFree}
            onChange={(event) => setOnlyFree(event.currentTarget.checked)}
          />
          <ProcessFilter checked={hideLight} onChange={setHideLight} />
        </Group>
      )}
      {data.length === 0 ? (
        <Text c="dimmed" ta="center" mt="xl">
          还没有节点接入。在 GPU 服务器上启动 labherd-agent 后，节点会出现在这里。
        </Text>
      ) : view === 'gpus' ? (
        <GpuOverview nodes={sortNodes(nodes)} onlyFree={onlyFree} hideLight={hideLight} />
      ) : visible.length === 0 ? (
        <Text c="dimmed" ta="center" mt="xl">
          暂无确认空闲的 GPU
        </Text>
      ) : (
        <SimpleGrid cols={{ base: 1, lg: 2 }} spacing="md" verticalSpacing="md">
          {sortNodes(visible).map((n) => (
            <NodeCard key={n.node_id} node={n} hideLight={hideLight} />
          ))}
        </SimpleGrid>
      )}
    </Stack>
  );
}
