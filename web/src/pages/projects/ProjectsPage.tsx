import {
  Alert,
  Anchor,
  Button,
  Group,
  Modal,
  Paper,
  SegmentedControl,
  Skeleton,
  Stack,
  Tabs,
  Text,
  Title,
} from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { Link, useOutletContext } from 'react-router';
import { ApiError } from '../../api/client';
import type { SessionState } from '../../api/useSession';
import {
  fetchWorkspace,
  saveResource,
  projectDraft,
  saveProject,
  workspaceError,
  type Project,
  type ProjectDraft,
  type Workspace,
} from '../../api/workspace';
import { useRuns } from '../../api/useRuns';
import { StoragePanel } from './StoragePanel';
import { TransfersPanel } from './TransfersPanel';
import { RunDialog, type RunDialogSelection } from './RunDialog';
import { RunInspector } from './RunInspector';
import { RunNotices } from './RunNotices';
import { RunsPanel } from './RunsPanel';
import { PreparationDialog } from './PreparationDialog';
import { ProjectCards } from './ProjectCards';
import { WorkspaceActivity } from './TaskProgress';
import { ProjectEditor } from './ProjectEditor';
import { ResourceList } from './ResourceList';
import type { SaveResource } from './ResourceDialog';
import { withProject, withResource, withoutResource } from './projectConfig';
import classes from './ProjectsPage.module.css';

type Dialog =
  { kind: 'edit'; project: Project | null } | { kind: 'archive' | 'copy'; project: Project };

function accessDenied(error: unknown) {
  return error instanceof ApiError && (error.status === 401 || error.status === 403);
}

export function ProjectsPage() {
  const session = useOutletContext<SessionState>();
  if (session.isPending) return <Skeleton height={120} />;
  const user = session.data?.user;
  if (!user || user.role !== 'user' || accessDenied(session.error)) {
    const message = session.isError
      ? '个人工作区暂不可用，请稍后重试。'
      : !session.data?.enabled
        ? '此 Controller 尚未启用工作区。'
        : user
          ? '当前账号仅可查看监控。'
          : '请从右上角登录后查看自己的项目。';
    return (
      <Stack>
        <Alert title="我的项目" color={session.isError ? 'orange' : 'blue'}>
          {message}
        </Alert>
        <Anchor component={Link} to="/">
          返回监控
        </Anchor>
      </Stack>
    );
  }
  return (
    <Projects
      key={user.id + '/' + session.identityVersion}
      userID={user.id}
      refreshSession={session.refetch}
      revoke={session.revoke}
      locked={session.isError || session.verifying}
    />
  );
}

