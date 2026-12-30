import { onlineManager } from '@tanstack/react-query';
import { act, screen, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import type { Run, RunList, RunRequest } from '../../api/runs';
import { projectDraft } from '../../api/workspace';
import { makeNode } from '../../test/fixtures';
import { renderRoute } from '../../test/render';

const target = { node_id: 'gpu-01', gpu_uuid: 'GPU-2', storage: '/fast/work' };
const project = {
  ...projectDraft(null),
  id: 'project',
  name: '图像测试',
  revision: 3,
  target,
  source_path: '/dev/code',
  dataset_path: '/dev/data',
  output_path: '/dev/results',
  command: 'python train.py --lr 0.1',
};
const account = { id: 'owner', username: 'researcher', role: 'user' };
const preview: Run = {
  id: '12345678-a923-4b19-ac21-a669c27a3e79',
  state: 'ready',
  work: { ...project, project_id: project.id, project_name: project.name },
  created_at: '2026-02-20T12:00:00Z',
  updated_at: '2026-02-20T12:01:00Z',
  plan: {
    argv: ['python', 'train.py', '--name', 'two words', '--lr', '0.01'],
    image: 'runtime',
    image_id: 'sha256:abcdef',
    digest: 'digest-value',
    snapshot_id: 'snapshot-value',
    output_path: '/large/runs/123/output',
    snapshot_bytes: 9000,
    code_transfer_bytes: 128,
    transfer_bytes: 1152,
    inputs: [
      {
        from: {
          kind: 'dataset',
          name: '训练集',
          node_id: 'dev',
          root: '',
          path: '/dev/data',
          asset_id: 'images',
          mount: '/dev',
          bytes: 1024,
          files: 1,
        },
        copy: true,
        root: '/large',
        dest: '/dev/data',
        content: 'data-version',
      },
      {
        from: {
          kind: 'environment',
          name: 'torch',
          node_id: 'gpu-01',
          root: '/fast',
          path: '/fast/env/abc',
          asset_id: 'env',
          mount: '/fast',
          bytes: 2048,
          files: 2,
        },
        copy: false,
        root: '/fast',
        dest: '/dev/torch',
        content: 'env-version',
      },
    ],
  },
};
const unknown: Run = {
  ...preview,
  state: 'unknown',
  started_at: '2026-02-20T12:00:30Z',
};

afterEach(() => vi.unstubAllGlobals());

function setup(initial: Run[] = []) {
  const view: RunList = {
    runner: {
      name: 'runner',
      execution: true,
      nodes: [
        {
          node_id: 'gpu-01',
          alias: 'train',
          storage: [
            { path: '/fast/work', mount: '/fast' },
            { path: '/large', mount: '/large', uses: ['output', 'dataset'] },
          ],
        },
      ],
    },
    runs: initial,
  };
  const node = makeNode({ sample_status: 'fresh', processes_status: 'fresh' });
  const state = {
    legacy: false,
    failRead: false,
    failPreview: false,
    failConfirmation: false,
    loseRunner: false,
    conflict: false,
    inspecting: false,
  };
  const submissions: { url: string; body: unknown }[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    if (url.endsWith('/nodes')) return Response.json({ nodes: [node] });
    expect(options.headers).toMatchObject({ 'X-LabHerd-User': 'owner' });
    if (url.endsWith('/projects'))
      return Response.json({ projects: [project], environments: [], datasets: [] });
    if (url.includes('/preparations')) return Response.json({ runner: view.runner, jobs: [] });
    if (url.endsWith('/runs')) {
      if (state.legacy) return new Response('', { status: 404 });
      if (state.failRead) return Response.json({ error: '读取实验失败' }, { status: 503 });
      return Response.json(view);
    }
    expect(options.headers).toMatchObject({ 'X-LabHerd-Request': 'workspace' });
    expect(options.method).toBe('POST');
    const body = JSON.parse(String(options.body));
    submissions.push({ url, body });
    if (url.endsWith('/runs/preview')) {
      const request: RunRequest = body;
      const run: Run = {
        ...preview,
        work: { ...preview.work, target: request.target },
        command: request.command,
        hold: request.hold,
      };
      if (state.failPreview) {
        run.state = 'failed';
        run.message = '磁盘空间不足';
        run.plan = undefined;
      }
      view.runs = [run];
      if (state.inspecting) return Response.json({ ...run, state: 'inspecting', plan: undefined });
      return Response.json(run, { status: 201 });
    }
    const current = view.runs[0]!;
    if (url.endsWith('/' + preview.id + '/confirm')) {
      if (state.failConfirmation) return Response.json({ error: '来源已更新' }, { status: 409 });
      current.state = 'preparing';
      current.progress = {
        stage: 'transfer',
        bytes: 512,
        total_bytes: 1024,
        files: 1,
        total_files: 3,
      };
      if (state.loseRunner) state.failRead = true;
    } else {
      expect(url.endsWith('/' + preview.id + '/cancel')).toBe(true);
      if (state.conflict) {
        current.state = 'running';
        return Response.json({ error: '已经确认' }, { status: 409 });
      }
      if (current.state === 'ready') current.state = 'canceled';
      else current.cancel_requested = true;
    }
    return Response.json(current);
  });
  renderRoute('/projects');
  return { view, state, submissions, user: userEvent.setup(), node };
}

