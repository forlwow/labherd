import { onlineManager } from '@tanstack/react-query';
import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { renderRoute } from '../../test/render';
import { makeNode } from '../../test/fixtures';
import { projectDraft, type Project } from '../../api/workspace';
import { withProject } from './projectConfig';

const account = { id: 'user-1', username: 'tester', role: 'user' };
const project: Project = {
  ...projectDraft(null),
  id: 'p1',
  revision: 1,
  name: '图像分割',
  source_path: '/data/src',
  updated_at: '2026-01-01T00:00:00Z',
};

afterEach(() => vi.unstubAllGlobals());

it.each([
  [{ enabled: false, user: null }, '此 Controller 尚未启用工作区。'],
  [{ enabled: true, user: null }, '请从右上角登录后查看自己的项目。'],
  [{ enabled: true, user: { ...account, role: 'viewer' } }, '当前账号仅可查看监控。'],
] as const)('protects direct navigation for %j', async (session, message) => {
  const request = vi.fn().mockImplementation(async () => Response.json(session));
  vi.stubGlobal('fetch', request);
  renderRoute('/projects');
  expect(await screen.findByText(message)).toBeInTheDocument();
  expect(request.mock.calls.every(([url]) => url === '/api/v1/workspace/session')).toBe(true);
  expect(screen.queryByText('新建项目')).toBeNull();
});

it('does not block monitoring when workspace sessions fail', async () => {
  vi.stubGlobal('fetch', async (url: string) =>
    url.endsWith('/session')
      ? Response.json({ error: 'offline' }, { status: 503 })
      : Response.json({ nodes: [makeNode()] }),
  );
  renderRoute('/');
  expect(await screen.findByText('重连工作区')).toBeInTheDocument();
  expect(await screen.findByTestId('node-card')).toBeInTheDocument();
});

it('handles a rejected sign-in, creates a project, then hides it on logout', async () => {
  const user = userEvent.setup();
  const projects: Project[] = [];
  let loginAttempts = 0;
  let loggedOut = false;
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/nodes')) return Response.json({ nodes: [] });
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: null });
    if (url.endsWith('/login')) {
      if (++loginAttempts === 1)
        return Response.json({ error: '用户名或密码错误' }, { status: 401 });
      return Response.json({ enabled: true, user: account });
    }
    if (url.endsWith('/logout')) {
      loggedOut = true;
      return Response.json({ enabled: true, user: null });
    }
    if (options.method === 'POST') {
      expect(options.headers).toMatchObject({
        'X-LabHerd-Request': 'workspace',
        'X-LabHerd-User': account.id,
      });
      const data = JSON.parse(String(options.body));
      expect(data).not.toHaveProperty('user_id');
      expect(data.name).toBe(project.name);
      projects.push(project);
      return Response.json(project, { status: 201 });
    }
    return Response.json({ projects });
  });
  renderRoute('/');
  await user.click(await screen.findByRole('button', { name: '登录' }));
  const modal = within(await screen.findByRole('dialog'));
  await user.type(modal.getByLabelText(/用户名/), 'tester');
  await user.type(modal.getByLabelText(/^密码/), 'test-input');
  await user.click(modal.getByRole('button', { name: '登录' }));
  expect(await screen.findByText('用户名或密码错误')).toBeInTheDocument();
  await user.click(modal.getByRole('button', { name: '登录' }));
  await user.click(await screen.findByRole('link', { name: '我的项目' }));
  await user.click(await screen.findByRole('button', { name: '新建项目' }));
  await user.type(await screen.findByLabelText(/项目名称/), project.name);
  await user.type(screen.getByLabelText(/源码目录/), project.source_path);
  await user.click(screen.getByRole('button', { name: '保存项目' }));
  expect(await screen.findByText(project.name)).toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: '账号菜单 tester' }));
  await user.click(await screen.findByText('退出登录'));
  expect(await screen.findByRole('button', { name: '登录' })).toBeInTheDocument();
  expect(screen.queryByText(project.name)).toBeNull();
  expect(loggedOut).toBe(true);
});

