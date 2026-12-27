import { fetchJson } from './client';

export type AssignmentKind = 'service' | 'website' | 'process';

export interface AssignmentRule {
  kind: AssignmentKind;
  target: string;
  hosts: string[];
  matched_hosts: string[];
  group: string;
  change_id: string;
  previous_group: string;
  changed_at: string;
  status: 'pending' | 'partial' | 'verified' | 'mismatch';
}

export interface AssignmentService {
  id: string;
  name: string;
  hosts: string[];
}

interface Assignments {
  profile_id: string;
  profile_name: string;
  groups: string[];
  services: AssignmentService[];
  processes: string[];
  rules: AssignmentRule[];
}

export interface AssignmentChange {
  kind: AssignmentKind;
  target: string;
  group: string;
  undo_change_id?: string;
  remove?: boolean;
}

export interface AssignmentPreview {
  profile_id: string;
  profile_name: string;
  kind: AssignmentKind;
  target: string;
  hosts: string[];
  previous_hosts?: string[];
  shared_process: boolean;
  group: string;
  previous_group: string;
  revision: string;
  warnings: string[];
}

export const assignmentsApi = {
  list: (signal: AbortSignal) => fetchJson<Assignments>('/api/assignments', { signal }),
  preview: (change: AssignmentChange, signal: AbortSignal) =>
    fetchJson<AssignmentPreview>('/api/assignments/preview', {
      method: 'POST', body: JSON.stringify(change), signal,
    }),
  apply: (change: AssignmentChange, revision: string) =>
    fetchJson<{ reloaded: boolean; change_id: string }>('/api/assignments/apply', {
      method: 'POST', body: JSON.stringify({ ...change, revision }),
    }),
};
