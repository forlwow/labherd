import { Alert, Button, Group, Modal, Stack, Text, TextInput } from '@mantine/core';
import { useState, type FormEvent } from 'react';
import {
  workspaceError,
  type Resource,
  type Project,
  type ResourceDraft,
  type ResourceKind,
} from '../../api/workspace';

import { datasetConflict } from './projectConfig';

export type SaveResource = (
  kind: ResourceKind,
  draft: ResourceDraft,
  id?: string,
) => Promise<Resource>;

interface Props {
  kind: ResourceKind;
  resource?: Resource;
  isArchiving?: boolean;
  related?: string[];
  initialValue?: string;
  locked: boolean;
  projects?: Project[];
  onSave: SaveResource;
  onClose: (saved?: Resource) => void;
}

export function ResourceDialog({
  kind,
  resource,
  isArchiving,
  related = [],
  initialValue,
  locked,
  projects,
  onSave,
  onClose,
}: Props) {
  const isData = kind === 'datasets';
  const label = isData ? '数据集' : '环境';
  const action = isArchiving ? (resource?.archived ? '恢复' : '归档') : resource ? '编辑' : '新建';
  const [draft, setDraft] = useState<ResourceDraft>(() => ({
    name: resource?.name ?? (!isData && initialValue ? initialValue : ''),
    path: isData ? (resource?.path ?? initialValue ?? '') : undefined,
    description: resource?.description ?? '',
    revision: resource?.revision ?? 0,
    archived: isArchiving ? !resource?.archived : false,
  }));
  const [isBusy, setBusy] = useState(false);
  const [error, setError] = useState('');

  if (locked) return null;
  const conflicting =
    isData &&
    resource &&
    resource.path !== draft.path &&
    projects?.find(
      (p) =>
        p.dataset_id === resource.id &&
        datasetConflict(p.source_path, draft.path ?? '', p.output_path),
    );
  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isBusy || conflicting) return;
    setBusy(true);
    setError('');
    try {
      const saved = await onSave(kind, draft, resource?.id);
      onClose(saved);
    } catch (err) {
      setError(workspaceError(err));
      setBusy(false);
    }
  }

  return (
    <Modal
      opened
      onClose={() => !isBusy && onClose()}
      title={action + label}
      centered
      closeOnClickOutside={false}
      closeButtonProps={{ 'aria-label': '关闭' + label + '窗口' }}
    >
      <form onSubmit={handleSubmit}>
        <Stack gap="sm">
          {isArchiving ? (
            <Text size="sm" style={{ overflowWrap: 'anywhere' }}>
              {action}「{resource?.name}」？
              {resource?.archived
                ? '恢复后可在项目中重新选择。'
                : '已有项目保留关联，新项目将无法选择。'}
              此操作不会改动文件。
            </Text>
          ) : (
            <>
              <TextInput
                required
                data-autofocus
                autoComplete="off"
                maxLength={128}
                label={isData ? '数据集名称' : 'Conda 环境名'}
                placeholder={isData ? 'COCO 2017' : 'vision-cu12'}
                disabled={isBusy}
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.currentTarget.value })}
              />
              {isData && (
                <TextInput
                  required
                  autoComplete="off"
                  maxLength={1024}
                  label="数据集目录"
                  placeholder="/data/datasets/coco"
                  disabled={isBusy}
                  value={draft.path}
                  onChange={(e) => setDraft({ ...draft, path: e.currentTarget.value })}
                />
              )}
              <TextInput
                label="说明"
                placeholder={
                  isData ? '选填，例如版本或样本范围' : '选填，例如 Python 与 PyTorch 版本'
                }
                autoComplete="off"
                maxLength={256}
                disabled={isBusy}
                value={draft.description}
                onChange={(e) => setDraft({ ...draft, description: e.currentTarget.value })}
              />
              {!resource && (
                <Text size="xs" c="dimmed">
                  保存后可供自己的多个项目选择。这里只登记信息，不会
                  {isData ? '复制数据' : '安装环境'}。
                </Text>
              )}
            </>
          )}
          {related.length > 0 && (
            <Alert
              color={isArchiving ? 'blue' : 'orange'}
              title={isArchiving ? '已关联的项目' : '修改会同步到以下项目'}
            >
              <Text size="sm" style={{ overflowWrap: 'anywhere' }}>
                {related.join('、')}
              </Text>
            </Alert>
          )}
          {conflicting && (
            <Alert color="red">新目录与项目「{conflicting.name}」的源码或输出目录冲突。</Alert>
          )}
          {error && <Alert color="red">{error}</Alert>}
          <Group justify="flex-end" mt="xs">
            <Button type="button" variant="default" onClick={() => onClose()} disabled={isBusy}>
              取消
            </Button>
            <Button type="submit" loading={isBusy} disabled={!!conflicting}>
              {isArchiving ? '确认' + action : '保存' + label}
            </Button>
          </Group>
        </Stack>
      </form>
    </Modal>
  );
}