it('pins one fresh GPU and authorized disks, replaces the command for one preview and starts only on explicit confirmation', async () => {
  const { submissions, user, state } = setup();
  state.inspecting = true;
  await user.click(await screen.findByRole('button', { name: '运行实验' }));
  const dialog = within(await screen.findByRole('dialog'));
  expect(dialog.getByLabelText('本次启动命令')).toHaveValue(project.command);
  expect(dialog.queryByLabelText('文件接收方式')).toBeNull();
  await user.selectOptions(await dialog.findByLabelText('GPU'), 'GPU-0');
  expect(dialog.getByText(/所选卡已有占用/)).toBeVisible();
  expect(dialog.getByRole('button', { name: '预览运行' })).toBeEnabled();
  await user.selectOptions(dialog.getByLabelText('GPU'), 'GPU-2');
  const storage = dialog.getByLabelText('代码存储目录');
  expect(within(storage).queryByText('/large')).toBeNull();
  await user.click(dialog.getByText('分开选择其他存储位置'));
  await user.selectOptions(dialog.getByLabelText('输出'), '/large');
  await user.selectOptions(dialog.getByLabelText('数据集'), '/large');
  const command = 'python train.py --name "two words" --lr 0.01';
  await user.clear(dialog.getByLabelText('本次启动命令'));
  await user.type(dialog.getByLabelText('本次启动命令'), command);
  await user.click(dialog.getByLabelText('准备期间临时占用显存'));
  expect(submissions).toHaveLength(0);
  await user.click(dialog.getByText('预览运行'));
  expect(await dialog.findByRole('button', { name: '确认运行' })).toBeEnabled();
  expect(submissions).toEqual([
    {
      url: '/api/v1/workspace/runs/preview',
      body: {
        project_id: project.id,
        revision: project.revision,
        command,
        hold: true,
        target: { ...target, paths: { output: '/large', dataset: '/large' } },
      },
    },
  ]);
  expect(dialog.getByText("python train.py --name 'two words' --lr 0.01")).toBeVisible();
  expect(dialog.getByText('dev · /dev/data → gpu-01 · /large')).toBeVisible();
  expect(dialog.getByText('复用 · 2.0K')).toBeVisible();
  expect(dialog.getByText('/large/runs/123/output')).toBeVisible();
  await user.click(dialog.getByText('确认运行'));
  expect(await screen.findByText('我的实验')).toBeVisible();
  expect(await screen.findByRole('progressbar', { name: '文件传输进度' })).toHaveAttribute(
    'aria-valuenow',
    '50',
  );
  expect(submissions[1]).toEqual({
    url: '/api/v1/workspace/runs/' + preview.id + '/confirm',
    body: {},
  });
  await user.click(screen.getByRole('tab', { name: '项目' }));
  await user.click(screen.getByText('进行中的实验（1）'));
  expect(screen.getByText('查看 #12345678')).toBeVisible();
  await user.click(screen.getByRole('button', { name: '运行实验' }));
  expect(await screen.findByLabelText('本次启动命令')).toHaveValue(project.command);
});

