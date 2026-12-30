import { screen, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, expect, it, vi } from 'vitest';
import { renderRoute } from '../../test/render';
import { makeNode } from '../../test/fixtures';
import type { ServerAccount } from '../../api/accounts';

const person = { username: 'alice', id: 'u1', role: 'user' };
afterEach(() => vi.unstubAllGlobals());

it('registers only a regular account, clears passwords and returns to login', async () => {
  const user = userEvent.setup();
  const submitted: unknown[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: null });
    if (url.endsWith('/register')) {
      submitted.push(JSON.parse(String(options.body)));
      return Response.json({}, { status: 201 });
    }
    return Response.json({ nodes: [] });
  });
  renderRoute('/');
  await user.click(await screen.findByRole('button', { name: '登录' }));
  const modal = within(await screen.findByRole('dialog'));
  await user.click(modal.getByText('注册账号'));
  await user.type(modal.getByLabelText(/用户名/), 'alice');
  await user.type(modal.getByLabelText(/^密码/), 'hello');
  const confirmation = modal.getByLabelText(/确认密码/);
  await user.type(confirmation, 'hell');
  await user.click(modal.getByText('确认注册'));
  expect(await modal.findByText('两次输入的密码不一致')).toBeInTheDocument();
  expect(submitted).toEqual([]);
  await user.type(confirmation, 'o');
  await user.click(modal.getByText('确认注册'));
  expect(await modal.findByText(/注册成功/)).toBeInTheDocument();
  expect(submitted).toEqual([{ username: 'alice', password: 'hello' }]);
  expect(modal.getByLabelText(/^密码/)).toHaveValue('');
});

it('limits mappings to the current user and confirms removal of just the registration', async () => {
  const user = userEvent.setup();
  let accounts: ServerAccount[] = [];
  const calls: string[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    calls.push(url);
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: person });
    if (url.endsWith('/nodes')) return Response.json({ nodes: [makeNode()] });
    expect(new Headers(options.headers).get('X-LabHerd-User')).toBe('u1');
    if (options.method === 'POST') {
      const row = JSON.parse(String(options.body));
      accounts = row.remove ? [] : [{ ...row, revision: 'v1' }];
      return Response.json({});
    }
    return Response.json({ accounts });
  });
  renderRoute('/account?tab=users');
  await user.click(await screen.findByText('登记账号'));
  const modal = within(await screen.findByRole('dialog'));
  await user.type(modal.getByLabelText(/Linux 用户名/), 'alice2');
  await user.type(modal.getByLabelText(/SSH 主机名/), 'train');
  await user.click(modal.getByText('保存账号'));
  expect(await screen.findByText('alice2@train')).toBeInTheDocument();
  expect(accounts).toEqual([
    { account: 'alice2', ssh_host: 'train', revision: 'v1', node_id: 'gpu-01' },
  ]);
  await user.click(screen.getByText('移除'));
  expect(await screen.findByText(/保留 Linux 账号/)).toBeInTheDocument();
  await user.click(screen.getByText('确认移除'));
  expect(await screen.findByText('未登记')).toBeInTheDocument();
  expect(calls.some((u) => u.endsWith('/users'))).toBe(false);
  expect(screen.queryByText('用户管理')).toBeNull();
});

it('lets an administrator disable a member only after confirmation', async () => {
  const user = userEvent.setup();
  const changes: unknown[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    const admin = { ...person, admin: true };
    if (url.endsWith('/session')) return Response.json({ enabled: true, user: admin });
    if (options.method === 'POST') {
      changes.push(JSON.parse(String(options.body)));
      return Response.json({});
    }
    return Response.json({
      users: [admin, { ...person, id: 'u2', username: 'bob', disabled: changes.length > 0 }],
    });
  });
  renderRoute('/account?tab=users');
  await user.click(await screen.findByText('停用'));
  expect(changes).toEqual([]);
  expect(await screen.findByText(/容器可能继续运行/)).toBeInTheDocument();
  await user.click(screen.getByText('确认停用账号'));
  expect(await screen.findByText('已停用')).toBeInTheDocument();
  expect(changes).toEqual([{ action: 'disable', id: 'u2' }]);
});

it('permits a viewer to change their password without opening private resources', async () => {
  const user = userEvent.setup();
  const calls: string[] = [];
  vi.stubGlobal('fetch', async (url: string, options: RequestInit) => {
    calls.push(url);
    if (url.endsWith('/session'))
      return Response.json({ enabled: true, user: { ...person, role: 'viewer' } });
    expect(JSON.parse(String(options.body))).toEqual({ current: 'old', password: 'new' });
    return Response.json({});
  });
  renderRoute('/account');
  await user.type(await screen.findByLabelText(/当前密码/), 'old');
  await user.type(screen.getByLabelText(/^新密码/), 'new');
  await user.type(screen.getByLabelText(/确认新密码/), 'new');
  await user.click(screen.getByText('更新密码并退出'));
  await waitFor(() => expect(screen.getByText(/密码已更新/)).toBeInTheDocument());
  expect(calls.every((c) => c.endsWith('/session') || c.endsWith('/password'))).toBe(true);
});
