import { useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError } from './client';
import { fetchRuns, isFinished, type Run, type RunList } from './runs';

export function useRuns(userID: string, enabled: boolean, onError: (error: unknown) => void) {
  const client = useQueryClient();
  const queryKey = ['runs', userID];
  const query = useQuery({
    queryKey,
    enabled,
    retry: false,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      try {
        return await fetchRuns(userID, signal);
      } catch (e) {
        if (e instanceof ApiError && (e.status === 401 || e.status === 403)) onError(e);
        throw e;
      }
    },
    refetchInterval: (q) => {
      if (q.state.data === null) return false;
      const runs = q.state.data?.runs;
      if (runs?.some((r) => r.state === 'inspecting')) return 1500;
      return runs?.some((r) => !isFinished(r)) || q.state.error ? 4000 : 15000;
    },
  });
  function remember(run: Run) {
    // A late GET must not replace an acknowledged cancel or confirmation.
    void client.cancelQueries({ queryKey, exact: true });
    client.setQueryData<RunList | null>(queryKey, (view) => {
      if (!view) return view;
      const known = view.runs.find((r) => r.id === run.id);
      if (known && Date.parse(known.updated_at) > Date.parse(run.updated_at)) return view;
      return { ...view, runs: [run, ...view.runs.filter((r) => r.id !== run.id)] };
    });
    void client.invalidateQueries({ queryKey, exact: true });
  }
  return { ...query, remember };
}

export type RunsQuery = ReturnType<typeof useRuns>;
