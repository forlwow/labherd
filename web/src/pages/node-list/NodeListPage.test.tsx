import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { makeGpu, makeNode, makeProcess } from '../../test/fixtures';
import { renderRoute } from '../../test/render';

function stubNodes(nodes: unknown[]) {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockImplementation(() => Promise.resolve(Response.json({ nodes }))),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

describe('NodeListPage', () => {
  it('lists online nodes before lost ones and counts free gpus', async () => {
    stubNodes([
      makeNode({ node_id: 'b', ip: '10.0.0.9', status: 'lost' }),
      makeNode({ node_id: 'a', ip: '10.0.0.10', gpus: [makeGpu(0, 0, 0), makeGpu(1, 0.9, 20)] }),
    ]);
    renderRoute('/');
    const cards = await screen.findAllByTestId('node-card');
    expect(cards[0]).toHaveTextContent('10.0.0.10');
    expect(cards[1]).toHaveTextContent('10.0.0.9');
    // 失联节点的 GPU 不计入：在线节点 2 张卡，1 张空闲。
    expect(screen.getByText('空闲 GPU').nextSibling).toHaveTextContent('1 / 2');
  });

  it('shows an empty state', async () => {
    stubNodes([]);
    renderRoute('/');
    expect(await screen.findByText(/还没有节点接入/)).toBeInTheDocument();
  });

  it('shows an error when the first request fails', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    renderRoute('/');
    expect(await screen.findByText('无法连接 Controller')).toBeInTheDocument();
  });
});

it('filters using confirmed idle GPUs and lists each compute owner once', async () => {
  const gpu = makeGpu(0, 0, 1);
  gpu.load = 'low';
  gpu.processes = [
    makeProcess(),
    makeProcess({ pid: 5 }),
    makeProcess({ pid: 7, login_user: 'bob' }),
  ];
  const idle = makeGpu(1, 0, 0);
  idle.load_since = '2026-11-09T08:50:00Z';
  stubNodes([
    makeNode({ node_id: 'a', gpus: [gpu] }),
    makeNode({ node_id: 'b', ip: '10.0.0.7', gpus: [idle] }),
  ]);
  renderRoute('/');
  expect(await screen.findByText('alice、bob')).toBeInTheDocument();
  expect(screen.getByText('低负载占用')).toBeInTheDocument();
  expect(screen.getByText('已空闲 10 分钟')).toBeInTheDocument();
  await userEvent.click(screen.getByLabelText('只看有空闲 GPU 的节点'));
  expect(screen.getAllByTestId('node-card')).toHaveLength(1);
  expect(screen.getByTestId('node-card')).toHaveTextContent('10.0.0.7');
  expect(screen.getByText('空闲 GPU').nextSibling).toHaveTextContent('1 / 2');
});

it('shares the optional display filter with the process table without marking the card free', async () => {
  const gpu = makeGpu(0, 0.01, 0.4);
  gpu.load = 'low';
  gpu.processes = [makeProcess({ sm_utilization_ratio: 0.02 })];
  const node = makeNode({ gpus: [gpu] });
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockImplementation((url: string) =>
        Promise.resolve(Response.json(url.endsWith('/nodes') ? { nodes: [node] } : node)),
      ),
  );
  const user = userEvent.setup();
  renderRoute('/');
  const toggle = await screen.findByLabelText(/隐藏轻量进程/);
  expect(toggle).not.toBeChecked();
  expect(screen.getByText('alice')).toBeInTheDocument();
  await user.click(toggle);
  expect(screen.queryByText('alice')).toBeNull();
  expect(screen.getByText('已隐藏 1 个轻量进程')).toBeInTheDocument();
  expect(screen.getByText('空闲 GPU').nextSibling).toHaveTextContent('0 / 1');
  await user.click(screen.getByText('10.10.3.21'));
  expect(await screen.findByText('GPU 进程')).toBeInTheDocument();
  const detailToggle = screen.getByLabelText(/隐藏轻量进程/);
  expect(detailToggle).toBeChecked();
  expect(screen.getByText('已隐藏 1 个轻量进程')).toBeInTheDocument();
  expect(screen.queryByText('当前没有 GPU 进程')).toBeNull();
  expect(screen.queryByText('python')).toBeNull();
  await user.click(detailToggle);
  expect(screen.getByText('python').closest('tr')).toHaveTextContent('2%');
});
