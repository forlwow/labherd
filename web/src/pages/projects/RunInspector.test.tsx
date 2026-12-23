import { onlineManager } from '@tanstack/react-query';
import { act, screen, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import type { Run, RunList } from '../../api/runs';
import type { FileRead, Operation, ResultTask } from '../../api/results';
import { projectDraft } from '../../api/workspace';
import { makeNode } from '../../test/fixtures';
import { renderRoute } from '../../test/render';

afterEach(() => vi.unstubAllGlobals());
const id = 'bbba45fc-1133-4010-a452-b371116e8908';
const target = { node_id: 'gpu-01', gpu_uuid: 'GPU-2', storage: '/scratch' };
const project = {
  ...projectDraft(null),
  id: 'p',
  revision: 4,
  name: '基线项目',
  source_path: '/code',
  target,
};
const date = '2026-02-20T13:30:00Z';
const plan = {
  argv: ['train', '--name', 'two words', "x'y", ''],
  image: 'demo',
  image_id: 'demo-id',
  digest: 'original',
  snapshot_id: 'snapshot',
  output_path: '/scratch/output',
  snapshot_bytes: 64,
  transfer_bytes: 0,
  code_transfer_bytes: 0,
  inputs: [],
};
const base: Run = {
  id,
  confirmed: true,
  state: 'running',
  name: 'baseline',
  note: 'test note',
  plan,
  work: { ...project, project_name: project.name, project_id: 'p' },
  started_at: date,
  created_at: date,
  updated_at: date,
  last_output_at: date,
  diagnosis: {
    kind: 'oom',
    summary: 'CUDA 内存提示',
    evidence: 'Fallback used: CUDA out of memory',
  },
};
function setup(initial: Partial<Run> = {}) {
  const user = userEvent.setup();
  const run = { ...base, ...initial };
  const view: RunList = {
    results: true,
    runner: {
      name: 'developer',
      results: true,
      execution: true,
      nodes: [{ ...target, alias: 'gpu', storage: [{ path: '/scratch', mount: '/scratch' }] }],
    },
    runs: [run],
  };
  const calls: { url: string; body: Record<string, unknown> }[] = [];
  const info = { kind: 'file', name: 'results.csv', size: 30, version: 'a', modified: date };
  const image = { ...info, name: 'image.png', size: 3 };
  const records: ResultTask[] = [];
  const notices = {
    unread: 1,
    notifications: [
      {
        id: 'e',
        kind: 'run_unknown',
        message: '提醒消息',
        run_id: id,
        created_at: date,
        read: false,
      },
    ],
  };
  const state = { hasCombined: true, first: true, changed: false, conflicts: 0, offline: false };
  vi.stubGlobal('fetch', async (url: string, opts: RequestInit) => {
    const path = url.split('workspace/').at(-1)!;
    if (path === 'session')
      return Response.json({ enabled: true, user: { id: 'u', role: 'user', username: 'dev' } });
    if (url.endsWith('/nodes'))
      return Response.json({
        nodes: [makeNode({ sample_status: 'fresh', processes_status: 'fresh' })],
      });
    expect(opts.headers).toMatchObject({ 'X-LabHerd-User': 'u' });
    const body = opts.body ? JSON.parse(String(opts.body)) : {};
    if (opts.body) expect(opts.headers).toMatchObject({ 'X-LabHerd-Request': 'workspace' });
    calls.push({ url: path, body });
    if (path === 'projects')
      return Response.json({ projects: [project], environments: [], datasets: [] });
    if (path.startsWith('preparations')) return Response.json({ jobs: [] });
    if (path === 'runs') return Response.json(view);
    if (path.startsWith('runs?'))
      return Response.json({ ...view, more: path.includes('offset=0') });
    if (path === 'runs/' + id) return Response.json(run);
    if (path === 'runs/' + id + '/edit') return Response.json(Object.assign(run, body));
    if (path === 'runs/preview') {
      const preview: Run = {
        ...run,
        id: 'next',
        name: body.name,
        confirmed: false,
        state: 'ready',
        plan: { ...plan, digest: 'other' },
      };
      view.runs = [preview, run];
      return Response.json(preview);
    }
    if (path === 'notifications') return Response.json(notices);
    if (path === 'notifications/read') {
      notices.notifications[0]!.read = true;
      notices.unread = 0;
      return Response.json(notices);
    }
    if (path === 'results?run_id=' + id) return Response.json({ tasks: records });
    if (path.startsWith('results/') && path.endsWith('/confirm')) {
      const task = records.find((t) => path === 'results/' + t.id + '/confirm')!;
      task.state = 'running';
      task.progress = { stage: 'transfer', bytes: 10, total_bytes: 20, files: 0, total_files: 1 };
      return Response.json(task);
    }
    if (path === 'runs/' + id + '/results') {
      const request: Operation | FileRead = body;
      const task = {
        id: 'task-' + records.length,
        state: 'done',
        run_id: id,
        request,
        updated_at: date,
      };
      if (request.action === 'clean' || request.action === 'pull') {
        const pending: ResultTask = {
          ...task,
          request,
          state: 'ready',
          result: {
            version: 'v',
            bytes: 20,
            files: 1,
            destination: '/dev/results',
            conflicts: state.conflicts,
          },
        };
        records.unshift(pending);
        return Response.json(pending);
      }
      if (request.action === 'files')
        return Response.json({
          ...task,
          result: { entries: [info, image, { ...info, name: 'model.pth' }] },
        });
      if (request.action === 'stat')
        return Response.json({
          ...task,
          result: { entry: request.path === 'image.png' ? image : { ...info, name: request.path } },
        });
      if (state.offline) return Response.json({ error: '暂时无法访问' }, { status: 503 });
      if (!state.hasCombined && request.path === 'combined.log')
        return Response.json({ ...task, state: 'failed', error: 'No such file or directory' });
      const text =
        request.path === 'combined.log'
          ? state.changed
            ? 'rotated'
            : request.cursor
              ? 'after'
              : 'before'
          : request.path === 'image.png'
            ? 'abc'
            : request.path === 'results.csv'
              ? 'loss,step\n2.3,1'
              : request.path;
      return Response.json({
        ...task,
        result: {
          data: btoa(text),
          cursor: 'c',
          entry: info,
          reset: state.changed,
          next_offset: (state.changed ? 0 : (request.offset ?? 0)) + text.length,
          eof: true,
        },
      });
    }
    return Response.json({ error: 'Unexpected ' + path }, { status: 400 });
  });
  renderRoute('/projects');
  async function open() {
    await user.click(await screen.findByRole('tab', { name: '实验' }));
    await user.click(await screen.findByText('实验详情'));
    return within(await screen.findByRole('dialog'));
  }
  return { user, run, view, calls, open, records, state };
}

it('keeps the observed state with a warning, follows from a byte cursor after disconnection and resets on rotation', async () => {
  const { user, open, calls, state } = setup();
  const panel = await open();
  expect(await panel.findByText('before')).toBeVisible();
  expect(panel.getByText('运行中')).toBeVisible();
  expect(panel.getByText(/当前整卡利用率/)).toBeVisible();
  expect(panel.getByText(/Fallback used/)).toBeVisible();
  await user.click(panel.getByText('暂停跟随'));
  expect(panel.getByText('继续跟随')).toBeEnabled();
  act(() => onlineManager.setOnline(false));
  try {
    expect(screen.queryByText('before')).toBeNull();
  } finally {
    act(() => onlineManager.setOnline(true));
  }
  expect(await screen.findByText('beforeafter')).toBeVisible();
  expect(calls.some((c) => c.body.cursor === 'c' && c.body.offset === 6)).toBe(true);
  state.changed = true;
  await user.click(screen.getByText('刷新'));
  expect(await screen.findByText('rotated')).toBeVisible();
  expect(screen.queryByText('beforeafter')).toBeNull();
  expect(screen.getByText(/文件已被替换/)).toBeVisible();
});

it('reads both streams if a legacy experiment has no combined log', async () => {
  const { open, state } = setup();
  state.hasCombined = false;
  const dialog = await open();
  expect(await dialog.findByText('stdout.log')).toBeVisible();
  expect(await dialog.findByText('stderr.log')).toBeVisible();
});

it('previews files without writing, checks conflicts, and requires a second bound pull preview for overwrite', async () => {
  const { user, open, calls, state } = setup();
  const panel = await open();
  await user.click(panel.getByRole('tab', { name: '文件' }));
  await user.click(await panel.findByText('results.csv'));
  expect(await panel.findByText(/2.3,1/)).toBeVisible();
  await user.click(panel.getByText('返回文件列表'));
  await user.click(await panel.findByText('image.png'));
  expect(await panel.findByRole('img')).toHaveAttribute('src', 'data:image/png;base64,YWJj');
  await user.click(panel.getByText('返回文件列表'));
  await user.click(await panel.findByText('model.pth'));
  expect(await panel.findByText(/二进制/)).toBeVisible();
  expect(calls.some((c) => c.body.path === 'model.pth' && c.body.action === 'read')).toBe(false);
  expect(calls.some((c) => c.body.action === 'pull')).toBe(false);
  state.conflicts = 1;
  await user.click(panel.getByRole('button', { name: '取回此文件 model.pth' }));
  await user.click(await panel.findByText('重新预览覆盖范围'));
  expect(await panel.findByText('确认覆盖并取回')).toBeVisible();
  expect(calls.filter((c) => c.body.action === 'pull').map((c) => c.body.overwrite)).toEqual([
    undefined,
    true,
  ]);
  expect(calls.some((c) => c.url.endsWith('/confirm'))).toBe(false);
  await user.click(panel.getByText('确认覆盖并取回'));
  expect(await panel.findByRole('progressbar')).toHaveAttribute('aria-valuenow', '50');
  expect(calls.some((c) => c.url === 'results/task-1/confirm')).toBe(true);
  await user.click(panel.getByRole('tab', { name: '取回与清理' }));
  expect(panel.queryByText('预览可释放空间')).toBeNull();
});

it('separates failed transfers from training outcome and never reuses an old approval to retry or clean', async () => {
  const { user, open, calls, records } = setup({
    state: 'succeeded',
    exit_code: 0,
    finished_at: date,
  });
  records.push({
    id: 'old',
    run_id: id,
    updated_at: date,
    state: 'failed',
    request: { action: 'pull', area: 'output', path: 'file', overwrite: true },
    error: '传输中断',
  });
  const panel = await open();
  await user.click(panel.getByRole('tab', { name: '取回与清理' }));
  expect(await panel.findByText('传输中断')).toBeVisible();
  expect(panel.getByText('退出码 0')).toBeVisible();
  await user.click(await panel.findByText('重试预览'));
  await panel.findByText('确认取回开发机');
  expect(calls.find((c) => c.body.action === 'pull')?.body).toEqual({
    action: 'pull',
    area: 'output',
    path: 'file',
  });
  await user.click(panel.getByText('暂不执行'));
  await user.click(panel.getByText('预览可释放空间'));
  expect(await panel.findByText(/永久移除/)).toBeVisible();
  expect(calls.some((c) => c.url.endsWith('/confirm'))).toBe(false);
  await user.click(panel.getByText('确认清理临时空间'));
  await waitFor(() => expect(calls.some((c) => c.url === 'results/task-2/confirm')).toBe(true));
});

it('pages by project, edits metadata and resubmits an untouched argument vector for a fresh preview', async () => {
  const { user, calls, run } = setup();
  await user.click(await screen.findByText('实验历史'));
  await user.type(await screen.findByLabelText('搜索实验'), 'base');
  await user.click(screen.getByText('应用筛选'));
  await user.click(await screen.findByText('下一页'));
  expect(
    calls.some(
      (c) =>
        c.url.includes('project_id=p') && c.url.includes('offset=12') && c.url.includes('q=base'),
    ),
  ).toBe(true);
  await user.click(await screen.findByText('查看 #bbba45fc'));
  const detail = within(await screen.findByRole('dialog'));
  await user.click(detail.getByRole('tab', { name: '名称与备注' }));
  await user.type(detail.getByLabelText('实验名称'), '-2');
  run.note = 'concurrent update from CLI';
  await user.click(detail.getByText('保存名称与备注'));
  await waitFor(() => expect(detail.getByLabelText('实验备注')).toHaveValue(run.note));
  expect(calls.find((c) => c.url.endsWith('/edit'))?.body).toEqual({ name: 'baseline-2' });
  expect(run.note).toBe('concurrent update from CLI');
  await user.click(detail.getByText('复制参数重跑'));
  expect(await screen.findByLabelText('实验名称')).toHaveValue('baseline-2');
  await user.click(screen.getByText('预览运行'));
  expect(await screen.findByText(/输入版本与原实验不同/)).toBeVisible();
  expect(calls.find((c) => c.url === 'runs/preview')?.body).toEqual({
    name: 'baseline-2',
    project_id: 'p',
    revision: 4,
    target,
    argv: plan.argv,
    hold: false,
  });
});

it('marks a notification and opens the correct historical run even when it left the recent list', async () => {
  const { user, view, calls } = setup();
  view.runs = [];
  view.runner = null;
  await user.click(await screen.findByText(/实验通知 · 1 未读/));
  await user.click(await screen.findByText('标为已读'));
  expect(calls.find((c) => c.url === 'notifications/read')?.body).toEqual({ id: 'e' });
  await user.click(await screen.findByText('查看 #bbba45fc'));
  expect(await screen.findByText(/暂时无法访问远端结果/)).toBeVisible();
  expect(calls.some((c) => c.body.action === 'read')).toBe(false);
});

it('refreshes a selected preview after the CLI confirms and completes the same task', async () => {
  const { user, open, records } = setup();
  const panel = await open();
  await user.click(panel.getByRole('tab', { name: '文件' }));
  await user.click(await panel.findByRole('button', { name: '取回全部结果' }));
  await panel.findByText('确认取回开发机');
  const task = records[0]!;
  task.state = 'done';
  task.request.version = 'v';
  task.result = { message: 'CLI 已取回该任务' };
  expect(await panel.findByText('CLI 已取回该任务', {}, { timeout: 3500 })).toBeVisible();
  expect(panel.queryByText('确认取回开发机')).toBeNull();
});
