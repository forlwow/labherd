import {
  Alert,
  Button,
  Group,
  Modal,
  NativeSelect,
  Stack,
  Text,
  Textarea,
  TextInput,
} from '@mantine/core';
import { useState, type FormEvent } from 'react';
import {
  projectDraft,
  type Catalog,
  type Project,
  type ProjectDraft,
  type Resource,
  type ResourceKind,
} from '../../api/workspace';
import { ResourceDialog, type SaveResource } from './ResourceDialog';

import { copyDraft, pathConflict } from './projectConfig';

interface Props {
  copy: boolean;
  locked: boolean;
  refreshFailed: boolean;
  project: Project | null;
  catalog?: Catalog;
  isBusy: boolean;
  error: string;
  onClose: () => void;
  onSave: (draft: ProjectDraft) => void;
  onSaveResource: SaveResource;
}

const FIELDS = [
  { key: 'name', label: '项目名称', example: '图像分割实验', required: true, limit: 80 },
  { key: 'source_path', label: '源码目录', example: '/data/projects/segmentation', required: true },
  { key: 'environment', label: 'Conda 环境', example: 'vision', limit: 128 },
  { key: 'dataset_path', label: '数据集目录', example: '/data/datasets/images' },
  { key: 'output_path', label: '输出目录', example: '/data/experiments/outputs' },
  {
    key: 'command',
    label: '启动命令',
    example: 'python train.py --config configs/train.yaml',
    limit: 2048,
  },
] as const;

interface PickerProps {
  kind: ResourceKind;
  resources: Resource[];
  originalID?: string;
  selected: string;
  manual: string;
  isBusy: boolean;
  onChange: (selected: string, manual: string) => void;
  onCreate: () => void;
}

function ResourcePicker({
  kind,
  resources,
  originalID,
  selected,
  manual,
  isBusy,
  onChange,
  onCreate,
}: PickerProps) {
  const isData = kind === 'datasets';
  const label = isData ? '数据集' : 'Conda 环境';
  const [isManual, setManual] = useState(!selected && !!manual);
  const options = resources.filter((r) => !r.archived || r.id === originalID);
  const item = options.find((r) => r.id === selected);
  const isMissing = !!selected && !item;
  return (
    <Stack gap={5}>
      <Group align="end" gap="xs" wrap="nowrap">
        <NativeSelect
          style={{ flex: 1, minWidth: 0 }}
          label={label}
          disabled={isBusy}
          value={isManual ? 'manual' : selected}
          data={[
            { value: '', label: '暂不设置' },
            ...options.map((r) => ({
              value: r.id,
              label: r.name + (r.archived ? '（已归档）' : ''),
            })),
            ...(isMissing
              ? [{ value: selected, label: '关联资源已不可选，请重新选择', disabled: true }]
              : []),
            { value: 'manual', label: '手动填写，仅用于此项目' },
          ]}
          onChange={(e) => {
            const id = e.currentTarget.value;
            setManual(id === 'manual');
            if (id === 'manual')
              onChange('', isData ? (item?.path ?? manual) : (item?.name ?? manual));
            else onChange(id, '');
          }}
        />
        <Button
          type="button"
          variant="light"
          px="sm"
          aria-label={isData ? '新建数据集' : '新建环境'}
          disabled={isBusy}
          onClick={onCreate}
        >
          ＋ 新建
        </Button>
      </Group>
      {isManual ? (
        <TextInput
          aria-label={isData ? '手填数据集目录' : '手填 Conda 环境名'}
          autoComplete="off"
          maxLength={isData ? 1024 : 128}
          disabled={isBusy}
          placeholder={isData ? '/data/datasets/images' : 'vision'}
          value={manual}
          onChange={(event) => onChange('', event.currentTarget.value)}
        />
      ) : item && (item.path || item.description) ? (
        <Text size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>
          {item.path || item.description}
        </Text>
      ) : null}
    </Stack>
  );
}

