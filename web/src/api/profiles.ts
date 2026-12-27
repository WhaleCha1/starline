import type {
  CompilePreviewRequest,
  CompilePreviewResponse,
  ConfigCheckResult,
  ConfigPublishRequest,
  ConfigPublishResult,
  CreateProfileRequest,
  MigrationPreview,
  MigrationResult,
  MigrationSelection,
  MigrationSource,
  ProfileActivateResult,
  ProfileDiscoverResponse,
  ProfileItem,
  ProfileOverride,
  ProfileOverrideSaveResult,
  ProfileRefreshResult,
  ProfilesListResponse,
  QuickRuleRequest,
  QuickRuleResponse,
  UpdateProfileOverrideRequest,
  UpdateProfileRequest,
} from '../types';
import { fetchJson, fetchJsonWithMeta } from './client';

export const profilesApi = {
  profileDiscover: (signal?: AbortSignal) =>
    fetchJson<ProfileDiscoverResponse>('/api/profile/discover', { signal }),

  /* Config Check & Publish */
  checkConfig: () =>
    fetchJson<ConfigCheckResult>('/api/config/check', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  publishConfig: (body: ConfigPublishRequest) =>
    fetchJson<ConfigPublishResult>('/api/config/publish', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Profiles & Declarative Overrides */
  profiles: (signal?: AbortSignal) =>
    fetchJson<ProfilesListResponse>('/api/profiles', { signal }),
  profile: (id: string, signal?: AbortSignal) =>
    fetchJson<ProfileItem>(`/api/profiles/${encodeURIComponent(id)}`, { signal }),
  createProfile: (body: CreateProfileRequest) =>
    fetchJson<ProfileItem>('/api/profiles', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateProfile: (id: string, body: UpdateProfileRequest) =>
    fetchJson<ProfileItem>(`/api/profiles/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  deleteProfile: (id: string) =>
    fetchJson<{ ok: boolean }>(`/api/profiles/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  activateProfile: (id: string) =>
    fetchJson<ProfileActivateResult>(`/api/profiles/${encodeURIComponent(id)}/activate`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  refreshProfile: (id: string) =>
    fetchJson<ProfileRefreshResult>(`/api/profiles/${encodeURIComponent(id)}/refresh`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  migrationSources: (signal: AbortSignal) =>
    fetchJson<{ candidates: MigrationSource[] }>('/api/profiles/migration/sources', { signal }),
  previewMigration: (path: string, signal: AbortSignal) =>
    fetchJson<MigrationPreview>('/api/profiles/migration/preview', {
      method: 'POST',
      body: JSON.stringify({ path }),
      signal,
    }),
  importMigration: (body: MigrationSelection & { name?: string; activate: boolean }) =>
    fetchJson<MigrationResult>('/api/profiles/migration/import', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  profileOverrides: async (id: string, signal?: AbortSignal): Promise<ProfileOverride> => {
    const res = await fetchJsonWithMeta<ProfileOverride>(
      `/api/profiles/${encodeURIComponent(id)}/overrides`,
      { signal },
    );
    const etag = res.etag ?? res.data.etag;
    return etag ? { ...res.data, etag } : res.data;
  },
  updateProfileOverrides: async (
    id: string,
    body: UpdateProfileOverrideRequest,
    opts?: { ifMatch?: string; signal?: AbortSignal },
  ): Promise<ProfileOverrideSaveResult> => {
    const headers: Record<string, string> = {};
    if (opts?.ifMatch) {
      headers['If-Match'] = opts.ifMatch;
    }
    const res = await fetchJsonWithMeta<ProfileOverrideSaveResult>(
      `/api/profiles/${encodeURIComponent(id)}/overrides`,
      {
        method: 'PUT',
        headers,
        body: JSON.stringify(body),
        signal: opts?.signal,
      },
    );
    const etag = res.etag ?? res.data.override?.etag;
    if (etag && res.data.override) {
      return { ...res.data, override: { ...res.data.override, etag } };
    }
    return res.data;
  },
  compilePreview: (id: string, body: CompilePreviewRequest, signal?: AbortSignal) =>
    fetchJson<CompilePreviewResponse>(
      `/api/profiles/${encodeURIComponent(id)}/compile-preview`,
      {
        method: 'POST',
        body: JSON.stringify(body),
        signal,
      },
    ),
  addQuickRule: (body: QuickRuleRequest) =>
    fetchJson<QuickRuleResponse>('/api/profiles/active/quick-rule', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
};
