export * from '../types';
export {
  ApiError,
  DOMAIN_EVENT_TYPES,
  EventStream,
  LogStream,
  extractPortInUse,
  resetCsrfToken,
  type DomainEvent,
  type DomainEventType,
  type EventStreamOptions,
  type EventStreamStatus,
  type LogStreamOptions,
  type LogStreamStatus,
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
