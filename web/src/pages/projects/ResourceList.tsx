import {
  Alert,
  Badge,
  Button,
  Group,
  Modal,
  Paper,
  SegmentedControl,
  Stack,
  Text,
  Title,
} from '@mantine/core';
import { useState } from 'react';
import { deleteRegistration, projectNames, type Deletion } from '../../api/storage';
import {
  workspaceError,
  type Project,
  type Resource,
  type ResourceKind,
} from '../../api/workspace';
import { ResourceDialog, type SaveResource } from './ResourceDialog';
import classes from './ProjectsPage.module.css';

interface Props {
  userID: string;
  onError: (e: unknown) => void;
  onDeleted: (result: Deletion) => void;
  kind: ResourceKind;
  locked: boolean;
  resources: Resource[];
  projects: Project[];
  onSave: SaveResource;
}

interface Dialog {
  resource?: Resource;
  isArchiving?: boolean;
}

export function ResourceList({
  kind,
  resources,
  projects,
  onSave,
  locked,
  userID,
  onError,
  onDeleted,
}: Props) {
  const [deletion, setDeletion] = useState<Deletion | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  async function remove(id: string, confirm?: string) {
    if (busy) return;
    setMessage('');
    setBusy(true);
    try {
      const result = await deleteRegistration(userID, kind, id, confirm);
      if (result.deleted) {
        setDeletion(null);
        onDeleted(result);
      } else setDeletion(result);
    } catch (e) {
      setDeletion(null);
      setMessage(workspaceError(e));
      onError(e);
    } finally {
      setBusy(false);
    }
  }
  const [view, setView] = useState('active');
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const isData = kind === 'datasets';
  const label = isData ? '数据集' : '环境';
  const archived = resources.filter((item) => item.archived).length;
  const filtered = resources.filter((item) => item.archived === (view === 'archived'));
  const usage = new Map<string, string[]>();
  for (const project of projects) {
    const id = isData ? project.dataset_id : project.environment_id;
    if (!id) continue;
    const names = usage.get(id) ?? [];
    names.push(project.name + (project.archived ? '（已归档）' : ''));
    usage.set(id, names);
  }
  return (
    <Stack gap="md">
      {!locked && (
        <>
          <Group justify="space-between">
            <SegmentedControl
              size="sm"
              value={view}
              onChange={setView}
              data={[
                { label: `使用中 (${resources.length - archived})`, value: 'active' },
                { label: `已归档 (${archived})`, value: 'archived' },
              ]}
            />
            <Button
              size="sm"
              onClick={() => setDialog({})}
              leftSection={<span aria-hidden="true">＋</span>}
            >
              新建{label}
            </Button>
          </Group>
          {message && <Alert color="orange">{message}</Alert>}
          {deletion && (
            <Modal
              opened
              onClose={() => {
                if (!busy) setDeletion(null);
              }}
              centered
              title={'删除' + label + '登记 · ' + deletion.resource.name}
              closeOnClickOutside={false}
            >
              <Stack className={classes.wrap}>
                <Text size="sm">将解除 {deletion.projects.length} 个项目的关联</Text>
                <Text size="sm" fw={600}>
                  {projectNames(deletion.projects)}
                </Text>
                <Alert color="orange">
                  项目中的{label}
                  选择和对应的磁盘偏好将清空。保留所有原件和托管副本，之后可在存储页单独清理。
                </Alert>
                <Group justify="flex-end">
                  <Button variant="default" disabled={busy} onClick={() => setDeletion(null)}>
                    取消
                  </Button>
                  <Button
                    color="red"
                    loading={busy}
                    onClick={() => void remove(deletion.resource.id, deletion.confirm)}
                  >
                    确认删除登记
                  </Button>
                </Group>
              </Stack>
            </Modal>
          )}
          {filtered.length === 0 ? (
            <Paper withBorder px="lg" py={54} ta="center">
              <Text fw={600}>
                {view === 'active' ? '暂无使用中的' : '暂无归档'}
                {label}
              </Text>
              <Text mt="xs" size="sm" c="dimmed">
                {view === 'archived'
                  ? '恢复后可在新项目中重新选择。'
                  : isData
                    ? '登记名称和目录后，多个项目可以复用同一份数据集。'
                    : '填写开发机上的 Conda 环境名，创建项目时即可选择。'}
              </Text>
            </Paper>
          ) : (
            filtered.map((item) => {
              const names = usage.get(item.id) ?? [];
              return (
                <Paper component="article" key={item.id} withBorder p="md" className={classes.wrap}>
                  <Group align="flex-start" justify="space-between" gap="sm">
                    <Stack gap={5} style={{ minWidth: 0 }}>
                      <Group gap="xs">
                        <Title order={3} size="md">
                          {item.name}
                        </Title>
                        <Badge color={isData ? 'teal' : 'blue'} variant="light" tt="none">
                          {isData ? '数据集' : 'Conda'}
                        </Badge>
                      </Group>
                      {item.path && (
                        <Text size="sm" ff="monospace">
                          {item.path}
                        </Text>
                      )}
                      {item.description && (
                        <Text size="sm" c="dimmed">
                          {item.description}
                        </Text>
                      )}
                      {names.length ? (
                        <details className={classes.references}>
                          <summary>关联 {names.length} 个项目</summary>
                          <Text size="sm" mt={4}>
                            {names.join('、')}
                          </Text>
                        </details>
                      ) : (
                        <Text size="xs" c="dimmed">
                          尚未关联项目
                        </Text>
                      )}
                    </Stack>
                    <Group gap="xs">
                      {!item.archived && (
                        <Button
                          variant="default"
                          size="xs"
                          onClick={() => setDialog({ resource: item })}
                        >
                          编辑
                        </Button>
                      )}
                      <Button
                        variant="subtle"
                        size="xs"
                        color={item.archived ? 'blue' : 'gray'}
                        onClick={() => setDialog({ resource: item, isArchiving: true })}
                      >
                        {item.archived ? '恢复' : '归档'}
                      </Button>
                      <Button
                        variant="subtle"
                        size="xs"
                        color="red"
                        disabled={busy}
                        onClick={() => void remove(item.id)}
                      >
                        删除登记
                      </Button>
                    </Group>
                  </Group>
                </Paper>
              );
            })
          )}
        </>
      )}
      {dialog && (
        <ResourceDialog
          {...dialog}
          locked={locked}
          projects={projects}
          kind={kind}
          related={dialog.resource ? usage.get(dialog.resource.id) : undefined}
          onSave={onSave}
          onClose={(saved) => {
            setDialog(null);
            if (saved && !saved.archived) setView('active');
          }}
        />
      )}
    </Stack>
  );
}