it('retains unsaved edits after a storage error and submits the original revision', async () => {
  const user = userEvent.setup();
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    if (options.method === 'PUT') {
      const body = JSON.parse(String(options.body));
      expect(body.revision).toBe(1);
      expect(body.input_paths).toEqual(['/data/src/notes ']);
      expect(body).not.toHaveProperty('id');
      expect(body).not.toHaveProperty('updated_at');
      return Response.json({ error: '存储暂不可用' }, { status: 503 });
    }
    return Response.json({ projects: [{ ...project, input_paths: ['/data/src/notes '] }] });
  });
  renderRoute('/projects');
  await user.click(await screen.findByText('编辑'));
  await user.type(await screen.findByLabelText('Conda 环境'), 'myenv');
  await user.click(screen.getByText('保存项目'));
  expect(await screen.findByText('存储暂不可用')).toBeInTheDocument();
  expect(screen.getByLabelText('Conda 环境')).toHaveValue('myenv');
});

const env = { id: 'env-1', name: 'vision', description: 'PyTorch', archived: false, revision: 3 };
const dataset = {
  id: 'data-1',
  name: 'COCO',
  path: '/data/coco',
  description: '',
  archived: false,
  revision: 2,
};
const linked = {
  ...project,
  environment_id: env.id,
  environment: env.name,
  dataset_id: dataset.id,
  dataset_path: dataset.path,
};

it('hides cached resources when a refresh reports an account mismatch', async () => {
  const user = userEvent.setup();
  let denied = false;
  vi.stubGlobal('fetch', async (url: string) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    if (denied) return Response.json({ error: '请重新确认账号' }, { status: 403 });
    return Response.json({ projects: [linked], environments: [env], datasets: [dataset] });
  });
  renderRoute('/projects');
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  expect(await screen.findByText(dataset.path)).toBeInTheDocument();
  denied = true;
  window.dispatchEvent(new Event('visibilitychange'));
  expect(await screen.findByText('请重新确认账号')).toBeInTheDocument();
  expect(screen.queryByText(dataset.path)).toBeNull();
  expect(screen.queryByRole('tab', { name: '项目' })).toBeNull();
});

function mockCatalog(
  state: {
    projects: Project[];
    environments: (typeof env)[];
    datasets: (typeof dataset)[];
  },
  write: (url: string, body: Record<string, unknown>) => Response,
) {
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    expect(options.headers).toMatchObject({ 'X-LabHerd-User': account.id });
    if (!options.method) return Response.json(state);
    expect(options.headers).toMatchObject({ 'X-LabHerd-Request': 'workspace' });
    return write(url, JSON.parse(String(options.body)));
  });
  renderRoute('/projects');
}

it('reuses resources by id and excludes archived choices in new projects', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json({ error: '保存失败' }, { status: 503 }));
  mockCatalog(
    {
      projects: [],
      environments: [env, { ...env, id: 'old', name: '旧环境', archived: true }],
      datasets: [dataset],
    },
    write,
  );
  await user.click(await screen.findByRole('button', { name: '新建项目' }));
  await user.type(screen.getByLabelText(/项目名称/), '检测');
  await user.type(screen.getByLabelText(/源码目录/), '/src');
  expect(screen.queryByRole('option', { name: /旧环境/ })).toBeNull();
  await user.selectOptions(screen.getByLabelText('Conda 环境'), env.id);
  await user.selectOptions(screen.getByRole('combobox', { name: '数据集' }), dataset.id);
  expect(screen.getByText(dataset.path)).toBeVisible();
  await user.click(screen.getByText('保存项目'));
  expect(await screen.findByText('保存失败')).toBeInTheDocument();
  expect(write).toHaveBeenCalledWith(
    '/api/v1/workspace/projects',
    expect.objectContaining({
      environment_id: env.id,
      dataset_id: dataset.id,
      environment: '',
      dataset_path: '',
    }),
  );
  expect(screen.getByRole('combobox', { name: '数据集' })).toHaveValue(dataset.id);
});

