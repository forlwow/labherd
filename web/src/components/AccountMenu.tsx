import {
  Alert,
  Button,
  Group,
  Menu,
  Modal,
  PasswordInput,
  Stack,
  Text,
  TextInput,
} from '@mantine/core';
import { useState, type FormEvent } from 'react';
import { Link, useLocation, useNavigate } from 'react-router';
import { login, logout, workspaceError } from '../api/workspace';
import type { SessionState } from '../api/useSession';

export function AccountMenu({ session }: { session: SessionState }) {
  const [isOpen, setOpen] = useState(false);
  const [isBusy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const navigate = useNavigate();
  const location = useLocation();
  const user = session.data?.user;

  function handleClose() {
    if (isBusy) return;
    setOpen(false);
    setError('');
  }

  async function handleLogin(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isBusy) return;
    const form = new FormData(event.currentTarget);
    setError('');
    setBusy(true);
    try {
      const result = await login(String(form.get('username')).trim(), String(form.get('password')));
      await session.update(result);
      setOpen(false);
    } catch (e) {
      setError(workspaceError(e));
    } finally {
      setBusy(false);
    }
  }

  async function handleLogout() {
    setError('');
    setBusy(true);
    try {
      await session.update(await logout());
      if (location.pathname === '/projects') void navigate('/', { replace: true });
    } catch (e) {
      setError(workspaceError(e));
    } finally {
      setBusy(false);
    }
  }

  if (session.isError || session.verifying) {
    return (
      <Button
        variant="subtle"
        color="gray"
        size="xs"
        loading={session.isFetching || session.verifying}
        onClick={() => void session.refetch()}
      >
        重连工作区
      </Button>
    );
  }
  if (!session.data?.enabled) return null;
  if (user)
    return (
      <>
        {user.role === 'user' && (
          <Button
            component={Link}
            to="/projects"
            size="xs"
            variant={location.pathname === '/projects' ? 'light' : 'subtle'}
          >
            我的项目
          </Button>
        )}
        <Menu position="bottom-end" width={196} shadow="sm" withinPortal>
          <Menu.Target>
            <Button
              color="gray"
              variant="default"
              size="xs"
              px="xs"
              loading={isBusy}
              aria-label={'账号菜单 ' + user.username}
            >
              <Text component="span" size="sm" fw={500} maw={{ base: 34, sm: 142 }} truncate>
                {user.username}
              </Text>
              <svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
                <path d="m4 6 4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.5" />
              </svg>
            </Button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Label>{user.role === 'user' ? '个人账号' : '只读账号'}</Menu.Label>
            <Menu.Item component={Link} to="/">
              返回监控
            </Menu.Item>
            <Menu.Divider />
            <Menu.Item color="red" onClick={handleLogout}>
              退出登录
            </Menu.Item>
          </Menu.Dropdown>
        </Menu>
        <Modal opened={!!error} onClose={handleClose} title="未能退出登录" centered>
          <Stack>
            <Text size="sm">{error}。本次会话可能仍有效。</Text>
            <Button onClick={handleLogout} loading={isBusy}>
              重试退出
            </Button>
          </Stack>
        </Modal>
      </>
    );
  return (
    <>
      <Button
        size="xs"
        variant="light"
        onClick={() => {
          setOpen(true);
          setError('');
        }}
      >
        登录
      </Button>
      <Modal
        opened={isOpen}
        onClose={handleClose}
        title={
          <Text span fw={650} size="lg">
            登录 LabHerd
          </Text>
        }
        centered
        size="sm"
        closeButtonProps={{ 'aria-label': '关闭登录窗口' }}
      >
        <form onSubmit={handleLogin}>
          <Stack gap="md">
            <Text size="sm" c="dimmed">
              使用工作区账号。查看监控无需登录。
            </Text>
            <TextInput
              data-autofocus
              name="username"
              autoComplete="username"
              label="用户名"
              required
              maxLength={48}
            />
            <PasswordInput
              name="password"
              autoComplete="current-password"
              label="密码"
              required
              visibilityToggleButtonProps={{ 'aria-label': '切换密码可见性' }}
            />
            {error && <Alert color="red">{error}</Alert>}
            <Text size="xs" c="dimmed">
              内网 HTTP 连接未加密，请勿使用服务器密码。
            </Text>
            <Group justify="flex-end">
              <Button variant="default" onClick={handleClose} disabled={isBusy}>
                取消
              </Button>
              <Button type="submit" loading={isBusy}>
                登录
              </Button>
            </Group>
          </Stack>
        </form>
      </Modal>
    </>
  );
}
