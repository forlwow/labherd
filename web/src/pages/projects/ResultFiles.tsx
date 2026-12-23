import { Alert, Button, Group, NativeSelect, Stack, Text, UnstyledButton } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError } from '../../api/client';
import {
  decodeBytes,
  readResult,
  type Area,
  type FileEntry,
  type Item,
  type Operation,
  type ResultAccess,
} from '../../api/results';
import { workspaceError } from '../../api/workspace';
import { formatBytes } from '../../utils/format';
import { ActionHint } from './ActionHint';
import { OutputReader } from './RunOutput';
import type { OutputWindow } from './terminal';
import classes from './RunOutput.module.css';

interface Props {
  access: ResultAccess;
  initialArea: Area;
  finished: boolean;
  streams: Map<string, OutputWindow>;
  onPreview: (request: Operation) => void;
  busy: boolean;
}
function fileInfo(entry: FileEntry) {
  return [
    entry.kind === 'file'
      ? formatBytes(entry.size)
      : entry.kind === 'directory'
        ? '目录'
        : '不支持的类型',
    new Date(entry.modified).toLocaleString('zh-CN'),
  ].join(' · ');
}
function PullButton({
  item,
  onPreview,
  busy,
  directory,
}: Pick<Props, 'onPreview' | 'busy'> & { item: Item; directory?: boolean }) {
  const scope = !item.path
    ? '全部' + (item.area === 'output' ? '结果' : '日志')
    : directory
      ? '此目录'
      : '此文件';
  return (
    <ActionHint
      text={
        '按原相对路径把目标机上的' +
        scope +
        '复制到开发机。预览大小、位置与冲突后再确认，保留远端原件。'
      }
    >
      <Button
        variant="light"
        size="xs"
        disabled={busy}
        aria-label={'取回' + scope + (item.path ? ' ' + item.path : '')}
        onClick={() => onPreview({ action: 'pull', ...item })}
      >
        {item.path ? '取回' : '取回' + scope}
      </Button>
    </ActionHint>
  );
}

export function ResultFiles(props: Props) {
  const { access, busy, onPreview } = props;
  const [area, setArea] = useState<Area>(props.initialArea);
  const [directory, setDirectory] = useState('');
  const [file, setFile] = useState('');
  const [pages, setPages] = useState<string[]>([]);
  const cursor = pages.at(-1);
  function navigate(path: string) {
    setFile('');
    setDirectory(path);
    setPages([]);
  }
  const list = useQuery({
    queryKey: ['result-files', access.userID, access.id, area, directory, cursor],
    enabled: !file,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: ({ signal }) =>
      readResult(access, { action: 'files', area, path: directory, limit: 40, cursor }, signal),
  });
  const entries = list.data?.entries ?? [];
  return (
    <Stack gap="xs" className={classes.wrap}>
      <Group justify="space-between" gap="xs">
        <Group gap={6}>
          <NativeSelect
            size="xs"
            aria-label="文件位置"
            value={area}
            data={[
              { value: 'output', label: '训练结果' },
              { value: 'logs', label: '训练与检查日志' },
            ]}
            onChange={(e) => {
              setArea(e.currentTarget.value as Area);
              navigate('');
            }}
          />
          {file ? (
            <Button variant="subtle" size="xs" onClick={() => setFile('')}>
              返回文件列表
            </Button>
          ) : (
            <Button variant="subtle" size="xs" onClick={() => void list.refetch()}>
              刷新目录
            </Button>
          )}
        </Group>
        <PullButton
          item={{ area, path: file || directory }}
          onPreview={onPreview}
          busy={busy}
          directory={!file}
        />
      </Group>
      <Group gap={4}>
        <Button size="compact-xs" variant="subtle" onClick={() => navigate('')}>
          {area}/
        </Button>
        {directory &&
          directory.split('/').map((part, index, path) => (
            <UnstyledButton
              key={index}
              fz="xs"
              onClick={() => navigate(path.slice(0, index + 1).join('/'))}
            >
              {part} /
            </UnstyledButton>
          ))}
        {file && (
          <Text fw={600} size="xs">
            {file.split('/').at(-1)}
          </Text>
        )}
      </Group>
      {file ? (
        <FileView {...props} item={{ area, path: file }} key={area + '/' + file} />
      ) : (
        <>
          <Text size="xs" c="dimmed">
            点文件名在线查看，内容不保存到开发机。取回需要单独确认。
          </Text>
          {list.isError && (
            <Alert color="orange">
              {workspaceError(list.error)}{' '}
              {cursor && (
                <Button size="compact-xs" onClick={() => setPages([])}>
                  返回第一页
                </Button>
              )}
            </Alert>
          )}
          {list.isPending ? (
            <Text size="sm" role="status">
              正在读取目录…
            </Text>
          ) : (
            !entries.length && !list.isError && <Text size="sm">目录为空</Text>
          )}
          <div>
            {entries.map((entry) => {
              const path = [directory, entry.name].filter(Boolean).join('/');
              const allowed = entry.kind === 'directory' || entry.kind === 'file';
              return (
                <div key={entry.name} className={classes.entry}>
                  <div className={classes.wrap}>
                    <UnstyledButton
                      fz="sm"
                      disabled={!allowed}
                      c={allowed ? 'blue' : 'dimmed'}
                      onClick={() => (entry.kind === 'directory' ? navigate(path) : setFile(path))}
                    >
                      {entry.name}
                      {entry.kind === 'directory' && '/'}
                    </UnstyledButton>
                    <Text size="xs" c="dimmed">
                      {fileInfo(entry)}
                    </Text>
                  </div>
                  {allowed && (
                    <PullButton
                      item={{ area, path }}
                      busy={busy}
                      onPreview={onPreview}
                      directory={entry.kind === 'directory'}
                    />
                  )}
                </div>
              );
            })}
          </div>
          {(cursor || list.data?.cursor) && (
            <Group gap="xs">
              <Button
                variant="default"
                size="xs"
                disabled={!cursor}
                onClick={() => setPages(pages.slice(0, -1))}
              >
                上一页
              </Button>
              <Text size="xs">第 {pages.length + 1} 页</Text>
              <Button
                variant="default"
                size="xs"
                disabled={!list.data?.cursor}
                onClick={() => setPages([...pages, list.data!.cursor!])}
              >
                下一页
              </Button>
            </Group>
          )}
        </>
      )}
    </Stack>
  );
}