it('registers a manual entry in the editor without losing project edits', async () => {
  const user = userEvent.setup();
  const state = {
    projects: [{ ...project, environment: 'vision' }],
    environments: [] as (typeof env)[],
    datasets: [dataset],
  };
  const write = vi.fn((url: string) => {
    if (url.endsWith('/environments')) {
      state.environments.push(env);
      return Response.json(env, { status: 201 });
    }
    return Response.json(linked);
  });
  mockCatalog(state, write);
  await user.click(await screen.findByText('编辑'));
  expect(screen.getByLabelText('手填 Conda 环境名')).toHaveValue('vision');
  await user.type(screen.getByLabelText('启动命令'), 'python train.py');
  await user.selectOptions(screen.getByRole('combobox', { name: '数据集' }), dataset.id);
  await user.click(screen.getByRole('button', { name: '新建环境' }));
  expect(await screen.findByLabelText(/Conda 环境名/)).toHaveValue('vision');
  await user.click(screen.getByText('保存环境'));
  expect(await screen.findByLabelText('Conda 环境')).toHaveValue(env.id);
  expect(screen.getByRole('combobox', { name: '数据集' })).toHaveValue(dataset.id);
  expect(screen.getByLabelText('启动命令')).toHaveValue('python train.py');
  await user.click(screen.getByText('保存项目'));
  expect(write).toHaveBeenLastCalledWith(
    '/api/v1/workspace/projects/p1',
    expect.objectContaining({
      environment_id: env.id,
      dataset_id: dataset.id,
      environment: '',
      revision: 1,
    }),
  );
});

it('keeps existing archived links and can detach only the selected dataset', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json(project));
  mockCatalog(
    { projects: [linked], environments: [{ ...env, archived: true }], datasets: [dataset] },
    write,
  );
  await user.click(await screen.findByText('编辑'));
  expect(screen.getByLabelText('Conda 环境')).toHaveDisplayValue('vision（已归档）');
  await user.selectOptions(screen.getByRole('combobox', { name: '数据集' }), 'manual');
  expect(screen.getByLabelText('手填数据集目录')).toHaveValue(dataset.path);
  await user.type(screen.getByLabelText('手填数据集目录'), '/local');
  await user.click(screen.getByText('保存项目'));
  expect(write).toHaveBeenCalledWith(
    '/api/v1/workspace/projects/p1',
    expect.objectContaining({
      environment_id: env.id,
      dataset_id: '',
      environment: '',
      dataset_path: '/data/coco/local',
    }),
  );
});

it('shows users of a shared resource and keeps the draft on a stale edit', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json({ error: '版本冲突' }, { status: 409 }));
  mockCatalog(
    {
      projects: [linked, { ...linked, id: 'p2', name: '第二个项目', archived: true }],
      environments: [env],
      datasets: [dataset],
    },
    write,
  );
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  expect(screen.getByText('关联 2 个项目')).toBeVisible();
  await user.click(screen.getByText('编辑'));
  const form = within(await screen.findByRole('dialog'));
  expect(form.getByText('图像分割、第二个项目（已归档）')).toBeVisible();
  await user.type(form.getByLabelText(/数据集目录/), '/v2');
  await user.click(form.getByText('保存数据集'));
  expect(await form.findByText('版本冲突')).toBeInTheDocument();
  expect(form.getByLabelText(/数据集目录/)).toHaveValue('/data/coco/v2');
  expect(write).toHaveBeenCalledWith('/api/v1/workspace/datasets/data-1', {
    name: 'COCO',
    path: '/data/coco/v2',
    description: '',
    archived: false,
    revision: 2,
  });
});

it('archives and restores an environment without deleting its references', async () => {
  const user = userEvent.setup();
  const state = { projects: [linked], environments: [env], datasets: [dataset] };
  const write = vi.fn((_url: string, body: Record<string, unknown>) => {
    const item = { ...env, archived: !!body.archived, revision: Number(body.revision) + 1 };
    state.environments = [item];
    return Response.json(item);
  });
  mockCatalog(state, write);
  await user.click(await screen.findByRole('tab', { name: '环境' }));
  await user.click(screen.getByText('归档'));
  await user.click(await screen.findByText('确认归档'));
  await user.click(await screen.findByText('已归档 (1)'));
  await user.click(screen.getByText('恢复'));
  await user.click(await screen.findByText('确认恢复'));
  expect(await screen.findByText('使用中 (1)')).toBeInTheDocument();
  expect(screen.getByText('关联 1 个项目')).toBeVisible();
  expect(write).toHaveBeenLastCalledWith(
    '/api/v1/workspace/environments/env-1',
    expect.objectContaining({ archived: false, revision: 4 }),
  );
});

