import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import type { Job, Runner } from '../../api/preparations';
import type { Run } from '../../api/runs';
import { renderRoute } from '../../test/render';

afterEach(() => vi.unstubAllGlobals());

const target = { node_id: 'worker', storage: '/ssd/jobs', gpu_uuid: '', cache: 'tmpfs' } as const;
const runner: Runner = { name: 'desk', transfers: true, storage_ops: true, nodes: [] };
const copy: Job = {
  id: '12345678-1234-1234-1234-123456789012',
  state: 'running',
  resumable: true,
  attempt: 3,
  created_at: '2026-01-01T10:00:00Z',
  request: {
    action: 'copy',
    project_id: '',
    revision: 0,
    target,
    dataset_path: '',
    storage_work: {
      from: { node_id: 'dev', mount: '/data', path: '/data/photos', name: '动物', kind: 'dataset' },
    },
  },
  progress: {
    stage: 'receive',
    bytes: 4096,
    total_bytes: 8192,
    files: 1,
    total_files: 2,
    reused_bytes: 1024,
    bytes_per_second: 2048,
  },
};

async function setup(initial = copy, worker: Runner | null = runner, experiments: Run[] = []) {
  const view = { job: initial, runner: worker, reject: false, failRead: false };
  const submitted: string[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session'))
      return Response.json({ enabled: true, user: { id: 'owner', username: 'dev', role: 'user' } });
    if (url.endsWith('/nodes')) return Response.json({ nodes: [] });
    expect(options.headers).toMatchObject({ 'X-LabHerd-User': 'owner' });
    if (url.endsWith('/projects'))
      return Response.json({ projects: [], environments: [], datasets: [] });
    if (url.endsWith('/runs')) return Response.json({ runner: worker, runs: experiments });
    if (url.endsWith('/preparations?latest=1')) return Response.json({ runner: worker, jobs: [] });
    if (url.endsWith('/preparations?transfers=1')) {
      expect(options.cache).toBe('no-store');
      if (view.failRead) return Response.json({ error: '暂时无法读取' }, { status: 503 });
      return Response.json({ runner: view.runner, jobs: [view.job] });
    }
    expect(options.method).toBe('POST');
    expect(options.headers).toMatchObject({ 'X-LabHerd-Request': 'workspace' });
    expect(JSON.parse(String(options.body))).toEqual({ attempt: view.job.attempt });
    submitted.push(url);
    if (view.reject) {
      view.job = { ...view.job, state: 'done', progress: undefined };
      return Response.json({ error: '任务状态已变化' }, { status: 409 });
    }
    if (url.endsWith('/pause')) view.job = { ...view.job, control: 'pause' };
    if (url.endsWith('/resume')) view.job = { ...view.job, state: 'queued' };
    if (url.endsWith('/cancel')) view.job = { ...view.job, control: 'cancel' };
    return Response.json(view.job);
  });
  renderRoute('/projects');
  const user = userEvent.setup();
  await user.click(await screen.findByRole('tab', { name: '传输' }));
  await screen.findByText('文件传输');
  return { user, view, submitted };
}

it('reports real transfer speed, includes reused bytes once, and waits for a pause acknowledgement', async () => {
  const { user, view, submitted } = await setup();
  expect(screen.getByText('dev /data → worker /ssd/jobs')).toBeVisible();
  expect(screen.getByText('目标机接收中 · 50%')).toBeVisible();
  expect(screen.getByText('已复用 1.0K')).toBeVisible();
  expect(screen.getByText('2.0 KiB/s')).toBeVisible();
  expect(screen.getByText('预计 2 秒后传完')).toBeVisible();
  const pause = screen.getByRole('button', { name: '暂停' });
  pause.focus();
  await user.keyboard('{Enter}');
  const dialog = within(await screen.findByRole('dialog'));
  expect(dialog.getByText(/来源 · dev · \/data\/photos/)).toBeVisible();
  expect(dialog.getByText(/目标 · worker · \/ssd\/jobs/)).toBeVisible();
  expect(dialog.getByText(/临时内存盘/)).toBeVisible();
  expect(submitted).toHaveLength(0);
  await user.click(dialog.getByText('确认暂停'));
  expect(await screen.findByText('等待暂停')).toBeVisible();
  expect(screen.queryByRole('button', { name: '恢复' })).toBeNull();
  expect(screen.queryByRole('button', { name: '取消传输' })).toBeNull();
  view.job = { ...copy, state: 'paused' };
  await user.click(screen.getByRole('button', { name: '刷新' }));
  expect(await screen.findByText('已暂停')).toBeVisible();
  expect(screen.queryByText(/KiB\/s/)).toBeNull();
  await user.click(screen.getByRole('button', { name: '恢复' }));
  await user.click(await screen.findByText('确认恢复'));
  expect(await screen.findByText('等待 Runner 领取')).toBeVisible();
  expect(submitted).toEqual(
    ['pause', 'resume'].map((action) => '/api/v1/workspace/jobs/' + copy.id + '/' + action),
  );
});

