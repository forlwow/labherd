import { afterEach, expect, it, vi } from 'vitest';
import { readResult } from './results';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const access = { userID: 'user', id: 'run', onError: vi.fn() };
const request = { action: 'read', area: 'logs', path: 'stdout.log', offset: 0 } as const;
const task = { id: 'read', run_id: access.id, request };

it('polls the claimed read without resubmitting it or caching file bytes', async () => {
  vi.useFakeTimers();
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ ...task, state: 'queued' }, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ ...task, state: 'running' }))
    .mockResolvedValueOnce(Response.json({ ...task, state: 'done', result: { eof: true } }));
  vi.stubGlobal('fetch', fetch);
  const signal = new AbortController().signal;
  const output = readResult(access, request, signal);
  await vi.advanceTimersByTimeAsync(800);
  await expect(output).resolves.toEqual({ eof: true });
  expect(fetch).toHaveBeenCalledTimes(3);
  expect(fetch).toHaveBeenNthCalledWith(
    1,
    '/api/v1/workspace/runs/run/results',
    expect.objectContaining({
      method: 'POST',
      signal,
      body: JSON.stringify(request),
    }),
  );
  for (const n of [2, 3])
    expect(fetch).toHaveBeenNthCalledWith(
      n,
      '/api/v1/workspace/results/read',
      expect.objectContaining({
        cache: 'no-store',
        signal,
        headers: expect.objectContaining({ 'X-LabHerd-User': access.userID }),
      }),
    );
});

it('stops polling when the view closes and revokes access when the account changes', async () => {
  vi.useFakeTimers();
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ ...task, state: 'queued' }))
    .mockResolvedValueOnce(Response.json({ ...task, state: 'queued' }))
    .mockResolvedValueOnce(Response.json({ error: '账号已变更' }, { status: 403 }));
  vi.stubGlobal('fetch', fetch);
  const abandoned = new AbortController();
  const output = readResult(access, request, abandoned.signal);
  await vi.advanceTimersByTimeAsync(100);
  abandoned.abort();
  await expect(output).rejects.toMatchObject({ name: 'AbortError' });
  await vi.advanceTimersByTimeAsync(800);
  expect(fetch).toHaveBeenCalledTimes(1);
  const denied = expect(
    readResult(access, request, new AbortController().signal),
  ).rejects.toMatchObject({ status: 403 });
  await vi.advanceTimersByTimeAsync(800);
  await denied;
  expect(access.onError).toHaveBeenCalledWith(expect.objectContaining({ status: 403 }));
});