it('can opt into a read-only memory mount for one experiment and checks the choice again before starting', async () => {
  const { user, view, submissions } = setup();
  view.runner!.transfers = true;
  await user.click(await screen.findByRole('button', { name: '运行实验' }));
  const dialog = within(await screen.findByRole('dialog'));
  const cache = await dialog.findByLabelText('文件接收方式');
  expect(cache).toHaveValue('');
  await user.selectOptions(cache, 'memory');
  expect(dialog.getByText(/输出和检查点始终写入磁盘/)).toBeVisible();
  await user.click(dialog.getByText('预览运行'));
  expect(await dialog.findByText(/接收偏好 · 优先从内存启动/)).toBeVisible();
  expect(submissions).toHaveLength(1);
  expect(submissions[0]?.body).toMatchObject({ target: { ...target, cache: 'memory' } });
  expect(dialog.getByText('确认运行')).toBeEnabled();
});

it('supports CLI-created previews, conflicts and canceling a preview without stopping a confirmed run', async () => {
  const { user, submissions, state } = setup([{ ...preview }]);
  state.failConfirmation = true;
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  await user.click(await screen.findByText('核对预览'));
  await user.click(await screen.findByText('确认运行'));
  expect(await screen.findByText(/来源已更新/)).toBeVisible();
  await user.click(screen.getByText('关闭'));
  state.conflict = true;
  await user.click(screen.getByText('取消预览'));
  await user.click(await screen.findByText('确认取消'));
  expect(await screen.findByText(/本次预览已在其他终端确认/)).toBeVisible();
  expect(screen.getByRole('button', { name: '确认取消' })).toBeDisabled();
  expect(submissions[1]?.body).toEqual({ preview_only: true });
});

it('blocks confirmation of a CLI memory preview if the current runner lost that capability', async () => {
  const { user, submissions } = setup([
    {
      ...preview,
      work: { ...preview.work, target: { ...target, cache: 'memory' } },
    },
  ]);
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  await user.click(await screen.findByText('核对预览'));
  const dialog = within(await screen.findByRole('dialog'));
  expect(dialog.getByText(/当前 Runner 不支持此接收方式/)).toBeVisible();
  expect(dialog.getByRole('button', { name: '确认运行' })).toBeDisabled();
  expect(submissions).toHaveLength(0);
});

it('allows explicitly waiting for the same busy GPU without silently changing the target', async () => {
  const { user, submissions } = setup();
  await user.click(await screen.findByText('运行实验'));
  await user.selectOptions(await screen.findByLabelText('GPU'), 'GPU-0');
  await user.click(screen.getByText('预览运行'));
  expect(await screen.findByText(/确认后自动等待同一张卡空闲/)).toBeVisible();
  expect(await screen.findByRole('button', { name: '确认运行' })).toBeEnabled();
  expect(submissions).toHaveLength(1);
  expect(submissions[0]?.body).toMatchObject({ target: { gpu_uuid: 'GPU-0' } });
});

it('keeps an acknowledged run even when the subsequent refresh fails', async () => {
  const { user, state } = setup([{ ...preview }]);
  state.loseRunner = true;
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  await user.click(await screen.findByText('核对预览'));
  await user.click(await screen.findByText('确认运行'));
  await screen.findByText(/未能刷新实验/);
  expect(screen.getByText('准备中')).toBeVisible();
  expect(screen.queryByText('确认运行')).toBeNull();
  expect(screen.getByRole('button', { name: '取消实验' })).toBeDisabled();
});

it('retains the last known duration and allows requesting cancellation during Runner loss', async () => {
  const { user, submissions, view } = setup([{ ...unknown }]);
  view.runner = null;
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  expect(screen.getByText(/无法核实容器状态/)).toBeVisible();
  expect(screen.getByText('运行时长 30 秒')).toBeVisible();
  await user.click(screen.getByText('取消实验'));
  expect(screen.getByText(unknown.id)).toBeVisible();
  expect(submissions).toHaveLength(0);
  await user.click(await screen.findByText('确认取消'));
  expect(await screen.findByText('取消待核实')).toBeVisible();
  expect(screen.queryByText('已取消')).toBeNull();
  expect(submissions).toEqual([
    { url: '/api/v1/workspace/runs/' + preview.id + '/cancel', body: {} },
  ]);
});