it('requires an online transfer-capable runner to resume but accepts a pending cleanup while offline', async () => {
  const { user, submitted } = await setup({ ...copy, state: 'failed' }, null);
  expect(screen.getByRole('button', { name: '恢复' })).toBeDisabled();
  await user.click(screen.getByRole('button', { name: '取消传输' }));
  const dialog = within(await screen.findByRole('dialog'));
  expect(dialog.getByText(/保留原件和已发布的副本/)).toBeVisible();
  await user.click(dialog.getByText('确认取消传输'));
  expect(await screen.findByText('等待取消')).toBeVisible();
  expect(submitted).toEqual(['/api/v1/workspace/jobs/' + copy.id + '/cancel']);
});

it('does not let a replacement legacy runner resume or discard an older partial copy', async () => {
  await setup({ ...copy, state: 'paused' }, { ...runner, transfers: false });
  expect(screen.getByRole('button', { name: '恢复' })).toBeDisabled();
  expect(screen.getByRole('button', { name: '取消传输' })).toBeDisabled();
  expect(screen.getByText(/当前 Runner 不支持断点续传/)).toBeVisible();
});

it.each(['received', 'verify', 'memory', 'persist', 'publish', 'clean', 'scan'] as const)(
  'does not interrupt a move in the %s stage',
  async (stage) => {
    await setup({
      ...copy,
      request: { ...copy.request, action: 'move' },
      progress: { ...copy.progress!, stage },
    });
    expect(screen.getByRole('button', { name: '暂停' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '取消传输' })).toBeDisabled();
    expect(screen.getByText(/目标机已接管后续处理/)).toBeVisible();
  },
);

it.each(['failed', 'paused'] as const)(
  'can resume or cancel a %s copy after a late progress update',
  async (state) => {
    await setup({ ...copy, state, progress: { ...copy.progress!, stage: 'persist' } });
    expect(screen.getByRole('button', { name: '恢复' })).toBeEnabled();
    expect(screen.getByRole('button', { name: '取消传输' })).toBeEnabled();
    expect(screen.queryByText(/目标机已接管后续处理/)).toBeNull();
  },
);

it('keeps the last snapshot read-only while disconnected and drops its stale rate', async () => {
  const { user, view, submitted } = await setup();
  view.failRead = true;
  await user.click(screen.getByRole('button', { name: '刷新' }));
  expect(await screen.findByText(/以下为上次记录/)).toBeVisible();
  expect(screen.getByText('上次进度 · 目标机接收中 · 50%')).toBeVisible();
  expect(screen.queryByText('2.0 KiB/s')).toBeNull();
  expect(screen.getByRole('button', { name: '暂停' })).toBeDisabled();
  expect(screen.getByRole('button', { name: '取消传输' })).toBeDisabled();
  expect(submitted).toHaveLength(0);
});

it('does not present received data as published or interrupt its independent receiver', async () => {
  await setup({
    ...copy,
    progress: { ...copy.progress!, stage: 'received', bytes: 8192 },
  });
  expect(screen.getByText('目标机已收齐，等待校验和落盘')).toBeVisible();
  expect(screen.queryByRole('progressbar')).toBeNull();
  expect(screen.queryByText('已完成')).toBeNull();
  expect(screen.getByRole('button', { name: '暂停' })).toBeDisabled();
  expect(screen.getByRole('button', { name: '取消传输' })).toBeDisabled();
});

it('refreshes after a competing action', async () => {
  const { user, view } = await setup();
  view.reject = true;
  await user.click(screen.getByRole('button', { name: '暂停' }));
  await user.click(await screen.findByText('确认暂停'));
  expect(await screen.findByText('已完成')).toBeVisible();
  expect(screen.getByText('任务状态已变化')).toBeVisible();
  await waitFor(() => expect(screen.queryByRole('button', { name: '暂停' })).toBeNull());
});

it('only retries cleanup when cancellation failed after the worker started discarding chunks', async () => {
  const { user, submitted } = await setup({ ...copy, state: 'failed', cleanup: true });
  expect(screen.queryByRole('button', { name: '恢复' })).toBeNull();
  await user.click(screen.getByRole('button', { name: '重试清理' }));
  await user.click(await screen.findByText('确认重试清理'));
  expect(await screen.findByText('等待取消')).toBeVisible();
  expect(submitted).toEqual(['/api/v1/workspace/jobs/' + copy.id + '/cancel']);
});

it('keeps legacy jobs read-only and shows preparation of an experiment alongside code sync', async () => {
  const sync: Job = {
    ...copy,
    resumable: undefined,
    request: {
      ...copy.request,
      storage_work: undefined,
      action: 'sync',
      source_path: '/dev/code',
      project_name: '基线',
    },
  };
  await setup(sync, { ...runner, transfers: undefined }, [
    {
      id: 'some-run',
      state: 'preparing',
      created_at: copy.created_at,
      updated_at: copy.created_at,
      work: {
        project_name: '实验 A',
        project_id: 'one',
        source_path: '/dev/code',
        output_path: '/out',
        revision: 1,
        target,
        dataset_path: '/dev/input',
      },
      progress: { ...copy.progress!, stage: 'persist' },
    },
  ]);
  expect(screen.getByText('代码同步 · 基线')).toBeVisible();
  expect(await screen.findByText('实验准备 · 实验 A · #some-run')).toBeVisible();
  expect(screen.getByText('正在写入所选磁盘 · 50%')).toBeVisible();
  expect(screen.getByText('预计 2 秒后写入完成')).toBeVisible();
  expect(screen.queryByRole('button', { name: '暂停' })).toBeNull();
  expect(screen.queryByRole('button', { name: '取消传输' })).toBeNull();
});
