import { requestJSON } from './client';
import type { Candidate } from './preparations';
import { send, type ResourceKind } from './workspace';

export const kinds = {
  environment: '环境',
  dataset: '数据集',
  code: '代码',
  input: '附加输入',
  output: '输出',
};
export type Kind = keyof typeof kinds;
export const actions = { copy: '复制', move: '移动', clean: '清理' };
export type Operation = keyof typeof actions;
export type Reference = { id: string; name: string; archived: boolean; revision: number };
export type Asset = {
  kind: Kind;
  asset_id: string;
  name: string;
  source: string;
  projects: Reference[];
  detached?: boolean;
};
export interface Location {
  id: string;
  asset_id: string;
  kind: Kind;
  node_id: string;
  mount: string;
  root: string;
  path: string;
  source?: string;
  copy_id?: string;
  bytes: number;
  files: number;
  current?: boolean;
  unverified?: boolean;
}
export interface StorageView {
  runner: { name: string; storage_ops?: boolean; nodes: Candidate[] } | null;
  assets: Asset[];
  locations: Location[];
  scanned_at: string | null;
  errors: Record<string, string> | null;
  busy: boolean;
  last_job?: {
    state: 'queued' | 'running' | 'done' | 'failed';
    request: { action: Operation | 'scan' };
    result?: { message: string };
  };
}
export type Selection = { action: Operation; id: string; node_id?: string; root?: string };
export type Plan = Selection & { confirm: string; projects: Reference[]; from: Location };
export type Deletion = {
  confirm: string;
  projects: Reference[];
  resource: Reference;
  deleted: boolean;
};

export function fetchStorage(userID: string, signal: AbortSignal) {
  return requestJSON<StorageView>('/api/v1/workspace/storage', {
    signal,
    cache: 'no-store',
    headers: { 'X-LabHerd-User': userID },
  });
}
export function storagePlan(userID: string, selection: Selection) {
  return send<Plan>('storage', 'POST', selection, userID);
}
export function queueStorage(
  userID: string,
  selection: (Selection & { confirm: string }) | { action: 'scan' },
) {
  return send<{ id: string }>('storage', 'POST', selection, userID);
}
export function deleteRegistration(
  userID: string,
  kind: ResourceKind,
  id: string,
  confirm?: string,
) {
  return send<Deletion>(
    kind + '/' + encodeURIComponent(id) + '/delete',
    'POST',
    { confirm },
    userID,
  );
}
export function projectNames(refs: Reference[]) {
  return refs.map((p) => p.name + (p.archived ? '（已归档）' : '')).join('、') || '暂无关联项目';
}
