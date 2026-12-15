import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { makeGpu, makeNode, makeProcess } from '../../test/fixtures';
import { renderRoute } from '../../test/render';

afterEach(() => {
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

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
