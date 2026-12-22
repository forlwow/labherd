import { requestJSON } from './client';
import { send, type Project } from './workspace';

export const EXTRA_USES = {
  environment: '环境',
  dataset: '数据集',
  output: '输出',
  cache: '编译缓存',
};
export type ExtraUse = keyof typeof EXTRA_USES;
export type Target = {
  node_id: string;
  storage: string;
  gpu_uuid: string;
  paths?: Partial<Record<ExtraUse, string>>;
};
export interface Candidate {
  node_id: string;
  alias: string;
  storage: { path: string; mount: string; uses?: string[] }[];
}
export type Action = 'check' | 'preview' | 'sync';
export interface Job {
  id: string;
  created_at: string;
  confirmable?: boolean;
  state: 'queued' | 'running' | 'done' | 'failed';
  request: {
    action: Action;
    project_id: string;
    revision: number;
    target: Target;
    dataset_path: string;
    preview_id?: string;
  };
  result?: {
    message: string;
    storage?: string;
    gpu_uuid?: string;
    gpu_free: boolean;
    report?: string;
    status?: string;
    usable_bytes: number;
    snapshot_bytes: number;
    transfer_bytes: number;
    shortfall_bytes?: number;
    added: number;
    changed: number;
    deleted: number;
    changes?: string[];
    snapshot?: string;
    digest?: string;
  };
}
export interface Overview {
  runner: { name: string; storage_ops?: boolean; nodes: Candidate[] } | null;
  jobs: Job[];
}

export function fetchPreparations(userID: string, signal: AbortSignal) {
  return requestJSON<Overview>('/api/v1/workspace/preparations', {
    signal,
    cache: 'no-store',
    headers: { 'X-LabHerd-User': userID },
  });
}
export function saveTarget(userID: string, p: Project, target: Target) {
  return send<Project>(
    'targets/' + encodeURIComponent(p.id),
    'PUT',
    { target, revision: p.revision },
    userID,
  );
}
export function submitPreparation(
  userID: string,
  p: Project,
  target: Target,
  action: Action,
  previewID?: string,
) {
  return send<Job>(
    'preparations',
    'POST',
    { project_id: p.id, revision: p.revision, target, action, preview_id: previewID },
    userID,
  );
}
