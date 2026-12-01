import {
  hybridSystemApi,
  legacyChunksApi,
  legacyDocumentsApi,
  legacyVersionsApi,
} from './legacy/legacyDocuments';
import { apiMode } from './mode';
import * as target from './services';

export const api =
  apiMode === 'hybrid'
    ? {
        ...target,
        documentsApi: legacyDocumentsApi,
        versionsApi: legacyVersionsApi,
        chunksApi: legacyChunksApi,
        systemApi: hybridSystemApi,
      }
    : target;

export { ApiError, isRetryable, normalizeError } from './errors';
export { configureHttp, http } from './http';
export { apiMode, devScopeConfig } from './mode';
export { qk } from './queryKeys';
export { uploadFile } from './upload';
