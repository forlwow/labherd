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
import { login, logout, send, workspaceError } from '../api/workspace';
import type { SessionState } from '../api/useSession';

export function AccountMenu({ session }: { session: SessionState }) {
  const [isRegister, setRegister] = useState(false);
  const [notice, setNotice] = useState('');
  const [isOpen, setOpen] = useState(false);
  const [isBusy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const navigate = useNavigate();
  const location = useLocation();
  const user = session.data?.user;

  function handleClose() {
    if (isBusy) return;
    setOpen(false);
    setRegister(false);
    setNotice('');
    setError('');
  }

  async function handleLogin(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isBusy) return;
    const form = new FormData(event.currentTarget);
    setError('');
    setBusy(true);
    try {
      const username = String(form.get('username')).trim();
      const password = String(form.get('password'));
      if (isRegister) {
        if (password !== form.get('confirm')) {
          setError('两次输入的密码不一致');
          return;
        }
        await send('register', 'POST', { username, password });
        setRegister(false);
        setNotice('注册成功，请用新账号登录。');
        return;
      }
      const result = await login(username, password);
      await session.update(result);
      setNotice('');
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
      if (['/projects', '/account'].includes(location.pathname))
        void navigate('/', { replace: true });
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
            <Menu.Label>
              {user.admin ? '管理员' : user.role === 'user' ? '个人账号' : '只读账号'}
            </Menu.Label>
            <Menu.Item component={Link} to="/account">
              账号设置
            </Menu.Item>
            {user.admin && (
              <Menu.Item component={Link} to="/account?tab=users">
                用户管理
              </Menu.Item>
            )}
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
            {isRegister ? '注册 LabHerd' : '登录 LabHerd'}
          </Text>
        }
        centered
        size="sm"
        closeButtonProps={{ 'aria-label': '关闭登录窗口' }}
      >
        <form onSubmit={handleLogin}>
          <Stack gap="md">
            <Text size="sm" c="dimmed">
              {isRegister
                ? '注册后即可使用个人工作区。服务器账号和 SSH 权限需另行配置。'
                : '使用工作区账号。查看监控无需登录。'}
            </Text>
            {notice && <Alert color="teal">{notice}</Alert>}
            <TextInput
              data-autofocus
              name="username"
              autoComplete="username"
              label="用户名"
              required
              maxLength={48}
              description={
                isRegister
                  ? '支持字母、数字、下划线、点和短横线，首字符不能为点或短横线。'
                  : undefined
              }
            />
            <PasswordInput
              name="password"
              key={isRegister ? 'new' : 'existing'}
              autoComplete={isRegister ? 'new-password' : 'current-password'}
              description={isRegister ? '单行非空，最多 72 字节。' : undefined}
              label="密码"
              required
              visibilityToggleButtonProps={{ 'aria-label': '切换密码可见性' }}
            />
            {isRegister && (
              <PasswordInput label="确认密码" name="confirm" required autoComplete="new-password" />
            )}
            {error && <Alert color="red">{error}</Alert>}
            <Text size="xs" c="dimmed">
              内网 HTTP 连接未加密，请勿使用服务器密码。
            </Text>
            <Group justify="space-between" gap="xs">
              <Button
                type="button"
                size="xs"
                variant="subtle"
                px={0}
                disabled={isBusy}
                onClick={() => {
                  setRegister(!isRegister);
                  setError('');
                  setNotice('');
                }}
              >
                {isRegister ? '返回登录' : '注册账号'}
              </Button>
              <Group gap="xs">
                <Button variant="default" onClick={handleClose} disabled={isBusy}>
                  取消
                </Button>
                <Button type="submit" loading={isBusy}>
                  {isRegister ? '确认注册' : '登录'}
                </Button>
              </Group>
            </Group>
          </Stack>
        </form>
      </Modal>
    </>
  );
}
