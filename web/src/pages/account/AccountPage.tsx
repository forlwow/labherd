import {
  Alert,
  Badge,
  Button,
  Card,
  Code,
  Container,
  Group,
  Modal,
  NativeSelect,
  PasswordInput,
  SimpleGrid,
  Skeleton,
  Stack,
  Tabs,
  Text,
  TextInput,
  Title,
} from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useState, type FormEvent } from 'react';
import { useOutletContext, useSearchParams } from 'react-router';
import { fetchAccounts, fetchMembers, type Member, type ServerAccount } from '../../api/accounts';
import { ApiError } from '../../api/client';
import { useNodeList } from '../../api/useNodeList';
import type { SessionState } from '../../api/useSession';
import { send, workspaceError, type Account } from '../../api/workspace';

import { AccountCheck } from './AccountCheck';

type Actions = { user: Account; onDenied: () => void };
type Submit = (fields: FormData) => Promise<void>;

function RequestForm({
  children,
  onSave,
  onDenied,
  label,
  color,
}: {
  children: React.ReactNode;
  onSave: Submit;
  onDenied: () => void;
  label: string;
  color?: string;
}) {
  const [error, setError] = useState('');
  const [isBusy, setBusy] = useState(false);
  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (isBusy) return;
    const data = new FormData(e.currentTarget);
    if (data.has('confirm') && data.get('confirm') !== data.get('password')) {
      setError('两次输入的密码不一致');
      return;
    }
    setBusy(true);
    setError('');
    try {
      await onSave(data);
    } catch (err) {
      if (err instanceof ApiError && (err.status === 401 || err.status === 403)) onDenied();
      else setError(workspaceError(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={handleSubmit}>
      <Stack gap="md">
        {children}
        {error && <Alert color="red">{error}</Alert>}
        <Group justify="end">
          <Button type="submit" loading={isBusy} color={color}>
            {label}
          </Button>
        </Group>
      </Stack>
    </form>
  );
}

function PasswordFields() {
  return (
    <>
      <PasswordInput
        name="password"
        label="新密码"
        autoComplete="new-password"
        description="请使用独立口令，单行非空，最多 72 字节。"
        required
      />
      <PasswordInput name="confirm" label="确认新密码" autoComplete="new-password" required />
    </>
  );
}

function Servers({ user, onDenied }: Actions) {
  const nodes = useNodeList();
  const accounts = useQuery({
    queryKey: ['accounts', user.id],
    queryFn: ({ signal }) => fetchAccounts(user.id, signal),
    refetchInterval: 5000,
    retry: false,
    gcTime: 0,
  });
  const [dialog, setDialog] = useState<{ item: ServerAccount; remove: boolean } | null>(null);
  const [notice, setNotice] = useState('');
  const mapped = new Map(accounts.data?.accounts.map((a) => [a.node_id, a]));
  const live = new Map(nodes.data?.map((n) => [n.node_id, n]));
  const ids = Array.from(new Set([...live.keys(), ...mapped.keys()]));
  if (accounts.isPending) return <Skeleton height={96} />;
  if (accounts.isError)
    return (
      <Alert color="red">
        {workspaceError(accounts.error)}{' '}
        <Button variant="subtle" onClick={() => void accounts.refetch()}>
          刷新
        </Button>
      </Alert>
    );
  const selected = dialog?.item;
  async function handleSave(data: FormData) {
    if (!dialog) return;
    const { item, remove } = dialog;
    await send(
      'accounts',
      'POST',
      remove
        ? { ...item, remove }
        : {
            ...item,
            account: String(data.get('account')).trim(),
            ssh_host: String(data.get('ssh_host')).trim(),
          },
      user.id,
    );
    setDialog(null);
    setNotice(
      remove
        ? '已移除网页登记。本机配置和文件均保留。'
        : '已保存。请在开发机核对并导入，已运行的 Runner 不会自动切换账号。',
    );
    await accounts.refetch();
  }
  return (
    <Stack>
      <Card withBorder padding="md">
        <Stack gap="xs">
          <Group justify="space-between">
            <Text fw={600}>在开发机初始化 CLI</Text>
            <Badge tt="none" variant="light" color={accounts.data.runner_online ? 'teal' : 'gray'}>
              个人 Runner{' '}
              {accounts.data.runner_online === undefined
                ? '状态未知'
                : accounts.data.runner_online
                  ? '在线'
                  : '离线'}
            </Badge>
          </Group>
          <Text size="sm">
            先在下方登记各节点已有的 Linux 账号，用户名可以不同。然后在开发机运行
          </Text>
          <Code block>{'labherd init --controller ' + window.location.origin}</Code>
          <Text size="xs" c="dimmed">
            用 {user.username} 登录，逐台核对 SSH 和个人目录。安装公钥、临时试写和启动 Runner
            都由本人确认。网页不接收服务器密码或密钥。
          </Text>
          <Text size="xs" c="dimmed">
            每 5 秒刷新。下方是最近一次 init 的检查摘要，权限变化后请重新运行。原配置会保留，可用
            --config 指定新文件。
          </Text>
        </Stack>
      </Card>
      {notice && (
        <Alert color="teal" withCloseButton onClose={() => setNotice('')}>
          {notice}
        </Alert>
      )}
      {nodes.isError && <Alert color="orange">节点列表暂不可用。已登记的账号仍可管理。</Alert>}
      {!ids.length && !nodes.isPending && (
        <Text size="sm">暂无节点，请检查监控 Agent 是否已上线。</Text>
      )}
      <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="sm">
        {ids.map((id) => {
          const node = live.get(id);
          const item = mapped.get(id);
          return (
            <Card key={id} withBorder padding="md">
              <Group justify="space-between" wrap="nowrap">
                <Text fw={600} truncate title={id}>
                  {id}
                </Text>
                <Badge
                  style={{ flexShrink: 0 }}
                  color={node?.status === 'online' ? 'teal' : 'gray'}
                  variant="light"
                >
                  {node?.status === 'online'
                    ? '在线'
                    : node?.status === 'lost'
                      ? '失联'
                      : node
                        ? '离线'
                        : '未上报'}
                </Badge>
              </Group>
              <Text size="sm" c="dimmed" truncate>
                {node?.ip || node?.hostname || '暂无监控地址'}
              </Text>
              <Text
                my="md"
                ff="monospace"
                size="sm"
                style={{ overflowWrap: 'anywhere' }}
                c={item ? undefined : 'dimmed'}
              >
                {item ? item.account + '@' + item.ssh_host : '未登记'}
              </Text>
              {item && <AccountCheck latest={accounts.data.checks?.[id]} />}
              <Group justify="end" gap="xs" mt="auto">
                {item && (
                  <Button
                    size="xs"
                    color="red"
                    variant="subtle"
                    onClick={() => setDialog({ item, remove: true })}
                  >
                    移除
                  </Button>
                )}
                <Button
                  size="xs"
                  variant="light"
                  onClick={() =>
                    setDialog({
                      item: item ?? { node_id: id, account: '', ssh_host: '', revision: '' },
                      remove: false,
                    })
                  }
                >
                  {item ? '编辑账号' : '登记账号'}
                </Button>
              </Group>
            </Card>
          );
        })}
      </SimpleGrid>
      <Modal
        centered
        opened={!!dialog}
        onClose={() => setDialog(null)}
        title={
          dialog?.remove ? '移除登记' : selected?.revision ? '编辑服务器账号' : '登记服务器账号'
        }
      >
        {dialog && (
          <RequestForm
            label={dialog.remove ? '确认移除' : '保存账号'}
            onSave={handleSave}
            onDenied={onDenied}
            color={dialog.remove ? 'red' : undefined}
          >
            <Text fw={500} style={{ overflowWrap: 'anywhere' }}>
              {dialog.item.node_id}
            </Text>
            {dialog.remove ? (
              <Text size="sm">
                只移除 {dialog.item.account}@{dialog.item.ssh_host} 的网页登记。保留 Linux
                账号、文件、本机 SSH 和 Runner 授权。
              </Text>
            ) : (
              <>
                <TextInput
                  required
                  name="account"
                  label="Linux 用户名"
                  defaultValue={dialog.item.account}
                  autoComplete="off"
                  maxLength={64}
                />
                <TextInput
                  required
                  name="ssh_host"
                  label="SSH 主机名或别名"
                  description="可填本人确认的 IP。端口、跳板机和密钥在本机 SSH 配置中设置。"
                  defaultValue={dialog.item.ssh_host}
                  maxLength={253}
                  autoComplete="off"
                />
              </>
            )}
          </RequestForm>
        )}
      </Modal>
    </Stack>
  );
}

const labels = { create: '创建用户', reset: '重置密码', enable: '启用账号', disable: '停用账号' };
type Operation = { action: 'create' } | { action: 'reset' | 'enable' | 'disable'; member: Member };
function Members({ user, onDenied }: Actions) {
  const members = useQuery({
    queryKey: ['members', user.id],
    queryFn: ({ signal }) => fetchMembers(user.id, signal),
    retry: false,
    gcTime: 0,
  });
  const [op, setOp] = useState<Operation | null>(null);
  const [notice, setNotice] = useState('');
  async function handleSave(data: FormData) {
    if (!op) return;
    const target =
      op.action === 'create'
        ? { username: String(data.get('username')).trim(), role: data.get('role') }
        : { id: op.member.id };
    await send(
      'users',
      'POST',
      {
        action: op.action,
        ...target,
        ...(data.has('password') ? { password: data.get('password') } : {}),
      },
      user.id,
    );
    setNotice(labels[op.action] + '成功');
    setOp(null);
    await members.refetch();
  }
  if (members.isPending) return <Skeleton height={100} />;
  if (members.isError)
    return (
      <Alert color="red">
        {workspaceError(members.error)}{' '}
        <Button onClick={() => void members.refetch()} variant="subtle">
          刷新
        </Button>
      </Alert>
    );
  return (
    <Stack gap="sm">
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          共 {members.data.users.length} 个账号 · 管理员授权由部署端维护
        </Text>
        <Button size="xs" onClick={() => setOp({ action: 'create' })}>
          创建用户
        </Button>
      </Group>
      {notice && (
        <Alert color="teal" withCloseButton onClose={() => setNotice('')}>
          {notice}
        </Alert>
      )}
      {members.data.users.map((m) => (
        <Card withBorder key={m.id} padding="sm">
          <Group justify="space-between">
            <Group gap="xs">
              <Text fw={600} style={{ overflowWrap: 'anywhere' }}>
                {m.username}
              </Text>
              <Badge variant="light" color={m.admin ? 'blue' : 'gray'}>
                {m.admin ? '管理员' : m.role === 'viewer' ? '只读' : '普通用户'}
              </Badge>
              {m.disabled && (
                <Badge color="red" variant="light">
                  已停用
                </Badge>
              )}
            </Group>
            {!m.admin && m.id !== user.id && (
              <Group gap="xs">
                <Button
                  size="xs"
                  variant="subtle"
                  onClick={() => setOp({ action: 'reset', member: m })}
                >
                  重置密码
                </Button>
                <Button
                  size="xs"
                  color={m.disabled ? 'teal' : 'red'}
                  variant="light"
                  onClick={() => setOp({ action: m.disabled ? 'enable' : 'disable', member: m })}
                >
                  {m.disabled ? '启用' : '停用'}
                </Button>
              </Group>
            )}
          </Group>
        </Card>
      ))}
      <Modal centered opened={!!op} title={op && labels[op.action]} onClose={() => setOp(null)}>
        {op && (
          <RequestForm
            label={'确认' + labels[op.action]}
            onSave={handleSave}
            onDenied={onDenied}
            color={op.action === 'disable' ? 'red' : undefined}
          >
            {op.action === 'create' ? (
              <>
                <TextInput
                  name="username"
                  required
                  label="用户名"
                  maxLength={48}
                  autoComplete="off"
                />
                <NativeSelect
                  label="角色"
                  name="role"
                  data={[
                    { value: 'user', label: '普通用户' },
                    { value: 'viewer', label: '只读' },
                  ]}
                />
              </>
            ) : (
              <Text fw={600}>{op.member.username}</Text>
            )}
            {(op.action === 'reset' || op.action === 'create') && <PasswordFields />}
            {(op.action === 'disable' || op.action === 'reset') && (
              <Alert color="orange">
                此用户的网页和 CLI 会话会失效，Runner 将断开。已启动的容器可能继续运行，Linux
                账号和文件不变。
              </Alert>
            )}
            {op.action === 'enable' && <Text>恢复工作区访问，需重新登录。</Text>}
          </RequestForm>
        )}
      </Modal>
    </Stack>
  );
}

export function AccountPage() {
  const session = useOutletContext<SessionState>();
  const [params, setParams] = useSearchParams();
  const [passwordChanged, setPasswordChanged] = useState(false);
  const user = session.data?.user;
  if (session.isPending) return <Skeleton height={140} />;
  if (!user || session.isError || session.verifying)
    return (
      <Alert>
        {session.isError || session.verifying
          ? '正在核对登录状态，请稍后重试。'
          : passwordChanged
            ? '密码已更新，请重新登录。'
            : '请从右上角登录后管理账号。'}
      </Alert>
    );
  const canManage = user.role === 'user';
  const tab =
    params.get('tab') === 'users' && user.admin
      ? 'users'
      : params.get('tab') === 'password' || !canManage
        ? 'password'
        : 'servers';
  const props = { user, onDenied: () => session.revoke(user.id) };
  async function handlePassword(data: FormData) {
    if (!user) return;
    await send(
      'password',
      'POST',
      { current: data.get('current'), password: data.get('password') },
      user.id,
    );
    await session.update({ enabled: true, user: null });
    setPasswordChanged(true);
  }
  return (
    <Container size="md" px={0}>
      <Stack gap="md">
        <Group justify="space-between">
          <Title order={2}>账号设置</Title>
          <Text c="dimmed" truncate>
            {user.username}
          </Text>
        </Group>
        <Tabs
          key={user.id + '/' + session.identityVersion}
          value={tab}
          onChange={(v) => {
            if (v) setParams({ tab: v });
          }}
          keepMounted={false}
        >
          <Tabs.List>
            {canManage && <Tabs.Tab value="servers">服务器账号</Tabs.Tab>}
            <Tabs.Tab value="password">修改密码</Tabs.Tab>
            {user.admin && <Tabs.Tab value="users">用户管理</Tabs.Tab>}
          </Tabs.List>
          {canManage && (
            <Tabs.Panel value="servers" pt="md">
              <Servers {...props} />
            </Tabs.Panel>
          )}
          <Tabs.Panel value="password" pt="md">
            <Card withBorder maw={500}>
              <RequestForm label="更新密码并退出" onDenied={props.onDenied} onSave={handlePassword}>
                <PasswordInput
                  name="current"
                  label="当前密码"
                  required
                  autoComplete="current-password"
                />
                <PasswordFields />
                <Text size="sm" c="dimmed">
                  修改后所有网页和 CLI 会话将失效，个人 Runner 需要重新登录并启动。内网 HTTP
                  未加密，请勿复用服务器密码。
                </Text>
              </RequestForm>
            </Card>
          </Tabs.Panel>
          {user.admin && (
            <Tabs.Panel value="users" pt="md">
              <Members {...props} />
            </Tabs.Panel>
          )}
        </Tabs>
      </Stack>
    </Container>
  );
}
