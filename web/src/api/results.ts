import { ApiError, requestJSON } from './client';
import type { TransferProgress } from './preparations';
import { send } from './workspace';

export interface ResultAccess {
  userID: string;
  id: string;
  onError: (error: unknown) => void;
}
export type Area = 'logs' | 'output';
export type Item = { area: Area; path: string };
export type FileRead = Item & {
  action: 'files' | 'read' | 'stat';
  offset?: number;
  limit?: number;
  tail?: number;
  cursor?: string;
};
export type Operation = (Item & { action: 'pull'; overwrite?: boolean }) | { action: 'clean' };
export interface FileEntry {
  name: string;
  kind: 'file' | 'directory' | 'other';
  size: number;
  modified: string;
  version?: string;
}
export interface FileResult {
  entries?: FileEntry[];
  entry?: FileEntry;
  data?: string;
  next_offset?: number;
  eof?: boolean;
  cursor?: string;
  reset?: boolean;
  version?: string;
  bytes?: number;
  files?: number;
  destination?: string;
  conflicts?: number;
  message?: string;
}
export interface ResultTask {
  id: string;
  run_id: string;
  request: Operation & { version?: string };
  state: 'queued' | 'running' | 'ready' | 'done' | 'failed';
  result?: FileResult;
  progress?: TransferProgress;
  error?: string;
  updated_at: string;
}
export interface Notices {
  notifications: {
    id: string;
    run_id: string;
    kind: string;
    message: string;
    read: boolean;
    created_at: string;
  }[];
  unread: number;
}

export async function workspaceGet<T>(
  access: Pick<ResultAccess, 'userID' | 'onError'>,
  path: string,
  signal: AbortSignal,
) {
  try {
    return await requestJSON<T>('/api/v1/workspace/' + path, {
      signal,
      cache: 'no-store',
      headers: { 'X-LabHerd-User': access.userID },
    });
  } catch (e) {
    if (e instanceof ApiError && [401, 403].includes(e.status)) access.onError(e);
    throw e;
  }
}

export function submitResult(
  access: ResultAccess,
  request: FileRead | Operation,
  signal?: AbortSignal,
) {
  return send<ResultTask>(
    'runs/' + encodeURIComponent(access.id) + '/results',
    'POST',
    request,
    access.userID,
    signal,
  );
}

function wait(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', abort);
      resolve();
    }, 350);
    function abort() {
      clearTimeout(timer);
      reject(signal.reason);
    }
    if (signal.aborted) abort();
    else signal.addEventListener('abort', abort, { once: true });
  });
}

// Only transient reads auto-submit. Pull and cleanup wait for user confirmation.
export async function readResult(access: ResultAccess, request: FileRead, signal: AbortSignal) {
  let task: ResultTask;
  try {
    task = await submitResult(access, request, signal);
  } catch (e) {
    if (e instanceof ApiError && [401, 403].includes(e.status)) access.onError(e);
    throw e;
  }
  while (task.state === 'queued' || task.state === 'running') {
    await wait(signal);
    task = await workspaceGet<ResultTask>(access, 'results/' + encodeURIComponent(task.id), signal);
  }
  if (task.run_id !== access.id || task.state !== 'done' || !task.result) {
    throw new ApiError(422, task.error || '没有读到文件，请检查对应实验的输出位置');
  }
  return task.result;
}

export function decodeBytes(data = '') {
  return Uint8Array.from(atob(data), (c) => c.charCodeAt(0));
}
