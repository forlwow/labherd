import { Alert, Badge, Button, Group, Modal, Paper, Stack, Text } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { workspaceGet, type Notices } from '../../api/results';
import { send, workspaceError } from '../../api/workspace';
import type { RunDialogSelection } from './RunDialog';
import classes from './RunOutput.module.css';

interface Props {
  userID: string;
  onOpen: (value: RunDialogSelection) => void;
  onError: (e: unknown) => void;
}
export function RunNotices({ userID, onOpen, onError }: Props) {
  const [opened, setOpened] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const queryKey = ['run-notices', userID];
  const client = useQueryClient();
  const query = useQuery({
    queryKey,
    refetchInterval: opened ? 8000 : 20000,
    gcTime: 0,
    retry: false,
    queryFn: ({ signal }) => workspaceGet<Notices>({ userID, onError }, 'notifications', signal),
  });
  const unread = query.data?.unread ?? 0;
  async function mark(id?: string) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const updated = await send<Notices>('notifications/read', 'POST', id ? { id } : {}, userID);
      await client.cancelQueries({ queryKey });
      client.setQueryData(queryKey, updated);
    } catch (e) {
      onError(e);
      setError(workspaceError(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <Button
        size="xs"
        variant="light"
        onClick={() => {
          setOpened(true);
          void query.refetch();
        }}
      >
        实验通知{unread > 0 && ' · ' + unread + ' 未读'}
      </Button>
      <Modal opened={opened} onClose={() => setOpened(false)} title="实验通知" size="lg">
        <Stack gap="sm">
          <Group justify="space-between">
            <Text size="sm" c="dimmed">
              未读优先，每次显示最多 50 条
            </Text>
            <Button
              variant="subtle"
              size="xs"
              disabled={!unread || busy}
              onClick={() => void mark()}
            >
              全部标为已读
            </Button>
          </Group>
          {(error || query.isError) && (
            <Alert color="orange">{error || workspaceError(query.error)}</Alert>
          )}
          {!query.data?.notifications?.length && !query.isError && (
            <Text size="sm">{query.isPending ? '正在读取…' : '暂无通知'}</Text>
          )}
          {query.data?.notifications?.map((event) => (
            <Paper withBorder p="sm" key={event.id} className={classes.wrap}>
              <Group gap="xs">
                {!event.read && (
                  <Badge size="xs" color={event.kind.endsWith('failed') ? 'red' : 'blue'}>
                    未读
                  </Badge>
                )}
                <Text size="xs" c="dimmed">
                  {new Date(event.created_at).toLocaleString('zh-CN')}
                </Text>
                {!event.read && (
                  <Button
                    size="compact-xs"
                    ml="auto"
                    variant="subtle"
                    disabled={busy}
                    onClick={() => void mark(event.id)}
                  >
                    标为已读
                  </Button>
                )}
              </Group>
              <Group justify="space-between" gap="xs" mt={6}>
                <Text size="sm">{event.message}</Text>
                {event.run_id && (
                  <Button
                    size="compact-xs"
                    variant="light"
                    onClick={() => {
                      setOpened(false);
                      onOpen({
                        id: event.run_id,
                        cancel: false,
                        detail: true,
                        tasks: /^(pull|clean)_/.test(event.kind),
                      });
                    }}
                  >
                    查看 #{event.run_id.slice(0, 8)}
                  </Button>
                )}
              </Group>
            </Paper>
          ))}
        </Stack>
      </Modal>
    </>
  );
}
