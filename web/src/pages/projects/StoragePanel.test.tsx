import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { renderRoute } from '../../test/render';
import { projectDraft } from '../../api/workspace';

const account = { id: 'owner', username: 'tester', role: 'user' };
const dataset = { id: 'a', name: '图片', path: '/data/img', revision: 2, archived: false };
const active = {
  ...projectDraft(null),
  id: 'one',
  name: '试验',
  source_path: '/dev/test',
  dataset_id: dataset.id,
  dataset_path: dataset.path,
  revision: 3,
};
const archived = { ...active, id: 'two', name: '旧项目', archived: true };
const original = {
  id: 'original',
  asset_id: 'a',
  kind: 'dataset',
  node_id: 'dev',
  path: dataset.path,
  mount: '/data',
  root: '',
  bytes: 123,
  files: 1,
};
const replica = {
  ...original,
  id: 'replica',
  node_id: 'worker',
  root: '/large/cache',
  mount: '/large',
  path: '/large/cache/managed',
  copy_id: '123',
};
const refs = [active, archived];
const view = {
  runner: {
    name: 'desk',
    storage_ops: true,
    nodes: [
      {
        node_id: 'worker',
        alias: 'gpu',
        storage: [
          { path: '/ssd', mount: '/ssd', uses: ['code'] },
          { path: '/dest', mount: '/data', uses: ['dataset'] },
        ],
      },
    ],
  },
  assets: [{ ...dataset, kind: 'dataset', asset_id: 'a', source: dataset.path, projects: refs }],
  locations: [original, replica, { ...replica, id: 'lost', node_id: 'lost', unverified: true }],
  errors: { lost: 'SSH 连接中断' },
  busy: false,
};

afterEach(() => vi.unstubAllGlobals());

function setup(loseRefresh = false, transfers = false, existing = false) {
  let removed = false;
  let cleaned = false;
  const submitted: Record<string, unknown>[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    expect(options.headers).toMatchObject({ 'X-LabHerd-User': 'owner' });
    if (url.endsWith('/projects') && removed && loseRefresh) throw new Error('offline');
    if (url.endsWith('/projects'))
      return Response.json({
        projects: removed ? refs.map((p) => ({ ...p, dataset_id: '', dataset_path: '' })) : refs,
        datasets: removed ? [] : [dataset],
        environments: [],
      });
    if (url.endsWith('/preparations?latest=1'))
      return Response.json({ jobs: [], runner: view.runner });
    if (url.endsWith('/preparations?transfers=1'))
      return Response.json({
        runner: { ...view.runner, transfers },
        jobs: [
          {
            id: 'existing-job',
            state: 'paused',
            resumable: true,
            request: {
              action: 'copy',
              storage_work: { from: { ...original, name: dataset.name } },
              target: { node_id: 'worker', storage: '/dest' },
            },
            created_at: '2026-02-20T12:00:00Z',
          },
        ],
      });
    if (url.endsWith('/storage') && options.method !== 'POST')
      return Response.json({
        ...view,
        locations: cleaned ? [original] : view.locations,
        runner: { ...view.runner, transfers },
      });
    const body = JSON.parse(String(options.body));
    submitted.push(body);
    if (body.action === 'clean' && body.confirm === 'checked') cleaned = true;
    if (url.endsWith('/datasets/a/delete')) {
      removed = body.confirm === 'unlink';
      return Response.json({
        resource: dataset,
        projects: refs,
        confirm: 'unlink',
        deleted: removed,
      });
    }
    return Response.json(
      body.confirm
        ? { id: 'job' }
        : {
            ...body,
            projects: refs,
            from: replica,
            confirm: 'checked',
            ...(existing && { existing_job_id: 'existing-job', existing_state: 'paused' }),
          },
    );
  });
  renderRoute('/projects');
  return { submitted, user: userEvent.setup() };
}

it('filters locations from a project, keeps originals read-only and previews a move', async () => {
  const { user, submitted } = setup();
  await user.click(await screen.findByRole('button', { name: '查看分布' }));
  expect(await screen.findByLabelText('关联项目')).toHaveValue('one');
  expect(screen.getByText('SSH 连接中断')).toBeInTheDocument();
  expect(screen.getAllByRole('button', { name: '复制' })).toHaveLength(2);
  expect(screen.getAllByRole('button', { name: '清理' })).toHaveLength(1);
  await user.selectOptions(screen.getByLabelText('服务器'), 'dev');
  expect(screen.queryByRole('button', { name: '移动' })).toBeNull();
  await user.selectOptions(screen.getByLabelText('服务器'), 'worker');
  await user.click(screen.getByRole('button', { name: '移动' }));
  const modal = within(await screen.findByRole('dialog'));
  expect(modal.queryByText(/ssd/)).toBeNull();
  expect(modal.queryByLabelText('文件接收方式')).toBeNull();
  await user.selectOptions(
    modal.getByLabelText('目标服务器、挂载点和目录'),
    JSON.stringify(['worker', '/dest']),
  );
  await user.click(modal.getByText('预览移动'));
  expect(await modal.findByText(/旧项目（已归档）/)).toBeInTheDocument();
  expect(submitted).toEqual([{ action: 'move', id: 'replica', node_id: 'worker', root: '/dest' }]);
  await user.click(modal.getByText('确认移动'));
  expect(submitted[1]).toEqual({ ...submitted[0], confirm: 'checked' });
});