const MAX_IMAGE_BYTES = 4 << 20;
const IMAGE_TYPES: Record<string, string> = {
  jpg: 'jpeg',
  jpeg: 'jpeg',
  png: 'png',
  gif: 'gif',
  webp: 'webp',
};
async function loadImage(access: ResultAccess, item: Item, entry: FileEntry, signal: AbortSignal) {
  let offset = 0;
  let cursor: string | undefined;
  let binary = '';
  while (offset < entry.size) {
    const part = await readResult(
      access,
      { ...item, action: 'read', offset, limit: 262144, cursor },
      signal,
    );
    const bytes = decodeBytes(part.data);
    if (
      part.reset ||
      part.entry?.version !== entry.version ||
      !bytes.length ||
      offset + bytes.length !== part.next_offset ||
      part.next_offset > entry.size
    )
      throw new ApiError(409, '图片正在变化，请稍后刷新。');
    binary += atob(part.data!);
    offset = part.next_offset;
    cursor = part.cursor;
  }
  return btoa(binary);
}
function FileView({ access, item, finished, streams }: Props & { item: Item }) {
  const stat = useQuery({
    queryKey: ['result-stat', access.userID, access.id, item],
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: ({ signal }) => readResult(access, { action: 'stat', ...item }, signal),
  });
  const entry = stat.data?.entry;
  const extension = item.path.split('.').at(-1)?.toLowerCase() ?? '';
  const type = Object.hasOwn(IMAGE_TYPES, extension) ? IMAGE_TYPES[extension] : undefined;
  const image = useQuery({
    queryKey: ['result-image', access.userID, access.id, item, entry?.version],
    enabled:
      !!type && !!entry && entry.kind === 'file' && entry.size > 0 && entry.size <= MAX_IMAGE_BYTES,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: ({ signal }) => loadImage(access, item, entry!, signal),
  });
  const binary =
    /\.(pt|pth|safetensors|ckpt|h5|pkl|bin|npy|npz|zip|gz|tar|pdf|mp4)$/i.test(item.path) ||
    item.path.includes('events.out.tfevents');
  if (stat.isPending)
    return (
      <Text size="sm" role="status">
        正在核对文件…
      </Text>
    );
  return (
    <>
      <Group gap="xs">
        {entry && (
          <Text size="xs" c="dimmed">
            {fileInfo(entry)}
          </Text>
        )}
        <Button
          size="compact-xs"
          variant="subtle"
          onClick={async () => {
            await stat.refetch();
            if (image.isError) void image.refetch();
          }}
        >
          刷新属性
        </Button>
      </Group>
      {stat.isError || !entry || entry.kind !== 'file' ? (
        <Alert color="orange">
          {stat.isError ? workspaceError(stat.error) : '文件类型已变化，请返回目录刷新。'}
        </Alert>
      ) : type ? (
        entry.size > MAX_IMAGE_BYTES || !entry.size ? (
          <Text size="sm">仅预览不超过 4 MiB 的非空图片，可按需取回原图。</Text>
        ) : image.isError ? (
          <Alert color="orange">{workspaceError(image.error)}</Alert>
        ) : image.data ? (
          <img
            className={classes.thumbnail}
            alt={entry.name}
            src={'data:image/' + type + ';base64,' + image.data}
          />
        ) : (
          <Text role="status" size="sm">
            正在载入图片…
          </Text>
        )
      ) : binary ? (
        <Text size="sm">二进制文件仅显示属性，可以取回开发机后查看。</Text>
      ) : (
        <OutputReader
          access={access}
          item={item}
          finished={finished}
          streams={streams}
          fromStart={!/\.(log|jsonl|csv)$/i.test(item.path)}
        />
      )}
    </>
  );
}
