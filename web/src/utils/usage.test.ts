import { describe, expect, it } from 'vitest';
import { makeDisk, makeGpu, makeNode, makeProcess } from '../test/fixtures';
import {
  countGpus,
  diskColor,
  gpuLoad,
  sortDisksByFree,
  sortNodes,
  visibleProcesses,
} from './usage';

describe('gpuLoad', () => {
  it('uses the server state even with low utilization and memory', () => {
    expect(gpuLoad({ ...makeGpu(0, 0, 0.3), load: 'low' })).toBe('low');
    expect(gpuLoad({ ...makeGpu(0, 0, 23), load: 'busy' })).toBe('busy');
    expect(gpuLoad({ ...makeGpu(0, 0, 0), processes: null })).toBe('unknown');
  });

  it('is unknown without samples', () => {
    expect(gpuLoad(makeGpu(0, null, null))).toBe('unknown');
  });
});

describe('disks', () => {
  it('sorts by available space, most first', () => {
    const sorted = sortDisksByFree([
      makeDisk('/a', 1, 10),
      makeDisk('/b', 1, 500),
      makeDisk('/c', 8, 100),
    ]);
    expect(sorted.map((d) => d.mount_point)).toEqual(['/b', '/c', '/a']);
  });

  it('colors only nearly full disks', () => {
    expect(diskColor(makeDisk('/', 1, 600))).toBe('gray.6');
    expect(diskColor(makeDisk('/', 1, 80))).toBe('yellow');
    expect(diskColor(makeDisk('/', 1, 20))).toBe('red');
  });
});

describe('sortNodes', () => {
  it('puts online first and orders ips numerically', () => {
    const nodes = [
      makeNode({ node_id: 'a', ip: '10.0.0.10', status: 'offline' }),
      makeNode({ node_id: 'b', ip: '10.0.0.10' }),
      makeNode({ node_id: 'c', ip: '10.0.0.9' }),
      makeNode({ node_id: 'd', ip: '10.0.0.2', status: 'lost' }),
    ];
    expect(sortNodes(nodes).map((n) => n.node_id)).toEqual(['c', 'b', 'd', 'a']);
  });
});

describe('countGpus', () => {
  it('counts only online nodes', () => {
    const nodes = [makeNode(), makeNode({ status: 'lost' })];
    expect(countGpus(nodes)).toEqual({ freeCount: 1, totalCount: 3 });
  });
});

describe('visibleProcesses', () => {
  it('uses memory alone only for graphics-only processes with missing SM usage', () => {
    const gpu = makeGpu(0, 1, 18);
    const graphics = { graphics_only: true, sm_utilization_ratio: null };
    gpu.processes = [
      makeProcess({ ...graphics, pid: 1 }),
      makeProcess({ ...graphics, pid: 2, sm_utilization_ratio: 0.1 }),
      makeProcess({ ...graphics, pid: 3, memory_used_bytes: 513 * 1024 ** 2 }),
      makeProcess({ ...graphics, pid: 4, memory_used_bytes: null }),
      makeProcess({ pid: 5, sm_utilization_ratio: null }),
    ];
    expect(visibleProcesses(gpu, true).map((p) => p.pid)).toEqual([2, 3, 4, 5]);
    expect(visibleProcesses({ ...gpu, load: 'unknown' }, true)).toHaveLength(5);
  });

  it('filters by both metrics without changing the original processes or state', () => {
    const gpu = makeGpu(0, 0.92, 19);
    gpu.processes = [
      makeProcess({ pid: 1, sm_utilization_ratio: 0.09 }),
      makeProcess({ pid: 2, sm_utilization_ratio: 0.1 }),
      makeProcess({ pid: 3, sm_utilization_ratio: 0, memory_used_bytes: 513 * 1024 ** 2 }),
      makeProcess({ pid: 4, sm_utilization_ratio: 0, memory_used_bytes: null }),
      makeProcess({ pid: 5, sm_utilization_ratio: null }),
    ];
    expect(visibleProcesses(gpu, true).map((p) => p.pid)).toEqual([2, 3, 4, 5]);
    expect(visibleProcesses(gpu, false)).toHaveLength(5);
    expect(gpuLoad(gpu)).toBe('busy');
  });

  it('uses only valid fallback data and keeps unknowns visible', () => {
    const gpu = makeGpu(0, 0.01, 0.3);
    gpu.load = 'low';
    gpu.processes = [
      makeProcess(),
      makeProcess({ pid: 2, sm_utilization_ratio: 0.4 }),
      makeProcess({ pid: 3, memory_used_bytes: null }),
    ];
    expect(visibleProcesses(gpu, true).map((p) => p.pid)).toEqual([2, 3]);
    expect(visibleProcesses({ ...gpu, utilization_ratio: null }, true)).toHaveLength(3);
    expect(visibleProcesses({ ...gpu, load: 'unknown' }, true)).toHaveLength(3);
    expect(visibleProcesses({ ...gpu, processes: null }, true)).toEqual([]);
  });
});
