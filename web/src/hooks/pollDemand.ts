export interface PollDemand {
  active: boolean;
  probes: boolean;
  compact: boolean;
}

// Some fetch implementations resolve even after abort. A superseded request must
// not change the next route's data, error message, or loading state.
export async function fetchResource<T>(
  signal: AbortSignal,
  request: Promise<T>,
  commit: (value: T) => void,
  setError: (message: string | null) => void,
  setLoading?: (loading: boolean) => void,
) {
  try {
    const result = await request;
    if (signal.aborted) return;
    commit(result);
    setError(null);
  } catch (err) {
    if (!signal.aborted) setError(err instanceof Error ? err.message : String(err));
  } finally {
    if (!signal.aborted) setLoading?.(false);
  }
}

export function pollDemand(pathname: string, search: string, legacyProbeBadge: boolean): PollDemand {
  const path = pathname.replace(/\/+$/, '').toLowerCase();
  const tab = new URLSearchParams(search).get('tab');
  const diagnostics = path === '/diagnostics';
  // Embedded rules use local tabs. Only the exact standalone route exposes its live tab in the URL.
  const active =
    path === '/routing' ||
    (diagnostics && (tab === 'connections' || tab === 'rules')) ||
    (path === '/rules' && (pathname !== '/rules' || tab === 'live'));
  // Unknown diagnostics tabs fall back to the overview, matching DiagnosticsPage.parseTab.
  const overview = diagnostics && tab !== 'connections' && tab !== 'rules' && tab !== 'logs';
  return { active, probes: legacyProbeBadge || overview, compact: path !== '/proxies' };
}
