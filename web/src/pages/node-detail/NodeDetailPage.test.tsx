import { act, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { makeGpu, makeNode, makeProcess } from '../../test/fixtures';
import { renderRoute } from '../../test/render';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

// 会话查询与节点轮询独立，不能消耗为下一次节点采样准备的响应。
function stubPolling(nodeRequest: () => Promise<Response>) {
  vi.stubGlobal('fetch', (url: string) =>
    url === '/api/v1/workspace/session'
      ? Promise.resolve(Response.json({ enabled: false, user: null }))
      : nodeRequest(),
  );
}

describe('NodeDetailPage', () => {
  it('shows host info, gpus and all disks', async () => {
    const fetchMock = vi.fn().mockResolvedValue(Response.json(makeNode()));
    vi.stubGlobal('fetch', fetchMock);
    renderRoute('/nodes/gpu-01');

    expect(await screen.findByRole('heading', { name: '10.10.3.21' })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/nodes/gpu-01', expect.anything());
    expect(screen.getByText('Intel(R) Xeon(R) Gold 6248R')).toBeInTheDocument();
    expect(screen.getByText('GPU（3）')).toBeInTheDocument();
    expect(screen.getByText('磁盘（6）')).toBeInTheDocument();
    // 全部磁盘都列出，剩余最多的 /data3 排第一行。
    const rows = screen.getAllByRole('row');
    expect(rows.some((r) => r.textContent?.startsWith('/data3'))).toBe(true);
  });

  it('shows not found for unknown nodes', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(Response.json({ error: 'node not found' }, { status: 404 })),
    );
    renderRoute('/nodes/nope');
    expect(await screen.findByText('节点不存在')).toBeInTheDocument();
  });
});

it('shows login and effective users, memory, container and process age', async () => {
  const node = makeNode();
  node.gpus[0]!.processes = [
    makeProcess(),
    makeProcess({
      pid: 8,
      user: '',
      login_user: '',
      memory_used_bytes: null,
      started_at: null,
      command: 'Xorg',
      graphics_only: true,
    }),
  ];
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(node)));
  renderRoute('/nodes/gpu-01');
  const proc = (await screen.findByText('python')).closest('tr');
  for (const value of ['alice', '运行身份 root', '1234', '30 分钟', '512M', 'abcdef012345']) {
    expect(proc).toHaveTextContent(value);
  }
  expect(screen.getByText('Xorg（图形）').closest('tr')).toHaveTextContent('未知用户');
});

it('hides small desktop processes on busy GPUs while keeping both training jobs', async () => {
  const desktop = (pid: number, command: string, mib: number) =>
    makeProcess({ pid, command, graphics_only: true, memory_used_bytes: mib * 1024 ** 2 });
  const first = makeGpu(0, 0.88, 3.4);
  first.processes = [
    desktop(1, 'Xorg', 74),
    desktop(2, 'gnome-shell', 27),
    makeProcess({ pid: 3, sm_utilization_ratio: 0.89, memory_used_bytes: 3.3 * 1024 ** 3 }),
  ];
  const second = makeGpu(1, 1, 16.7);
  second.processes = [
    desktop(1, 'Xorg', 4),
    makeProcess({ pid: 4, sm_utilization_ratio: 0.98, memory_used_bytes: 16.7 * 1024 ** 3 }),
  ];
  const node = makeNode({ gpus: [first, second] });
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(node)));
  const user = userEvent.setup();
  renderRoute('/nodes/gpu-01');
  const toggle = await screen.findByLabelText(/隐藏轻量进程/);
  expect(screen.getAllByText(/（图形）/)).toHaveLength(3);
  await user.click(toggle);
  expect(screen.queryAllByText(/（图形）/)).toHaveLength(0);
  expect(screen.getByText('已隐藏 3 个轻量进程')).toBeInTheDocument();
  expect(screen.getAllByText('python')).toHaveLength(2);
  expect(screen.getAllByText('满载')).toHaveLength(2);
  await user.click(toggle);
  expect(screen.getAllByText(/（图形）/)).toHaveLength(3);
});

it('hides previous processes and free labels when disconnected', async () => {
  const node = makeNode({ status: 'lost' });
  node.gpus[0]!.processes = [makeProcess()];
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(node)));
  renderRoute('/nodes/gpu-01');
  expect(await screen.findByText(/暂无有效进程快照/)).toBeInTheDocument();
  expect(screen.queryByText('python')).toBeNull();
  expect(screen.queryByText('空闲')).toBeNull();
});