function interruptedSession() {
  let offline = false;
  let current = account;
  const writes = vi.fn();
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) {
      if (offline) return Response.json({ error: '暂时离线' }, { status: 503 });
      return Response.json({ enabled: true, user: current });
    }
    if (options.method) writes(url);
    return Response.json({ projects: [linked], environments: [env], datasets: [dataset] });
  });
  renderRoute('/projects');
  return {
    writes,
    async disconnect() {
      offline = true;
      window.dispatchEvent(new Event('visibilitychange'));
      await screen.findByText('重连工作区');
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(screen.queryByText(project.name)).toBeNull();
      expect(screen.queryByRole('tab')).toBeNull();
    },
    async reconnect(id = account.id) {
      current = { ...account, id };
      offline = false;
      await userEvent.click(screen.getByText('重连工作区'));
    },
  };
}

it('hides private drafts on browser offline until reconnect verifies the account', async () => {
  const user = userEvent.setup();
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  const verify = vi.fn().mockResolvedValueOnce(undefined).mockReturnValue(pending);
  const write = vi.fn();
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) {
      await verify();
      return Response.json({ enabled: true, user: account });
    }
    if (options.method) write(url);
    return Response.json({ projects: [project] });
  });
  renderRoute('/projects');
  await user.click(await screen.findByText('编辑'));
  await user.type(screen.getByLabelText('启动命令'), 'private');
  try {
    act(() => onlineManager.setOnline(false));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByText('tester')).toBeNull();
    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(verify).toHaveBeenCalledTimes(2));
    expect(screen.queryByText(project.name)).toBeNull();
    expect(screen.queryByDisplayValue('private')).toBeNull();
    release();
    expect(await screen.findByLabelText('启动命令')).toHaveValue('private');
    expect(write).not.toHaveBeenCalled();
  } finally {
    release();
    act(() => onlineManager.setOnline(true));
  }
});

it.each([401, 403])(
  'discards the draft after a denied write (%i) even if verification fails',
  async (status) => {
    const user = userEvent.setup();
    let unavailable = false;
    vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
      if (url.endsWith('/session'))
        return unavailable
          ? Response.json({ error: '重试' }, { status: 503 })
          : Response.json({ enabled: true, user: account });
      if (options.method) {
        unavailable = true;
        return Response.json({ error: '拒绝' }, { status });
      }
      return Response.json({ projects: [project] });
    });
    renderRoute('/projects');
    await user.click(await screen.findByText('编辑'));
    await user.type(screen.getByLabelText('启动命令'), 'private');
    await user.click(screen.getByText('保存项目'));
    await screen.findByText('重连工作区');
    expect(screen.queryByRole('dialog')).toBeNull();
    unavailable = false;
    await user.click(screen.getByText('重连工作区'));
    await screen.findByText('编辑');
    expect(screen.queryByRole('dialog')).toBeNull();
  },
);

it('discards a rejected draft even if the same account is immediately verified', async () => {
  const user = userEvent.setup();
  const session = vi.fn(() => Response.json({ enabled: true, user: account }));
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return session();
    if (options.method) return Response.json({ error: '拒绝' }, { status: 401 });
    return Response.json({ projects: [project] });
  });
  renderRoute('/projects');
  await user.click(await screen.findByText('编辑'));
  await user.type(screen.getByLabelText('启动命令'), 'private');
  await user.click(screen.getByText('保存项目'));
  await waitFor(() => expect(session).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
  await user.click(await screen.findByText('编辑'));
  expect(screen.getByLabelText('启动命令')).toHaveValue('');
});

it('keeps newer revisions and linked resource values when a write response is delayed', () => {
  const newest = { ...linked, name: 'newer', revision: 3 };
  const workspace = {
    projects: [newest],
    catalog: { environments: [], datasets: [{ ...dataset, updated_at: '', path: '/new' }] },
  };
  expect(withProject(workspace, { ...linked, revision: 2 })).toBe(workspace);
  expect(withProject(workspace, { ...linked, revision: 4 }).projects[0]?.dataset_path).toBe('/new');
});

