import type { Target } from './preparations';
import { ApiError, requestJSON } from './client';

export interface Account {
  id: string;
  username: string;
  role: 'user' | 'viewer';
  admin?: boolean;
  expires_at: string | null;
}

export interface Session {
  enabled: boolean;
  user: Account | null;
}

export interface ProjectDraft {
  name: string;
  source_path: string;
  input_paths?: string[];
  environment: string;
  environment_id?: string;
  dataset_path: string;
  dataset_id?: string;
  output_path: string;
  command: string;
  archived: boolean;
  revision: number;
}

export interface Project extends ProjectDraft {
  target?: Target;
  id: string;
  updated_at: string;
}

export type ResourceKind = 'environments' | 'datasets';

export interface ResourceDraft {
  name: string;
  path?: string;
  description: string;
  revision: number;
  archived: boolean;
}

export interface Resource extends ResourceDraft {
  id: string;
  updated_at: string;
}

export interface Catalog {
  environments: Resource[];
  datasets: Resource[];
}

export interface Workspace {
  projects: Project[];
  // Controller versions without the resource catalog still accept manual entries.
  catalog?: Catalog;
}

const BASE = '/api/v1/workspace/';

export function send<T>(
  route: string,
  method: 'POST' | 'PUT',
  data: unknown,
  userID?: string,
  signal?: AbortSignal,
) {
  return requestJSON<T>(BASE + route, {
    method,
    mode: 'same-origin',
    signal,
    headers: {
      'Content-Type': 'application/json',
      'X-LabHerd-Request': 'workspace',
      ...(userID && { 'X-LabHerd-User': userID }),
    },
    body: JSON.stringify(data),
  });
}

export async function fetchSession(signal: AbortSignal): Promise<Session> {
  try {
    return await requestJSON<Session>(BASE + 'session', { signal, cache: 'no-store' });
  } catch (error) {
    // 独立更新的网页仍能与旧版只读 Controller 配合。
    if (error instanceof ApiError && error.status === 404) return { enabled: false, user: null };
    throw error;
  }
}

export function login(username: string, password: string) {
  return send<Session>('login', 'POST', { username, password });
}

export function logout() {
  return send<Session>('logout', 'POST', {});
}

export async function fetchWorkspace(userID: string, signal: AbortSignal): Promise<Workspace> {
  const { projects, environments, datasets } = await requestJSON<
    { projects: Project[] } & Partial<Catalog>
  >(BASE + 'projects', {
    signal,
    cache: 'no-store',
    headers: { 'X-LabHerd-User': userID },
  });
  return { projects, catalog: environments && datasets ? { environments, datasets } : undefined };
}

export function saveResource(
  userID: string,
  kind: ResourceKind,
  draft: ResourceDraft,
  id?: string,
) {
  return id
    ? send<Resource>(kind + '/' + encodeURIComponent(id), 'PUT', draft, userID)
    : send<Resource>(kind, 'POST', draft, userID);
}

export function saveProject(userID: string, draft: ProjectDraft, id?: string) {
  return id
    ? send<Project>('projects/' + encodeURIComponent(id), 'PUT', draft, userID)
    : send<Project>('projects', 'POST', draft, userID);
}

export function workspaceError(error: unknown) {
  return error instanceof ApiError ? error.message : '无法连接工作区，请检查网络后重试';
}

export function projectDraft(p: Project | null): ProjectDraft {
  return {
    name: p?.name ?? '',
    source_path: p?.source_path ?? '',
    input_paths: p?.input_paths,
    environment_id: p?.environment_id,
    dataset_id: p?.dataset_id,
    environment: p?.environment_id ? '' : (p?.environment ?? ''),
    dataset_path: p?.dataset_id ? '' : (p?.dataset_path ?? ''),
    output_path: p?.output_path ?? '',
    command: p?.command ?? '',
    archived: p?.archived ?? false,
    revision: p?.revision ?? 0,
  };
}