it('recovers on the next poll after a temporary 404 without retrying immediately', async () => {
  vi.useFakeTimers();
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json(makeNode()))
    .mockResolvedValueOnce(Response.json({ error: 'node not found' }, { status: 404 }))
    .mockResolvedValueOnce(Response.json(makeNode({ ip: '10.0.0.8' })));
  stubPolling(fetchMock);
  renderRoute('/nodes/gpu-01');
  const advance = async (ms: number) => {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  };
  await advance(100);
  expect(screen.getByText('10.10.3.21')).toBeInTheDocument();
  await advance(5000);
  expect(screen.getByText('节点不存在')).toBeInTheDocument();
  await advance(4000);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  await advance(1000);
  expect(fetchMock).toHaveBeenCalledTimes(3);
  expect(screen.getByText('10.0.0.8')).toBeInTheDocument();
});

it('shows device rates, link usage, host pressure and sample timing', async () => {
  const node = makeNode({ sample_received_at: '2026-11-09T09:00:08.300Z', collection_ms: 43 });
  Object.assign(node.host, {
    load5: 3,
    load15: 2,
    io_wait_ratio: 0.07,
    uptime_seconds: 90061,
    swap_total_bytes: 0,
    networks: [
      {
        device: 'eno1',
        speed_mbps: 1000,
        receive_bytes_per_second: 62500000,
        transmit_bytes_per_second: 1048576,
      },
    ],
    block_devices: [
      {
        device: 'sda',
        kind: 'SSD',
        mount_points: ['/', '/home'],
        read_bytes_per_second: 0,
        write_bytes_per_second: null,
        await_ms: 6.34,
        busy_ratio: 0.9,
      },
    ],
  });
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(node)));
  renderRoute('/nodes/gpu-01');
  const card = (await screen.findByText('eno1')).closest('tr');
  expect(card).toHaveTextContent('1.0 MiB/s');
  expect(card).toHaveTextContent('1000 Mbps');
  expect(card).toHaveTextContent('50%');
  const disk = screen.getByText('SSD').closest('tr');
  expect(disk).toHaveTextContent('/、/home');
  expect(disk).toHaveTextContent('0 B/s');
  expect(disk).toHaveTextContent('—');
  expect(disk).toHaveTextContent('6.3 ms');
  expect(disk).toHaveTextContent('90%');
  for (const value of ['7%', '未启用', '1 天 1 小时', '12.50 / 3.00 / 2.00', '43 ms', '8300 ms'])
    expect(screen.getByText(value)).toBeInTheDocument();
  expect(screen.getByText(/请检查两端时钟/)).toBeInTheDocument();
});

it.each([
  ['failed', /GPU 进程采集失败/],
  ['stale', /进程快照已过期/],
  ['waiting', /正在等待本次连接的首份进程快照/],
  ['future', /进程采样时间超前/],
] as const)('explains a %s snapshot without showing an idle GPU', async (status, message) => {
  const node = makeNode({
    processes_at: null,
    processes_status: status,
    sample_status: 'fresh',
    gpus: [{ ...makeGpu(0, 0, 0), load: 'unknown', processes: null }],
  });
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json(node)));
  renderRoute('/nodes/gpu-01');
  expect(await screen.findByText(message)).toBeInTheDocument();
  expect(screen.queryByText('当前没有 GPU 进程')).toBeNull();
  expect(screen.queryByText('空闲')).toBeNull();
});

it('keeps a valid skewed snapshot and marks expired metrics on the next poll', async () => {
  vi.useFakeTimers();
  const node = makeNode({
    sample_received_at: '2026-11-09T09:00:30Z',
    processes_received_at: '2026-11-09T09:00:31Z',
    freshness_source: 'session',
    processes_status: 'fresh',
    sample_status: 'fresh',
    gpus: [makeGpu(0, 0, 0)],
  });
  const stale = { ...node, sample_status: 'stale', gpus: [{ ...node.gpus[0], load: 'unknown' }] };
  stubPolling(
    vi.fn().mockResolvedValueOnce(Response.json(node)).mockResolvedValueOnce(Response.json(stale)),
  );
  renderRoute('/nodes/gpu-01');
  await act(async () => vi.advanceTimersByTimeAsync(100));
  expect(screen.getByText('Controller 会话计时')).toBeInTheDocument();
  expect(screen.getByText(/可能存在时钟偏差/)).toBeInTheDocument();
  expect(screen.getAllByText(/· 有效/)).toHaveLength(2);
  expect(screen.getByText('空闲')).toBeInTheDocument();
  await act(async () => vi.advanceTimersByTimeAsync(5000));
  expect(screen.getByText(/GPU 指标已过期/)).toBeInTheDocument();
  expect(screen.queryByText('空闲')).toBeNull();
});
