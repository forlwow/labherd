import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { fetchNodes } from './client';

export const REFRESH_INTERVAL_MS = 5000;
export const SNAPSHOT_TTL_MS = 3 * REFRESH_INTERVAL_MS;

// useNodeList 每隔 REFRESH_INTERVAL_MS 拉取一次节点列表。
// 请求失败时保留上一次成功的数据，页面据此提示"数据已过期"而不是清空。
export function useNodeList() {
  return useQuery({
    queryKey: ['nodes'],
    queryFn: ({ signal }) => fetchNodes(signal),
    refetchInterval: REFRESH_INTERVAL_MS,
    staleTime: SNAPSHOT_TTL_MS,
    refetchOnMount: 'always',
    refetchOnWindowFocus: 'always',
    refetchIntervalInBackground: false,
    placeholderData: keepPreviousData,
  });
}
