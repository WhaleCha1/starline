export * from '../types';
export {
  ApiError,
  DOMAIN_EVENT_TYPES,
  EventStream,
  LogStream,
  extractPortInUse,
  fetchJsonWithMeta,
  flushCache,
  refreshRuleProvider,
  resetCsrfToken,
  type CacheFlushTarget,
  type DomainEvent,
  type DomainEventType,
  type EventStreamOptions,
  type EventStreamStatus,
  type FetchMetaResult,
  type FlushCacheResponse,
  type LogStreamOptions,
  type LogStreamStatus,
  type RefreshRuleProviderResponse,
} from './client';

import { controlApi } from './control';
import { observeApi } from './observe';
import { profilesApi } from './profiles';
import { systemApi } from './system';

export const api = {
  ...observeApi,
  ...controlApi,
  ...profilesApi,
  ...systemApi,
};