it('keeps a temporary command private during disconnects and allows editing before re-previewing', async () => {
  const { user, submissions } = setup();
  await user.click(await screen.findByText('运行实验'));
  await user.type(await screen.findByLabelText('本次启动命令'), ' --mode demo');
  try {
    act(() => onlineManager.setOnline(false));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByRole('tab')).toBeNull();
  } finally {
    act(() => onlineManager.setOnline(true));
  }
  expect(await screen.findByLabelText('本次启动命令')).toHaveValue(
    project.command + ' --mode demo',
  );
  expect(submissions).toHaveLength(0);
  await user.click(await screen.findByText('预览运行'));
  await user.click(await screen.findByText('撤销预览并修改'));
  expect(await screen.findByLabelText('本次启动命令')).toHaveValue(
    project.command + ' --mode demo',
  );
  expect(submissions[1]?.body).toEqual({ preview_only: true });
});

it.each(['stale processes', 'a preparation-only Runner'])(
  'never starts with %s',
  async (reason) => {
    const { view, user, submissions, node } = setup();
    if (reason === 'stale processes') node.processes_status = 'stale';
    else view.runner!.execution = false;
    await user.click(await screen.findByText('运行实验'));
    const message =
      reason === 'stale processes' ? /所选卡的进程或负载未核实/ : /个人 Runner 尚未授权执行实验/;
    expect(await screen.findByText(message)).toBeVisible();
    expect(screen.getByRole('button', { name: '预览运行' })).toBeDisabled();
    expect(submissions).toHaveLength(0);
  },
);

it('lets the user correct a failed preview without losing temporary command or disk settings', async () => {
  const { user, submissions, state } = setup();
  state.failPreview = true;
  await user.click(await screen.findByText('运行实验'));
  await user.type(await screen.findByLabelText('本次启动命令'), ' --trial 4');
  await user.click(screen.getByText('分开选择其他存储位置'));
  await user.selectOptions(screen.getByLabelText('输出'), '/large');
  await user.click(screen.getByText('预览运行'));
  expect(await screen.findByText('磁盘空间不足')).toBeVisible();
  expect(screen.queryByText('确认运行')).toBeNull();
  await user.click(screen.getByText('返回修改'));
  expect(screen.getByLabelText('本次启动命令')).toHaveValue(project.command + ' --trial 4');
  await user.click(screen.getByText('分开选择其他存储位置'));
  expect(screen.getByLabelText('输出')).toHaveValue('/large');
  expect(submissions).toHaveLength(1);
});

it('blocks confirmation when a linked dataset changed without changing the project revision', async () => {
  const { user, submissions } = setup([
    { ...preview, work: { ...preview.work, dataset_path: '/different' } },
  ]);
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  await user.click(await screen.findByText('核对预览'));
  expect(await screen.findByText(/项目或关联资源已更改/)).toBeVisible();
  expect(screen.getByRole('button', { name: '确认运行' })).toBeDisabled();
  expect(submissions).toHaveLength(0);
});

it('shows exit code zero and a stable runtime without a stale transfer percentage or cancel control', async () => {
  const { user } = setup([
    {
      ...unknown,
      state: 'succeeded',
      exit_code: 0,
      finished_at: '2026-02-20T12:01:18Z',
      progress: { stage: 'transfer', bytes: 5, total_bytes: 6, files: 1, total_files: 2 },
    },
  ]);
  await user.click(await screen.findByRole('tab', { name: '实验' }));
  expect(await screen.findByText('运行时长 48 秒')).toBeVisible();
  expect(screen.getByText('退出码 0')).toBeVisible();
  expect(screen.queryByRole('progressbar')).toBeNull();
  expect(screen.queryByText('取消实验')).toBeNull();
});

it('does not expose execution controls against legacy Controllers', async () => {
  const { state } = setup();
  state.legacy = true;
  await screen.findByText('同步代码');
  await waitFor(() => expect(screen.getByText('查看分布')).toBeVisible());
  expect(screen.queryByText('运行实验')).toBeNull();
  expect(screen.queryByRole('tab', { name: '实验' })).toBeNull();
});