it('previews and confirms the selected memory buffer without offering a training mount for copies', async () => {
  const { user, submitted } = setup(false, true);
  await user.click(await screen.findByRole('tab', { name: '存储' }));
  await user.selectOptions(await screen.findByLabelText('服务器'), 'dev');
  await user.click(screen.getByRole('button', { name: '复制' }));
  const modal = within(await screen.findByRole('dialog'));
  await user.selectOptions(
    modal.getByLabelText('目标服务器、挂载点和目录'),
    JSON.stringify(['worker', '/dest']),
  );
  const cache = modal.getByLabelText('文件接收方式');
  expect(cache).toHaveValue('');
  expect(within(cache).queryByText('优先从内存启动')).toBeNull();
  await user.selectOptions(cache, 'tmpfs');
  await user.click(modal.getByText('预览复制'));
  expect(await modal.findByText(/内存不足时直接用所选磁盘/)).toBeVisible();
  await user.click(await modal.findByText('确认复制'));
  expect(submitted[0]).toEqual({
    action: 'copy',
    id: 'original',
    node_id: 'worker',
    root: '/dest',
    cache: 'tmpfs',
  });
  expect(submitted[1]).toEqual({ ...submitted[0], confirm: 'checked' });
});

it('resets the server filter when the last copy leaves that server', async () => {
  const { user } = setup();
  await user.click(await screen.findByRole('button', { name: '查看分布' }));
  await user.selectOptions(await screen.findByLabelText('服务器'), 'worker');
  await user.click(screen.getByRole('button', { name: '清理' }));
  await user.click(screen.getByText('预览清理'));
  await user.click(await screen.findByText('确认清理'));
  expect(await screen.findByText('只读原件')).toBeInTheDocument();
  expect(screen.getByLabelText('服务器')).toHaveValue('');
  expect(screen.queryByText('暂无匹配资源')).toBeNull();
});

it('opens the matching paused transfer from a storage preview without creating or resuming anything', async () => {
  const { user, submitted } = setup(false, true, true);
  await user.click(await screen.findByRole('tab', { name: '存储' }));
  await user.selectOptions(await screen.findByLabelText('服务器'), 'dev');
  await user.click(screen.getByRole('button', { name: '复制' }));
  const modal = within(await screen.findByRole('dialog'));
  await user.selectOptions(
    modal.getByLabelText('目标服务器、挂载点和目录'),
    JSON.stringify(['worker', '/dest']),
  );
  await user.click(modal.getByText('预览复制'));
  expect(await modal.findByText(/已有相同任务 #existing · 已暂停/)).toBeVisible();
  expect(modal.queryByText('确认复制')).toBeNull();
  await user.click(modal.getByText('查看已有任务'));
  expect(await screen.findByText('查看任务 · #existing')).toBeVisible();
  expect(screen.getByRole('button', { name: '恢复' })).toBeEnabled();
  expect(submitted).toHaveLength(1);
});

it('previews all projects before removing a registration, then refreshes the catalog', async () => {
  const { user, submitted } = setup();
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  await user.click(screen.getByRole('button', { name: '删除登记' }));
  const modal = within(await screen.findByRole('dialog'));
  expect(modal.getByText(/旧项目（已归档）/)).toBeInTheDocument();
  expect(submitted).toEqual([{}]);
  await user.click(modal.getByText('确认删除登记'));
  await waitFor(() => expect(screen.queryByRole('button', { name: '删除登记' })).toBeNull());
  expect(submitted).toEqual([{}, { confirm: 'unlink' }]);
  await user.click(screen.getByRole('tab', { name: '项目' }));
  expect(screen.queryByText('数据集 · 图片')).toBeNull();
});

it('keeps a confirmed removal visible when the next refresh fails', async () => {
  const { user } = setup(true);
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  await user.click(screen.getByRole('button', { name: '删除登记' }));
  await user.click(await screen.findByText('确认删除登记'));
  expect(await screen.findByText(/列表刷新失败/)).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '删除登记' })).toBeNull();
  await user.click(screen.getByRole('tab', { name: '项目' }));
  expect(screen.queryByText('数据集 · 图片')).toBeNull();
  expect(screen.queryByText('/data/img')).toBeNull();
});

it('opens only the selected dataset and explains a file copy before any write', async () => {
  const { user, submitted } = setup();
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  await user.click(screen.getByRole('button', { name: '查看分布' }));
  expect(await screen.findByText('数据集 · 图片')).toBeVisible();
  await user.click(screen.getByText('3 个位置 · 2 个托管副本'));
  expect(screen.getByText('只读原件')).not.toBeVisible();
  await user.click(screen.getByText('3 个位置 · 2 个托管副本'));
  await user.click(screen.getAllByRole('button', { name: '复制' })[0]!);
  const form = within(await screen.findByRole('dialog'));
  expect(form.getByText(/校验新副本并保留来源/)).toBeVisible();
  expect(form.getByText(/来源 · dev · \/data\/img/)).toBeVisible();
  expect(submitted).toEqual([]);
  expect(form.queryByText('确认复制')).toBeNull();
});
