import { screen, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, it, vi, expect } from 'vitest';
import { renderRoute } from '../../test/render';
import { makeNode } from '../../test/fixtures';
import { projectDraft } from '../../api/workspace';
import type { Job, Target } from '../../api/preparations';

afterEach(() => vi.unstubAllGlobals());

function fixture(online = true, storageOps = true) {
  const account = { id: 'account', username: 'owner', role: 'user' };
  const project = {
    ...projectDraft(null),
    id: 'demo',
    name: '测试项目',
    revision: 1,
    source_path: '/work/demo',
    target: { node_id: '', storage: '', gpu_uuid: '' } as Target,
  };
  const runner = online
    ? {
        name: 'dev',
        storage_ops: storageOps,
        nodes: [
          {
            node_id: 'gpu-01',
            alias: 'train',
            storage: [
              { mount: '/data1', path: '/data1/personal' },
              { mount: '/data2', path: '/data2/personal', uses: ['output'] },
            ],
          },
        ],
      }
    : null;
  const jobs: Job[] = [];
  const requests: Record<string, unknown>[] = [];
  vi.stubGlobal('fetch', async (url: string, opts: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    if (url.endsWith('/nodes'))
      return Response.json({
        nodes: [makeNode({ sample_status: 'fresh', processes_status: 'fresh' })],
      });
    expect(opts.headers).toMatchObject({ 'X-LabHerd-User': account.id });
    if (url.endsWith('/projects'))
      return Response.json({ projects: [project], datasets: [], environments: [] });
    if (opts.method === 'PUT') {
      const data = JSON.parse(String(opts.body));
      expect(data.revision).toBe(project.revision);
      project.target = data.target;
      project.revision++;
      return Response.json(project);
    }
    if (opts.method === 'POST') {
      const data = JSON.parse(String(opts.body));
      requests.push(data);
      const j: Job = {
        id: 'req' + requests.length,
        state: 'done',
        // The client clock may be well ahead of the Controller's clock.
        created_at: '2020-01-01T00:00:00.000Z',
        confirmable: data.action === 'preview',
        request: { ...data, dataset_path: '' },
        result: {
          message: '准备完成',
          storage: '/data1/personal',
          snapshot_bytes: 200,
          transfer_bytes: 10,
          added: 1,
          changed: 0,
          deleted: 0,
          changes: ['+ train.py'],
          digest: 'verified',
          gpu_free: true,
          usable_bytes: 500,
        },
      };
      if (data.preview_id) {
        const previous = jobs.find((item) => item.id === data.preview_id);
        if (previous) previous.confirmable = false;
      }
      jobs.unshift(j);
      return Response.json(j);
    }
    return Response.json({ runner, jobs });
  });
  renderRoute('/projects');
  return { project, requests };
}

it('pins a GPU by UUID, separates disk purposes and requires confirmation for the exact preview', async () => {
  const user = userEvent.setup();
  const { project, requests } = fixture();
  await user.click(await screen.findByText('准备代码'));
  const modal = within(await screen.findByRole('dialog'));
  await user.selectOptions(await modal.findByLabelText('目标节点'), 'gpu-01');
  const storage = modal.getByLabelText('代码存储目录');
  expect(within(storage).queryByText(/data2/)).toBeNull();
  await user.selectOptions(storage, '/data1/personal');
  await user.selectOptions(modal.getByLabelText('GPU'), 'GPU-2');
  await user.click(modal.getByText('分开选择其他存储位置'));
  await user.selectOptions(modal.getByLabelText('输出'), '/data2/personal');
  await user.click(modal.getByText('保存为默认目标'));
  expect(await modal.findByText(/默认目标已保存/)).toBeInTheDocument();
  expect(project.target).toEqual({
    node_id: 'gpu-01',
    gpu_uuid: 'GPU-2',
    storage: '/data1/personal',
    paths: { output: '/data2/personal' },
  });
  await user.click(modal.getByText('预览同步'));
  expect(await modal.findByText('+ train.py')).toBeInTheDocument();
  await user.selectOptions(modal.getByLabelText('GPU'), 'GPU-0');
  expect(modal.queryByText('开始同步')).toBeNull();
  await user.selectOptions(modal.getByLabelText('GPU'), 'GPU-2');
  await user.click(modal.getByText('开始同步'));
  expect(requests).toHaveLength(1);
  await user.click(modal.getByText('确认同步'));
  await waitFor(() =>
    expect(requests[1]).toMatchObject({
      action: 'sync',
      preview_id: 'req1',
      revision: 2,
      target: project.target,
    }),
  );
  await waitFor(() => expect(modal.queryByText('开始同步')).toBeNull());
});

it('allows checks but not code transfers with a legacy Runner', async () => {
  const user = userEvent.setup();
  const { requests } = fixture(true, false);
  await user.click(await screen.findByText('准备代码'));
  const modal = within(await screen.findByRole('dialog'));
  await user.selectOptions(await modal.findByLabelText('目标节点'), 'gpu-01');
  expect(modal.getByText(/请升级个人 Runner/)).toBeInTheDocument();
  expect(modal.getByRole('button', { name: '预览同步' })).toBeDisabled();
  await user.click(modal.getByText('检查环境'));
  await waitFor(() => expect(requests[0]).toMatchObject({ action: 'check' }));
});

it('shows an offline Runner without offering a write', async () => {
  const user = userEvent.setup();
  const { requests } = fixture(false);
  await user.click(await screen.findByText('准备代码'));
  expect(await screen.findByText('请在开发机启动个人 Runner')).toBeInTheDocument();
  expect(screen.queryByText('预览同步')).toBeNull();
  expect(requests).toHaveLength(0);
});
