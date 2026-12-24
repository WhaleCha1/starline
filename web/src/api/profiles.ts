import type {
  ConfigCheckResult,
  ConfigPublishRequest,
  ConfigPublishResult,
  CreateProfileRequest,
  DetectClashResponse,
  ImportClashRequest,
  ImportClashResponse,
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
import { fetchJson } from './client';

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
  detectClashPaths: (signal?: AbortSignal) =>
    fetchJson<DetectClashResponse>('/api/profiles/detect-clash', { signal }),
  importClashProfile: (body: ImportClashRequest) =>
    fetchJson<ImportClashResponse>('/api/profiles/import-clash', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  profileOverrides: (id: string, signal?: AbortSignal) =>
    fetchJson<ProfileOverride>(`/api/profiles/${encodeURIComponent(id)}/overrides`, { signal }),
  updateProfileOverrides: (id: string, body: UpdateProfileOverrideRequest) =>
    fetchJson<ProfileOverrideSaveResult>(`/api/profiles/${encodeURIComponent(id)}/overrides`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  addQuickRule: (body: QuickRuleRequest) =>
    fetchJson<QuickRuleResponse>('/api/profiles/active/quick-rule', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
};
