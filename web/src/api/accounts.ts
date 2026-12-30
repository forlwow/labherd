import { requestJSON } from './client';
import type { Account } from './workspace';

export interface ServerAccount {
  node_id: string;
  account: string;
  ssh_host: string;
  revision: string;
}
export interface Member extends Pick<Account, 'username' | 'role' | 'admin' | 'id'> {
  disabled: boolean;
}

type CheckStatus = 'pass' | 'fail' | 'unknown';
export interface LatestCheck {
  checked_at: string;
  check: {
    local: boolean;
    connection: CheckStatus;
    gpu: CheckStatus;
    docker: CheckStatus;
    rsync: CheckStatus;
    disks: { mount: string; status: CheckStatus | 'access'; code?: string }[];
  };
}

export function fetchAccounts(userID: string, signal: AbortSignal) {
  return requestJSON<{
    accounts: ServerAccount[];
    checks?: Record<string, LatestCheck>;
    runner_online?: boolean;
  }>('/api/v1/workspace/accounts', {
    signal,
    cache: 'no-store',
    headers: { 'X-LabHerd-User': userID },
  });
}
export function fetchMembers(userID: string, signal: AbortSignal) {
  return requestJSON<{ users: Member[] }>('/api/v1/workspace/users', {
    signal,
    cache: 'no-store',
    headers: { 'X-LabHerd-User': userID },
  });
}
