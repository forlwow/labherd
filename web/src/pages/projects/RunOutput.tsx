import { Alert, Button, Group, NativeSelect, Stack, Text, TextInput } from '@mantine/core';
import { useClipboard } from '@mantine/hooks';
import { useQuery } from '@tanstack/react-query';
import { useEffect, useMemo, useRef, useState } from 'react';
import { readResult, type ResultAccess, type Item } from '../../api/results';
import { workspaceError } from '../../api/workspace';
import { formatBytes } from '../../utils/format';
import {
  appendOutput,
  CHUNK,
  pageRange,
  terminalText,
  trimPage,
  type OutputWindow,
} from './terminal';
import classes from './RunOutput.module.css';

interface Props {
  access: ResultAccess;
  finished: boolean;
  streams: Map<string, OutputWindow>;
}

const STREAMS = [
  { value: 'combined.log', label: '全部输出' },
  { value: 'stdout.log', label: '标准输出 stdout' },
  { value: 'stderr.log', label: '错误输出 stderr' },
  { value: 'split', label: '分开查看两路' },
];

export function RunOutput({
  source,
  onSource,
  ...props
}: Props & { source: string; onSource: (file: string) => void }) {
  return (
    <Stack gap="xs">
      <Group gap="xs">
        <NativeSelect
          size="xs"
          aria-label="输出来源"
          value={source}
          onChange={(e) => onSource(e.currentTarget.value)}
          data={STREAMS}
        />
        <Text size="xs" c="dimmed">
          首次读取末尾 200 行，最多 64 KiB。关闭窗口不影响训练。
        </Text>
      </Group>
      {source === 'split' ? (
        <SplitOutput {...props} />
      ) : (
        <OutputReader {...props} key={source} item={{ area: 'logs', path: source }} />
      )}
    </Stack>
  );
}

function SplitOutput(props: Props) {
  return STREAMS.slice(1, 3).map((stream) => (
    <Stack gap={4} key={stream.value}>
      <Text size="sm" fw={600}>
        {stream.label}
      </Text>
      <OutputReader {...props} item={{ area: 'logs', path: stream.value }} />
    </Stack>
  ));
}

export function OutputReader({
  access,
  finished,
  streams: buffers,
  item,
  fromStart = false,
}: Props & { item: Item; fromStart?: boolean }) {
  const { area, path } = item;
  const [offset, setOffset] = useState<number | null>(fromStart ? 0 : null);
  const [paused, setPaused] = useState(false);
  const [search, setSearch] = useState('');
  const view = useRef<HTMLPreElement>(null);
  const clipboard = useClipboard();
  const key = area + '/' + path;
  const following = offset == null;
  const isMissingCombined = (error: unknown) =>
    key === 'logs/combined.log' &&
    /No such file|\[Errno 2\]|不存在|未找到/.test(workspaceError(error));
  const output = useQuery({
    queryKey: ['result-stream', access.userID, access.id, key, offset],
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    enabled: !paused,
    queryFn: async ({ signal }) => {
      const previous = following ? buffers.get(key) : undefined;
      const part = await readResult(
        access,
        {
          action: 'read',
          area,
          path,
          ...(following
            ? previous
              ? { offset: previous.next, cursor: previous.cursor, limit: CHUNK }
              : { tail: 200, limit: CHUNK }
            : pageRange(offset)),
        },
        signal,
      );
      signal.throwIfAborted();
      const next = appendOutput(previous, part, finished);
      if (!following) return trimPage(next, offset);
      buffers.delete(key);
      if (buffers.size >= 8) buffers.delete(buffers.keys().next().value!);
      buffers.set(key, next);
      return next;
    },
    refetchInterval: ({ state }) => {
      if (!following || paused || (finished && state.error)) return false;
      if (state.error) return !state.data && isMissingCombined(state.error) ? false : 4000;
      if (!state.data?.eof) return 300;
      return finished && state.data.finished ? false : 1600;
    },
    structuralSharing: false,
  });
  const data = output.data ?? (following ? buffers.get(key) : undefined);
  const spans = useMemo(
    () => (data ? terminalText(data.bytes, search, !!(finished && data.eof)) : []),
    [data, finished, search],
  );
  const text = spans.map((s) => s.text).join('');
  useEffect(() => {
    const el = view.current;
    if (el && following && !paused && !search) el.scrollTop = el.scrollHeight;
  }, [following, paused, search, text]);
  if (!data && output.isError && isMissingCombined(output.error)) {
    return (
      <Stack gap="sm">
        <Text size="xs" c="dimmed">
          此实验没有合并日志，分别显示两路输出。
        </Text>
        <SplitOutput access={access} finished={finished} streams={buffers} />
      </Stack>
    );
  }
  function jump(start: number | null) {
    setPaused(false);
    if (start === null) buffers.delete(key);
    if (start === offset) void output.refetch();
    setOffset(start);
  }
  return (
    <Stack gap="xs" className={classes.wrap}>
      <Group gap={6} className={classes.controls}>
        <TextInput
          className={classes.search}
          size="xs"
          placeholder="筛选当前窗口的行"
          aria-label="筛选输出"
          value={search}
          onChange={(e) => setSearch(e.currentTarget.value)}
        />
        {following && (!finished || paused) && (
          <Button size="xs" variant="light" onClick={() => setPaused((v) => !v)}>
            {paused ? '继续跟随' : '暂停跟随'}
          </Button>
        )}
        <Button size="xs" variant="default" disabled={!text} onClick={() => clipboard.copy(text)}>
          {clipboard.copied ? '已复制' : '复制所示内容'}
        </Button>
      </Group>
      {clipboard.error && (
        <Text size="xs" c="orange">
          浏览器不支持自动复制，请手动选中输出。
        </Text>
      )}
      {output.isError && (
        <Alert color="orange">
          {workspaceError(output.error)} {data && '显示上次读取内容。'}{' '}
          <Button size="compact-xs" variant="subtle" onClick={() => void output.refetch()}>
            重试
          </Button>
        </Alert>
      )}
      {data?.reset && (
        <Text size="xs" c="orange">
          文件已被替换或截断，已从新版本重新读取。
        </Text>
      )}
      <pre ref={view} tabIndex={0} aria-label={path} className={classes.terminal}>
        {text
          ? spans.map(({ text, color }, i) => (
              <span key={i} style={{ color }}>
                {text}
              </span>
            ))
          : output.isPending
            ? '正在读取…'
            : search
              ? '当前窗口没有匹配行'
              : '暂无输出'}
      </pre>
      <Group justify="space-between" gap={4}>
        <Text size="xs" c="dimmed">
          {data && formatBytes(data.start) + ' – ' + formatBytes(data.next)}
          {data?.modified && ' · ' + new Date(data.modified).toLocaleString('zh-CN')}
        </Text>
        <Group gap={4}>
          <Button
            size="compact-xs"
            variant="subtle"
            disabled={!data?.start}
            onClick={() => jump(Math.max(0, data!.start - CHUNK))}
          >
            更早
          </Button>
          <Button
            size="compact-xs"
            variant="subtle"
            disabled={!data || data.eof}
            onClick={() => jump(data!.next)}
          >
            下一段
          </Button>
          <Button size="compact-xs" variant="subtle" onClick={() => jump(null)}>
            {finished ? '最新内容' : '跟随最新'}
          </Button>
          <Button size="compact-xs" variant="subtle" onClick={() => void output.refetch()}>
            刷新
          </Button>
        </Group>
      </Group>
    </Stack>
  );
}
