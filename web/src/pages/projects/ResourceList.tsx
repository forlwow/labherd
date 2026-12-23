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
import { ActionHint } from './ActionHint';
import { ResourceDialog, type SaveResource } from './ResourceDialog';
import classes from './ProjectsPage.module.css';

interface Props {
  userID: string;
  onError: (e: unknown) => void;
  onStorage: (id: string) => void;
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
  onStorage,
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
            <div className={classes.cards}>
              {filtered.map((item) => {
                const names = usage.get(item.id) ?? [];
                return (
                  <Paper
                    component="article"
                    key={item.id}
                    withBorder
                    radius="md"
                    p="md"
                    className={classes.card}
                  >
                    <Stack gap="xs">
                      <Group gap="xs" justify="space-between">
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
                          <ul className={classes.names}>
                            {names.map((name) => (
                              <li key={name}>{name}</li>
                            ))}
                          </ul>
                        </details>
                      ) : (
                        <Text size="xs" c="dimmed">
                          尚未关联项目
                        </Text>
                      )}
                      <Group gap={4} className={classes.footer}>
                        <ActionHint text="查看此资源的只读原件和托管副本。可以选择服务器和磁盘，预览后再复制。">
                          <Button size="xs" variant="light" onClick={() => onStorage(item.id)}>
                            查看分布
                          </Button>
                        </ActionHint>
                        {!item.archived && (
                          <Button
                            variant="subtle"
                            size="xs"
                            onClick={() => setDialog({ resource: item })}
                          >
                            编辑
                          </Button>
                        )}
                        <ActionHint text="归档后已有项目仍可使用，其他项目须恢复后才能选用。不会移动或删除文件。">
                          <Button
                            variant="subtle"
                            size="xs"
                            color={item.archived ? 'blue' : 'gray'}
                            onClick={() => setDialog({ resource: item, isArchiving: true })}
                          >
                            {item.archived ? '恢复' : '归档'}
                          </Button>
                        </ActionHint>
                        <ActionHint text="先列出关联项目，确认后解除所有关联并删除登记。磁盘上的原件和副本都会保留。">
                          <Button
                            ml="auto"
                            variant="subtle"
                            size="xs"
                            color="red"
                            disabled={busy}
                            onClick={() => void remove(item.id)}
                          >
                            删除登记
                          </Button>
                        </ActionHint>
                      </Group>
                    </Stack>
                  </Paper>
                );
              })}
            </div>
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
