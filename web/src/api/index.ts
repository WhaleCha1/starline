export * from '../types';
export {
  ApiError,
  LogStream,
  extractPortInUse,
  resetCsrfToken,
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