it('repairs an archived project with legacy overlapping paths before restoring it', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json(linked));
  mockCatalog(
    {
      projects: [{ ...linked, archived: true, output_path: dataset.path }],
      environments: [env],
      datasets: [dataset],
    },
    write,
  );
  await user.click(await screen.findByText('已归档 (1)'));
  await user.click(screen.getByText('修正并恢复'));
  expect(screen.getByRole('button', { name: '保存并恢复' })).toBeDisabled();
  await user.clear(screen.getByLabelText('输出目录'));
  await user.type(screen.getByLabelText('输出目录'), '/out');
  await user.click(screen.getByText('保存并恢复'));
  expect(write).toHaveBeenCalledWith('/api/v1/workspace/projects/p1', {
    ...projectDraft(linked),
    output_path: '/out',
    archived: false,
  });
});

it('resumes both the project and inline dataset drafts only after verifying the same account', async () => {
  const connection = interruptedSession();
  const user = userEvent.setup();
  await user.click(await screen.findByText('编辑'));
  await user.type(screen.getByLabelText('启动命令'), 'python pending.py');
  await user.click(screen.getByRole('button', { name: '新建数据集' }));
  await user.type(await screen.findByLabelText(/数据集名称/), 'new-images');
  await connection.disconnect();
  expect(screen.queryByDisplayValue('new-images')).toBeNull();
  await connection.reconnect();
  expect(await screen.findByLabelText(/数据集名称/)).toHaveValue('new-images');
  await user.click(screen.getByText('取消'));
  expect(await screen.findByLabelText('启动命令')).toHaveValue('python pending.py');
  await connection.disconnect();
  await connection.reconnect();
  expect(await screen.findByLabelText('启动命令')).toHaveValue('python pending.py');
  expect(connection.writes).not.toHaveBeenCalled();
  await user.click(screen.getByText('取消'));
  await user.click(screen.getByText('编辑'));
  expect(await screen.findByLabelText('启动命令')).toHaveValue('');
});

it('protects standalone drafts during an outage and clears them when the user changes', async () => {
  const connection = interruptedSession();
  const user = userEvent.setup();
  await user.click(await screen.findByRole('tab', { name: '环境' }));
  await user.click(screen.getByText('编辑'));
  await user.type(screen.getByLabelText('说明'), '-private');
  await connection.disconnect();
  expect(screen.queryByDisplayValue('PyTorch-private')).toBeNull();
  await connection.reconnect();
  expect(await screen.findByLabelText('说明')).toHaveValue('PyTorch-private');
  await connection.disconnect();
  await connection.reconnect('other');
  await screen.findByText('新建项目');
  expect(screen.queryByRole('dialog')).toBeNull();
  await user.click(screen.getByRole('tab', { name: '环境' }));
  await user.click(screen.getByText('编辑'));
  expect(screen.getByLabelText('说明')).toHaveValue('PyTorch');
  expect(connection.writes).not.toHaveBeenCalled();
});

it('keeps a confirmed resource selected and shows the saved project when refresh fails', async () => {
  const user = userEvent.setup();
  const writes = vi.fn();
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: account });
    if (options.method) {
      writes(url, JSON.parse(String(options.body)));
      return Response.json(url.endsWith('/environments') ? env : linked, { status: 201 });
    }
    return writes.mock.calls.length
      ? Response.json({ error: '网络波动' }, { status: 503 })
      : Response.json({ projects: [], environments: [], datasets: [dataset] });
  });
  renderRoute('/projects');
  await user.click(await screen.findByText('新建项目'));
  await user.type(screen.getByLabelText(/项目名称/), project.name);
  await user.type(screen.getByLabelText(/源码目录/), project.source_path);
  await user.selectOptions(screen.getByRole('combobox', { name: '数据集' }), dataset.id);
  await user.click(screen.getByRole('button', { name: '新建环境' }));
  await user.type(await screen.findByLabelText(/Conda 环境名/), env.name);
  await user.click(screen.getByText('保存环境'));
  await screen.findByText('列表刷新失败，已保存的资源仍可使用。');
  expect(screen.getByLabelText('Conda 环境')).toHaveDisplayValue('vision');
  await user.click(screen.getByText('保存项目'));
  expect(await screen.findByText(project.name)).toBeInTheDocument();
  expect(await screen.findByText('列表刷新失败，已保存的更改仍然有效')).toBeVisible();
  expect(writes).toHaveBeenCalledTimes(2);
  expect(writes).toHaveBeenLastCalledWith(
    '/api/v1/workspace/projects',
    expect.objectContaining({ environment_id: env.id }),
  );
});

