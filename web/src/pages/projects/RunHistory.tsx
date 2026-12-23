import {
  Alert,
  Button,
  Group,
  NativeSelect,
  Paper,
  SimpleGrid,
  Stack,
  Text,
  TextInput,
} from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useState, type FormEvent } from 'react';
import { workspaceGet } from '../../api/results';
import { RUN_STATES, type RunList } from '../../api/runs';
import { workspaceError, type Project } from '../../api/workspace';
import type { RunDialogSelection } from './RunDialog';
import { RunActivity, RunStatus } from './RunDetails';
import classes from './ProjectsPage.module.css';

interface Props {
  userID: string;
  initialProject: string;
  projects: Project[];
  onError: (e: unknown) => void;
  onOpen: (selection: RunDialogSelection) => void;
}

const LIMIT = 12;

export function RunHistory({ userID, initialProject, projects, onOpen, onError }: Props) {
  const [projectID, setProjectID] = useState(initialProject);
  const [filters, setFilters] = useState(
    () => new URLSearchParams(initialProject ? { project_id: initialProject } : {}),
  );
  const [offset, setOffset] = useState(0);
  const params = new URLSearchParams(filters);
  params.set('history', '1');
  params.set('limit', String(LIMIT));
  params.set('offset', String(offset));
  const query = useQuery({
    queryKey: ['run-history', userID, params.toString()],
    gcTime: 0,
    retry: false,
    refetchInterval: 10000,
    queryFn: ({ signal }) => workspaceGet<RunList>({ userID, onError }, 'runs?' + params, signal),
  });
  function handleSearch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const next = new URLSearchParams();
    for (const [key, value] of new FormData(event.currentTarget)) {
      const text = String(value).trim();
      if (text)
        next.set(key, key === 'since' || key === 'before' ? new Date(text).toISOString() : text);
    }
    setOffset(0);
    setFilters(next);
  }
  return (
    <Stack gap="sm">
      <form onSubmit={handleSearch}>
        <SimpleGrid cols={{ base: 1, xs: 2, md: 3 }} spacing="xs">
          <NativeSelect
            size="xs"
            name="project_id"
            label="按项目筛选"
            value={projectID}
            onChange={(event) => setProjectID(event.currentTarget.value)}
            data={[
              { value: '', label: '全部项目' },
              ...projects.map((p) => ({ value: p.id, label: p.name })),
            ]}
          />
          <NativeSelect
            size="xs"
            name="state"
            label="实验状态"
            data={[
              { value: '', label: '全部状态' },
              ...Object.entries(RUN_STATES)
                .filter(([k]) => !['ready', 'inspecting'].includes(k))
                .map(([value, label]) => ({ value, label })),
            ]}
          />
          <TextInput
            size="xs"
            name="q"
            label="搜索实验"
            placeholder="名称、项目、编号或备注"
            maxLength={256}
          />
          <TextInput size="xs" name="node_id" label="节点 ID" maxLength={256} />
          <TextInput size="xs" name="since" type="datetime-local" label="提交时间从" />
          <TextInput size="xs" name="before" type="datetime-local" label="提交时间至" />
        </SimpleGrid>
        <Group justify="space-between" gap="xs" mt="xs">
          <Text size="xs" c="dimmed">
            仅列出已确认的实验，含进行中和已结束。
          </Text>
          <Group gap={6}>
            <Button
              size="xs"
              type="button"
              variant="default"
              onClick={(e) => {
                e.currentTarget.form?.reset();
                setProjectID('');
                setOffset(0);
                setFilters(new URLSearchParams());
              }}
            >
              清空
            </Button>
            <Button size="xs" type="submit">
              应用筛选
            </Button>
          </Group>
        </Group>
      </form>
      {query.isError && (
        <Alert color="orange">
          {workspaceError(query.error)}{' '}
          <Button size="xs" variant="subtle" onClick={() => void query.refetch()}>
            重试
          </Button>
        </Alert>
      )}
      {query.isPending && (
        <Text role="status" size="sm">
          正在读取历史…
        </Text>
      )}
      {!query.isPending && !query.isError && !query.data?.runs.length && (
        <Text size="sm">没有符合条件的实验</Text>
      )}
      <div className={classes.storageCards}>
        {query.data?.runs.map((run) => (
          <Paper component="article" withBorder p="sm" key={run.id} className={classes.card}>
            <Stack gap={6}>
              <Group gap={6} justify="space-between">
                <Text fw={600} size="sm">
                  {run.work.project_name} · {run.name || '#' + run.id.slice(0, 8)}
                </Text>
                <RunStatus run={run} />
              </Group>
              <Text size="xs" c="dimmed">
                {run.work.target.node_id} · {new Date(run.created_at).toLocaleString('zh-CN')}
              </Text>
              <RunActivity run={run} />
              <Group justify="space-between" className={classes.footer} gap="xs">
                <Text size="xs" c="dimmed" lineClamp={2}>
                  {run.note}
                </Text>
                <Button
                  variant="light"
                  size="xs"
                  ml="auto"
                  onClick={() => onOpen({ id: run.id, cancel: false, detail: true })}
                >
                  查看 #{run.id.slice(0, 8)}
                </Button>
              </Group>
            </Stack>
          </Paper>
        ))}
      </div>
      {(offset > 0 || query.data?.more) && (
        <Group justify="center" gap="xs">
          <Button
            variant="default"
            size="xs"
            disabled={offset === 0}
            onClick={() => setOffset(offset - LIMIT)}
          >
            上一页
          </Button>
          <Text size="xs">第 {offset / LIMIT + 1} 页</Text>
          <Button
            variant="default"
            size="xs"
            disabled={!query.data?.more}
            onClick={() => setOffset(offset + LIMIT)}
          >
            下一页
          </Button>
        </Group>
      )}
    </Stack>
  );
}
