import { fetchJson } from './client.ts';

export interface KernelSetupStatus {
  state: 'ready' | 'external' | 'missing' | 'repair_service' | 'unknown' | 'unsupported' | 'custom_missing';
  mode: string;
  portable: boolean;
  can_install: boolean;
  version?: string;
  archive_name?: string;
  archive_bytes?: number;
  sha256?: string;
  download_url?: string;
}

export function getKernelSetup(signal: AbortSignal) {
  return fetchJson<KernelSetupStatus>('/api/kernel/setup', { signal });
}

export function installKernel(signal: AbortSignal, archive?: File) {
  return fetchJson<KernelSetupStatus>('/api/kernel/install', {
    method: 'POST',
    headers: { 'Content-Type': archive ? 'application/zip' : 'application/json' },
    body: archive ?? '{}',
    signal,
  });
}
