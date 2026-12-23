import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { renderRoute } from '../../test/render';
import { projectDraft } from '../../api/workspace';
import type { TransferProgress } from '../../api/preparations';

afterEach(() => vi.unstubAllGlobals());

const target = { node_id: 'gpu', storage: '/disk', gpu_uuid: '' };
const project = { ...projectDraft(null), name: '基线', source_path: '/code', id: 'p', target };
const transfer: TransferProgress = {
  stage: 'transfer',
  total_bytes: 2048,
  bytes: 1024,
  total_files: 4,
  files: 1,
};

function setup(action: string, progress?: TransferProgress, state = 'running') {
  const storage = action === 'copy';
  const source = storage
    ? {
        storage_work: {
          from: { kind: 'environment', name: 'torch', node_id: 'dev', mount: '/data' },
        },
      }
    : { project_id: 'p', project_name: project.name };
  const job = {
    id: 'one',
    request: { action, target, ...source },
    progress,
    state,
    created_at: '2026-01-01T10:00:00Z',
  };
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session'))
      return Response.json({ enabled: true, user: { id: 'u', role: 'user', username: 'dev' } });
    if (url.endsWith('/nodes')) return Response.json({ nodes: [] });
    expect(options.headers).toMatchObject({ 'X-LabHerd-User': 'u' });
    if (url.endsWith('/projects'))
      return Response.json({ projects: [project], datasets: [], environments: [] });
    if (url.endsWith('/storage'))
      return Response.json({ assets: [], locations: [], busy: true, last_job: job, runner: null });
    return Response.json({ jobs: [job], runner: null });
  });
  renderRoute('/projects');
  return userEvent.setup();
}

it('keeps a real copy visible on project, environment and storage tabs', async () => {
  const user = setup('copy', transfer);
  expect(await screen.findByText('复制 · 环境 · torch')).toBeVisible();
  expect(screen.getByText('dev /data → gpu /disk')).toBeVisible();
  expect(screen.getByText('1.0K / 2.0K · 1 / 4 个文件')).toBeVisible();
  for (const name of ['环境', '数据集', '存储']) {
    await user.click(screen.getByRole('tab', { name }));
    expect(await screen.findByRole('progressbar', { name: '文件传输进度' })).toHaveAttribute(
      'aria-valuenow',
      '50',
    );
  }
});

it('shows code sync in its dialog and does not report success during verification', async () => {
  const user = setup('sync', {
    ...transfer,
    stage: 'verify',
    bytes: 2048,
    total_files: 0,
    files: 0,
  });
  await user.click(await screen.findByRole('button', { name: '同步代码' }));
  const dialog = within(await screen.findByRole('dialog'));
  expect(await dialog.findByText('校验目标文件')).toBeVisible();
  expect(dialog.getByText(/不会启动训练/)).toBeVisible();
  expect(dialog.queryByText('已完成')).toBeNull();
  expect(dialog.queryByRole('progressbar')).toBeNull();
});
it('shows just the phase if there is no measurable total or an older runner', async () => {
  setup('copy');
  expect(await screen.findByText('Runner 正在执行')).toBeVisible();
  expect(screen.queryByRole('progressbar')).toBeNull();
});
it('never implies that a queued job has started', async () => {
  setup('sync', undefined, 'queued');
  expect(await screen.findByText('等待 Runner 领取')).toBeVisible();
  expect(screen.queryByRole('progressbar')).toBeNull();
});