it('copies a project into a new draft and never overwrites the source or its output', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json({ ...linked, id: 'p2' }, { status: 201 }));
  mockCatalog(
    {
      projects: [{ ...linked, command: 'python train.py', output_path: '/data/out', revision: 12 }],
      environments: [env],
      datasets: [dataset],
    },
    write,
  );
  await user.click(await screen.findByText('复制配置'));
  expect(screen.getByLabelText(/项目名称/)).toHaveValue(project.name + '（副本）');
  expect(screen.getByLabelText('输出目录')).toHaveValue('');
  expect(screen.getByLabelText('启动命令')).toHaveValue('python train.py');
  expect(write).not.toHaveBeenCalled();
  await user.type(screen.getByLabelText('输出目录'), '/data/out2');
  await user.click(screen.getByText('保存项目'));
  expect(write).toHaveBeenCalledWith('/api/v1/workspace/projects', {
    ...projectDraft(linked),
    name: project.name + '（副本）',
    output_path: '/data/out2',
    command: 'python train.py',
    revision: 0,
  });
});

it('does not copy archived references and allows separate data and output folders in the source', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json(project));
  mockCatalog(
    { projects: [linked], environments: [{ ...env, archived: true }], datasets: [dataset] },
    write,
  );
  await user.click(await screen.findByText('复制配置'));
  expect(screen.getByLabelText('Conda 环境')).toHaveValue('');
  await user.type(screen.getByLabelText('输出目录'), '/data/coco/out');
  expect(screen.getByRole('button', { name: '保存项目' })).toBeDisabled();
  expect(screen.getByText(/数据集目录和输出目录/)).toBeVisible();
  await user.clear(screen.getByLabelText('输出目录'));
  await user.type(screen.getByLabelText('输出目录'), '/data');
  expect(screen.getByRole('button', { name: '保存项目' })).toBeDisabled();
  await user.type(screen.getByLabelText('输出目录'), '/src/out');
  await user.selectOptions(screen.getByRole('combobox', { name: '数据集' }), 'manual');
  await user.clear(screen.getByLabelText('手填数据集目录'));
  await user.type(screen.getByLabelText('手填数据集目录'), '/data/src/out2');
  expect(screen.getByRole('button', { name: '保存项目' })).toBeEnabled();
  expect(write).not.toHaveBeenCalled();
});

it('checks a shared dataset path against the output of archived projects too', async () => {
  const user = userEvent.setup();
  const write = vi.fn(() => Response.json(dataset));
  mockCatalog(
    {
      projects: [{ ...linked, archived: true, output_path: '/out' }],
      environments: [env],
      datasets: [dataset],
    },
    write,
  );
  await user.click(await screen.findByRole('tab', { name: '数据集' }));
  await user.click(screen.getByText('编辑'));
  const path = await screen.findByLabelText(/数据集目录/);
  await user.clear(path);
  await user.type(path, '/out/foo');
  expect(screen.getByRole('button', { name: '保存数据集' })).toBeDisabled();
  expect(screen.getByText(/新目录与项目「图像分割」/)).toBeVisible();
  expect(write).not.toHaveBeenCalled();
});

it('folds only projects with an identical source and opens the selected child independently', async () => {
  const user = userEvent.setup();
  const write = vi.fn();
  mockCatalog(
    {
      projects: [
        project,
        { ...project, id: 'two', name: '消融 A' },
        { ...project, id: 'three', source_path: '/data/src/other', name: '独立实验' },
      ],
      datasets: [],
      environments: [],
    },
    write,
  );
  const group = await screen.findByText('同目录子项目（1）');
  expect(screen.getByText('独立实验')).toBeVisible();
  expect(screen.getByText('消融 A')).not.toBeVisible();
  await user.click(group);
  const child = screen.getByText('消融 A').closest('article')!;
  expect(child).toBeVisible();
  const duplicate = within(child).getByRole('button', { name: '复制配置' });
  await user.hover(duplicate);
  expect(await screen.findByRole('tooltip')).toHaveTextContent('不会复制文件');
  await user.click(duplicate);
  expect(screen.getByLabelText(/项目名称/)).toHaveValue('消融 A（副本）');
  expect(write).not.toHaveBeenCalled();
});
