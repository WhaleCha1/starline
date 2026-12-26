import { useEffect, useRef, useSyncExternalStore } from 'react';
import { focusManager, QueryClient, useQuery, useQueryClient, type QueryKey } from '@tanstack/react-query';

export const pageQueryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // The daemon is on loopback, including when the machine has no internet.
      networkMode: 'always',
      retry: false,
      gcTime: 60_000,
    },
  },
});

const isVisible = () => focusManager.isFocused();

export function usePageVisible() {
  return useSyncExternalStore(focusManager.subscribe, isVisible, isVisible);
}

export interface PageRead<T> {
  queryKey: QueryKey;
  read: (signal: AbortSignal) => Promise<T>;
  interval: number | false;
  enabled?: boolean;
  refreshTick?: number;
}

export function pageReadOptions<T>({ queryKey, read, interval, enabled = true }: PageRead<T>, visible: boolean) {
  return {
    queryKey,
    queryFn: ({ signal }: { signal: AbortSignal }) => read(signal),
    enabled: visible && enabled,
    // Detaching the last observer aborts an outstanding read, including on tab changes.
    subscribed: visible && enabled,
    refetchInterval: interval,
    staleTime: interval || 30_000,
    refetchOnWindowFocus: interval !== false,
  };
}

export function usePageQuery<T>(options: PageRead<T>) {
  const client = useQueryClient();
  const query = useQuery(pageReadOptions(options, usePageVisible()));
  const { refreshTick, queryKey } = options;
  const lastRefresh = useRef(refreshTick);
  useEffect(() => {
    if (lastRefresh.current === refreshTick) return;
    lastRefresh.current = refreshTick;
    void client.invalidateQueries({ queryKey, exact: true });
  }, [client, queryKey, refreshTick]);
  return query;
}
