import { ApiError, requestJSON } from './client';
import type { Candidate, Target, TransferProgress } from './preparations';
import type { Location } from './storage';
import { send } from './workspace';

export interface RunPlan {
  argv: string[];
  inputs:
    | {
        from: Omit<Location, 'id'> & { name: string };
        dest: string;
        root: string;
        content: string;
        copy: boolean;
      }[]
    | null;
  image: string;
  image_id: string;
  digest: string;
  snapshot_id: string;
  output_path: string;
  snapshot_bytes: number;
  transfer_bytes: number;
  code_transfer_bytes: number;
  shortfall_bytes?: number;
}

export const RUN_STATES = {
  inspecting: '检查中',
  ready: '待确认',
  preparing: '准备中',
  waiting: '等待显卡',
  building: '构建中',
  starting: '启动中',
  running: '运行中',
  unknown: '待核实',
  succeeded: '已完成',
  failed: '失败',
  canceled: '已取消',
};

export interface Run {
  name?: string;
  note?: string;
  confirmed?: boolean;
  last_output_at?: string;
  diagnosis?: { kind: string; summary: string; evidence?: string };
  id: string;
  work: {
    project_id: string;
    project_name: string;
    revision: number;
    target: Target;
    source_path: string;
    output_path: string;
    dataset_path: string;
  };
  command?: string;
  argv?: string[];
  environment?: string;
  hold?: boolean;
  plan?: RunPlan;
  state: keyof typeof RUN_STATES;
  message?: string;
  cancel_requested?: boolean;
  progress?: TransferProgress;
  container?: string;
  exit_code?: number;
  operator?: string;
  output_path?: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  finished_at?: string;
}

export interface RunList {
  more?: boolean;
  results?: boolean;
  runner: { name: string; results?: boolean; execution?: boolean; nodes: Candidate[] } | null;
  runs: Run[];
}

export interface RunRequest {
  name?: string;
  argv?: string[];
  project_id: string;
  revision: number;
  target: Target;
  command?: string;
  hold: boolean;
}

export function isPreview(run: Run) {
  return run.state === 'inspecting' || run.state === 'ready';
}

export function isFinished(run: Run) {
  return run.state === 'failed' || run.state === 'succeeded' || run.state === 'canceled';
}

export async function fetchRuns(userID: string, signal: AbortSignal) {
  try {
    const result = await requestJSON<RunList>('/api/v1/workspace/runs', {
      signal,
      cache: 'no-store',
      headers: { 'X-LabHerd-User': userID },
    });
    return Array.isArray(result.runs) ? result : null;
  } catch (error) {
    // An independently updated web build must still work with older Controllers.
    if (error instanceof ApiError && error.status === 404) return null;
    throw error;
  }
}

export function previewRun(userID: string, request: RunRequest) {
  return send<Run>('runs/preview', 'POST', request, userID);
}

export function updateRun(
  userID: string,
  id: string,
  action: 'confirm' | 'cancel',
  previewOnly = false,
) {
  return send<Run>(
    'runs/' + encodeURIComponent(id) + '/' + action,
    'POST',
    previewOnly ? { preview_only: true } : {},
    userID,
  );
}

// Same quoting rules as the Runner's single-command shlex parser. An unchanged
// rerun still sends argv directly, including empty and punctuation arguments.
export function displayCommand(run: Run) {
  const args = run.plan?.argv ?? run.argv;
  return (
    args
      ?.map((value) =>
        /^[a-zA-Z0-9_./=@:+,-]+$/.test(value) ? value : "'" + value.replaceAll("'", "'\\''") + "'",
      )
      .join(' ') ??
    run.command ??
    ''
  );
}
