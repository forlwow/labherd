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

export function fetchAccounts(userID: string, signal: AbortSignal) {
  return requestJSON<{ accounts: ServerAccount[] }>('/api/v1/workspace/accounts', {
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
