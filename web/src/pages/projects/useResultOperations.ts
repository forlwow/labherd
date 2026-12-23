import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import {
  submitResult,
  workspaceGet,
  type ResultAccess,
  type ResultTask,
  type Operation,
} from '../../api/results';
import { send, workspaceError } from '../../api/workspace';

export function useResultOperations(access: ResultAccess, enabled: boolean) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [selected, setSelected] = useState<ResultTask>();
  const [last, setLast] = useState<ResultTask>();
  const tasks = useQuery({
    queryKey: ['result-tasks', access.userID, access.id],
    enabled,
    retry: false,
    gcTime: 0,
    queryFn: ({ signal }) =>
      workspaceGet<{ tasks: ResultTask[] }>(
        access,
        'results?run_id=' + encodeURIComponent(access.id),
        signal,
      ),
    refetchInterval: (q) =>
      selected ||
      q.state.data?.tasks?.some((t) => ['queued', 'running'].includes(t.state)) ||
      q.state.error
        ? 1600
        : 4000,
  });
  const entries = tasks.data?.tasks ?? [];
  const find = (task?: ResultTask) =>
    entries.find(
      (v) => v.id === task?.id && Date.parse(v.updated_at) >= Date.parse(task!.updated_at),
    ) ?? task;
  const current = find(selected);
  const unavailable =
    busy || entries.some((task) => task.state === 'queued' || task.state === 'running');
  async function submit(action: Operation | string) {
    if (unavailable) return;
    setBusy(true);
    setError('');
    try {
      const task =
        typeof action === 'string'
          ? await send<ResultTask>(
              'results/' + encodeURIComponent(action) + '/confirm',
              'POST',
              {},
              access.userID,
            )
          : await submitResult(access, action);
      setSelected(typeof action === 'string' ? undefined : task);
      setLast(task);
    } catch (e) {
      access.onError(e);
      setSelected(undefined);
      setError(workspaceError(e) + '。请刷新任务状态后再操作。');
    } finally {
      setBusy(false);
      void tasks.refetch();
    }
  }
  return {
    busy,
    unavailable,
    error,
    current,
    entries,
    last: find(last),
    tasks,
    submit,
    setSelected,
  };
}