export function ProjectEditor({
  project,
  copy,
  locked,
  refreshFailed,
  catalog,
  isBusy,
  error,
  onClose,
  onSave,
  onSaveResource,
}: Props) {
  const [draft, setDraft] = useState(() =>
    copy && project ? copyDraft(project, catalog) : { ...projectDraft(project), archived: false },
  );
  const [inputs, setInputs] = useState(() => draft.input_paths?.join('\n') ?? '');
  const repair = project?.archived && !copy;
  const data = draft.dataset_id
    ? catalog?.datasets.find((r) => r.id === draft.dataset_id)?.path
    : draft.dataset_path;
  const conflict = pathConflict(draft.source_path, data ?? '', draft.output_path);
  const [creating, setCreating] = useState<ResourceKind | null>(null);
  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!isBusy && !conflict) {
      const paths = inputs
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean);
      onSave({ ...draft, input_paths: paths.length || draft.input_paths ? paths : undefined });
    }
  }
  function handleSelection(kind: ResourceKind, id: string, manual: string) {
    setDraft((prev) =>
      kind === 'datasets'
        ? { ...prev, dataset_id: id, dataset_path: manual }
        : { ...prev, environment_id: id, environment: manual },
    );
  }
  if (creating) {
    return (
      <ResourceDialog
        locked={locked}
        kind={creating}
        initialValue={creating === 'datasets' ? draft.dataset_path : draft.environment}
        onSave={onSaveResource}
        onClose={(saved) => {
          if (saved) handleSelection(creating, saved.id, '');
          setCreating(null);
        }}
      />
    );
  }
  if (locked) return null;
  return (
    <Modal
      opened
      onClose={onClose}
      title={
        <Text span fw={650} size="lg">
          {copy ? '复制项目' : repair ? '修正并恢复项目' : project ? '编辑项目' : '新建项目'}
        </Text>
      }
      size="lg"
      centered
      closeButtonProps={{ 'aria-label': '关闭项目编辑器' }}
      closeOnClickOutside={false}
    >
      <form onSubmit={handleSubmit}>
        <Stack gap="sm">
          <Text size="sm" c="dimmed">
            填写开发机上的绝对路径。保存只登记配置信息，不会读取文件或执行命令。
          </Text>
          {copy && (
            <Alert color="blue">
              已清空输出目录，仅保留可用的资源关联。请核对新名称和启动命令中的路径。
            </Alert>
          )}
          {refreshFailed && <Alert color="orange">列表刷新失败，已保存的资源仍可使用。</Alert>}
          {FIELDS.map((field) => {
            if (catalog && (field.key === 'environment' || field.key === 'dataset_path')) {
              const kind = field.key === 'environment' ? 'environments' : 'datasets';
              const id = kind === 'environments' ? 'environment_id' : 'dataset_id';
              return (
                <ResourcePicker
                  key={field.key}
                  kind={kind}
                  resources={catalog[kind]}
                  originalID={copy ? undefined : project?.[id]}
                  selected={draft[id] ?? ''}
                  manual={draft[field.key]}
                  isBusy={isBusy}
                  onChange={(selected, manual) => handleSelection(kind, selected, manual)}
                  onCreate={() => setCreating(kind)}
                />
              );
            }
            return (
              <TextInput
                key={field.key}
                label={field.label}
                placeholder={field.example}
                required={'required' in field}
                maxLength={'limit' in field ? field.limit : 1024}
                data-autofocus={field.key === 'name' || undefined}
                autoComplete="off"
                value={draft[field.key]}
                disabled={isBusy}
                onChange={(event) => setDraft({ ...draft, [field.key]: event.currentTarget.value })}
              />
            );
          })}
          <Text size="xs" c="dimmed">
            请勿在启动命令中填写密码或令牌。
          </Text>
          <Textarea
            label="附加只读输入"
            rows={2}
            value={inputs}
            placeholder="/data/features.pth"
            disabled={isBusy}
            description="可选，每行一个绝对路径，支持文件和目录。项目内的输入将从代码快照排除。"
            onChange={(e) => setInputs(e.currentTarget.value)}
          />
          {conflict && <Alert color="red">{conflict}</Alert>}
          {error && <Alert color="red">{error}</Alert>}
          <Group justify="flex-end" mt="xs">
            <Button type="button" variant="default" onClick={onClose} disabled={isBusy}>
              取消
            </Button>
            <Button type="submit" loading={isBusy} disabled={!!conflict}>
              {repair ? '保存并恢复' : '保存项目'}
            </Button>
          </Group>
        </Stack>
      </form>
    </Modal>
  );
}