function Projects({
  userID,
  refreshSession,
  revoke,
  locked,
}: {
  locked: boolean;
  userID: string;
  refreshSession: () => Promise<unknown>;
  revoke: (userID: string) => void;
}) {
  const [tab, setTab] = useState<string | null>('projects');
  // Undefined opens recent activity. An empty project filter opens all history.
  const [historyProject, setHistoryProject] = useState<string>();
  const [storageFilter, setStorageFilter] = useState<{ project?: string; asset?: string }>({});
  const [transferID, setTransferID] = useState<string>();
  const [runDialog, setRunDialog] = useState<RunDialogSelection | null>(null);
  const [preparing, setPreparing] = useState<string | null>(null);
  const [view, setView] = useState('active');
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [isBusy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const client = useQueryClient();
  const queryKey = ['projects', userID];
  const query = useQuery({
    queryKey,
    refetchInterval: 15_000,
    enabled: !locked,
    queryFn: async ({ signal }) => {
      try {
        return await fetchWorkspace(userID, signal);
      } catch (e) {
        if (accessDenied(e)) void refreshSession();
        throw e;
      }
    },
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: 'always',
  });
  const projects = query.data?.projects ?? [];
  const catalog = query.data?.catalog;
  const selected = projects.find((p) => p.id === preparing && !p.archived);
  function handleRequestError(e: unknown) {
    if (accessDenied(e)) revoke(userID);
    if (e instanceof ApiError && (e.status === 409 || e.status === 404)) void query.refetch();
  }
  const runs = useRuns(
    userID,
    !!catalog && !locked && !accessDenied(query.error),
    handleRequestError,
  );
  const showRuns = !!runs.data || runs.isError || tab === 'runs';
  // Only cache confirmed writes. Do not let a pending, older GET overwrite them.
  function remember(update: (value: Workspace) => Workspace) {
    if (accessDenied(client.getQueryState(queryKey)?.error)) return;
    void client.cancelQueries({ queryKey, exact: true });
    client.setQueryData<Workspace>(queryKey, (old) => old && update(old));
    void client.invalidateQueries({ queryKey, exact: true });
  }
  const handleSaveResource: SaveResource = async (kind, draft, id) => {
    try {
      const saved = await saveResource(userID, kind, draft, id);
      remember((value) => withResource(value, kind, saved));
      return saved;
    } catch (e) {
      handleRequestError(e);
      throw e;
    }
  };
  const archived = projects.filter((p) => p.archived).length;
  const filtered = projects.filter((p) => p.archived === (view === 'archived'));
  function handleClose() {
    if (!isBusy) {
      setDialog(null);
      setError('');
    }
  }
  async function handleSave(draft: ProjectDraft) {
    if (isBusy || !dialog) return;
    setBusy(true);
    setError('');
    try {
      const saved = await saveProject(
        userID,
        draft,
        dialog.kind === 'copy' ? undefined : dialog.project?.id,
      );
      remember((value) => withProject(value, saved));
      setDialog(null);
      if (dialog.kind === 'edit' || !saved.archived) setView('active');
    } catch (e) {
      setError(workspaceError(e));
      handleRequestError(e);
    } finally {
      setBusy(false);
    }
  }
  // Keep editors mounted only for transient verification failures. Their
  // form state stays in memory, but no private UI (including portals) is rendered.
  const projectPanel = (
    <Stack gap="md">
      {!locked && (
        <>
          <Group justify="space-between">
            <SegmentedControl
              size="sm"
              value={view}
              onChange={setView}
              data={[
                { label: `使用中 (${projects.length - archived})`, value: 'active' },
                { label: `已归档 (${archived})`, value: 'archived' },
              ]}
            />
            <Button
              leftSection={<span aria-hidden="true">＋</span>}
              size="sm"
              disabled={isBusy || query.isError}
              onClick={() => setDialog({ kind: 'edit', project: null })}
            >
              新建项目
            </Button>
          </Group>
          {filtered.length === 0 ? (
            <Paper withBorder px="lg" py={54}>
              <Stack align="center" gap="xs">
                <svg width="48" height="42" viewBox="0 0 48 42" fill="none" aria-hidden="true">
                  <path
                    d="M4 31V9a4 4 0 0 1 4-4h11l5 6h15a4 4 0 0 1 4 4v16a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4Z"
                    fill="var(--mantine-color-blue-light)"
                    stroke="var(--mantine-color-blue-5)"
                    strokeWidth="2"
                  />
                  <path d="M5 17h37" stroke="var(--mantine-color-blue-5)" strokeWidth="2" />
                </svg>
                <Text fw={600}>{view === 'active' ? '暂无使用中的项目' : '暂无归档项目'}</Text>
                <Text size="sm" c="dimmed" ta="center">
                  {view === 'active'
                    ? '从项目名称和源码目录开始，环境、数据集和启动命令可以稍后补充。'
                    : '归档只收起项目记录，不会删除代码或实验结果。'}
                </Text>
              </Stack>
            </Paper>
          ) : (
            <ProjectCards
              projects={filtered}
              catalog={catalog}
              onOpen={(value) => setDialog(value)}
              onStorage={(id) => {
                setStorageFilter({ project: id });
                setTab('storage');
              }}
              onPrepare={setPreparing}
              runs={runs.data?.runs}
              onRun={setRunDialog}
              onHistory={
                runs.data?.results
                  ? (id) => {
                      setHistoryProject(id);
                      setTab('runs');
                    }
                  : undefined
              }
            />
          )}
        </>
      )}
      {selected && (
        <PreparationDialog
          key={selected.id}
          locked={locked}
          project={selected}
          userID={userID}
          onClose={() => setPreparing(null)}
          onError={handleRequestError}
          onSave={(p) => remember((value) => withProject(value, p))}
        />
      )}
      {dialog && dialog.kind !== 'archive' && (
        <ProjectEditor
          project={dialog.project}
          copy={dialog.kind === 'copy'}
          locked={locked}
          refreshFailed={query.isRefetchError}
          catalog={catalog}
          onSaveResource={handleSaveResource}
          isBusy={isBusy}
          error={error}
          onClose={handleClose}
          onSave={handleSave}
        />
      )}
      {!locked && dialog?.kind === 'archive' && (
        <Modal
          opened
          centered
          onClose={handleClose}
          title={dialog.project.archived ? '恢复项目' : '归档项目'}
          size="sm"
        >
          <Stack>
            <Text size="sm" className={classes.wrap}>
              {dialog.project.archived ? '恢复' : '归档'}「{dialog.project.name}
              」？此操作只更改项目列表，不会移动或删除文件。
            </Text>
            {error && <Alert color="red">{error}</Alert>}
            <Group justify="flex-end">
              <Button variant="default" onClick={handleClose} disabled={isBusy}>
                取消
              </Button>
              <Button
                loading={isBusy}
                onClick={() =>
                  void handleSave({
                    ...projectDraft(dialog.project),
                    archived: !dialog.project.archived,
                  })
                }
              >
                {dialog.project.archived ? '确认恢复' : '确认归档'}
              </Button>
            </Group>
          </Stack>
        </Modal>
      )}
    </Stack>
  );
  return (
    <Stack gap="md">
      <Group justify="space-between">
        <Title order={2} size="h3">
          我的项目
        </Title>
        {!locked && runs.data?.results && !accessDenied(query.error) && (
          <RunNotices userID={userID} onOpen={setRunDialog} onError={handleRequestError} />
        )}
        <Anchor component={Link} to="/" size="sm">
          ‹ 返回监控
        </Anchor>
      </Group>
      {locked && (
        <Alert color="orange">暂时无法确认账号。草稿仅保留在当前页面，重连后可继续编辑。</Alert>
      )}
      {!locked && query.isError && (
        <Alert
          color="orange"
          title={
            query.data && !accessDenied(query.error)
              ? '列表刷新失败，已保存的更改仍然有效'
              : '暂时无法读取项目'
          }
        >
          <Group justify="space-between">
            {workspaceError(query.error)}
            <Button variant="default" size="xs" onClick={() => void query.refetch()}>
              重试
            </Button>
          </Group>
        </Alert>
      )}
      {query.isPending ? (
        <Skeleton height={140} />
      ) : !query.data || accessDenied(query.error) ? null : !catalog ? (
        projectPanel
      ) : (
        <Tabs
          value={tab}
          onChange={(value) => {
            setTab(value);
            setStorageFilter({});
            setTransferID(undefined);
            setHistoryProject(undefined);
          }}
          keepMounted={false}
        >
          {!locked && (
            <Tabs.List mb="md" className={classes.tabs}>
              <Tabs.Tab value="projects">项目</Tabs.Tab>
              {showRuns && <Tabs.Tab value="runs">实验</Tabs.Tab>}
              <Tabs.Tab value="environments">环境</Tabs.Tab>
              <Tabs.Tab value="datasets">数据集</Tabs.Tab>
              <Tabs.Tab value="storage">存储</Tabs.Tab>
              <Tabs.Tab value="transfers">传输</Tabs.Tab>
            </Tabs.List>
          )}
          {!locked && !selected && tab !== 'storage' && tab !== 'runs' && tab !== 'transfers' && (
            <WorkspaceActivity userID={userID} onError={handleRequestError} />
          )}
          <Tabs.Panel value="runs">
            {!locked && (
              <RunsPanel
                query={runs}
                onOpen={setRunDialog}
                userID={userID}
                projects={projects}
                initialProject={historyProject}
                onHistory={setHistoryProject}
                onError={handleRequestError}
              />
            )}
          </Tabs.Panel>
          {runDialog && 'id' in runDialog && runDialog.detail ? (
            <RunInspector
              key={runDialog.id}
              id={runDialog.id}
              initialTasks={runDialog.tasks}
              userID={userID}
              projects={projects}
              locked={locked}
              query={runs}
              onError={handleRequestError}
              onOpen={setRunDialog}
              onClose={() => setRunDialog(null)}
            />
          ) : (
            runDialog && (
              <RunDialog
                selection={runDialog}
                userID={userID}
                projects={projects}
                locked={locked}
                query={runs}
                onClose={() => setRunDialog(null)}
                onError={handleRequestError}
                onSubmitted={() => {
                  setRunDialog(null);
                  setHistoryProject(undefined);
                  setTab('runs');
                }}
              />
            )
          )}
          <Tabs.Panel value="storage">
            {!locked && (
              <StoragePanel
                userID={userID}
                projects={projects}
                initialFilter={storageFilter}
                onViewTransfer={(id) => {
                  setTransferID(id);
                  setTab('transfers');
                }}
                onError={handleRequestError}
              />
            )}
          </Tabs.Panel>
          <Tabs.Panel value="transfers">
            {!locked && (
              <TransfersPanel
                userID={userID}
                runs={runs}
                selectedID={transferID}
                onReset={() => setTransferID(undefined)}
                onOpen={setRunDialog}
                onError={handleRequestError}
              />
            )}
          </Tabs.Panel>
          <Tabs.Panel value="projects">{projectPanel}</Tabs.Panel>
          {(['environments', 'datasets'] as const).map((kind) => (
            <Tabs.Panel value={kind} key={kind}>
              <ResourceList
                userID={userID}
                onError={handleRequestError}
                onDeleted={(result) => remember((value) => withoutResource(value, kind, result))}
                kind={kind}
                locked={locked}
                onStorage={(id) => {
                  setStorageFilter({
                    asset: (kind === 'datasets' ? 'dataset' : 'environment') + ':' + id,
                  });
                  setTab('storage');
                }}
                resources={catalog[kind]}
                projects={projects}
                onSave={handleSaveResource}
              />
            </Tabs.Panel>
          ))}
        </Tabs>
      )}
    </Stack>
  );
}
