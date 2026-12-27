import { fetchJson } from './client';

export interface WebsiteRule {
  host: string;
  group: string;
  change_id: string;
  previous_group: string;
  changed_at: string;
  status: 'pending' | 'verified' | 'mismatch';
}

export interface WebsiteRoutes {
  profile_id: string;
  profile_name: string;
  groups: string[];
  rules: WebsiteRule[];
}

export interface WebsiteChange {
  host: string;
  group: string;
  undo_change_id?: string;
  remove?: boolean;
}

export interface WebsitePreview {
  profile_id: string;
  profile_name: string;
  host: string;
  group: string;
  previous_group: string;
  revision: string;
  warnings: string[];
}

export const websitesApi = {
  list: (signal: AbortSignal) => fetchJson<WebsiteRoutes>('/api/websites', { signal }),
  preview: (change: WebsiteChange, signal: AbortSignal) =>
    fetchJson<WebsitePreview>('/api/websites/preview', {
      method: 'POST', body: JSON.stringify(change), signal,
    }),
  apply: (change: WebsiteChange, revision: string) =>
    fetchJson<{ reloaded: boolean; change_id: string }>('/api/websites/apply', {
      method: 'POST', body: JSON.stringify({ ...change, revision }),
    }),
};
