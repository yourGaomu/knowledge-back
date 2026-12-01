import { http } from '../http';
import { kbBase, seg } from '../paths';
import type {
  Batch,
  BatchCreateRequest,
  BatchItem,
  BatchItemStatus,
  BatchStatus,
  BatchType,
  CursorParams,
  Page,
} from '../types';

export interface BatchListParams extends CursorParams {
  status?: BatchStatus;
  type?: BatchType;
}

export interface BatchItemListParams extends CursorParams {
  status?: BatchItemStatus;
}

export const batchesApi = {
  create: (
    spaceId: string,
    kbId: string,
    body: BatchCreateRequest,
    idempotencyKey?: string,
  ) =>
    http.post<Batch>(`${kbBase(spaceId, kbId)}/batches`, {
      body,
      idempotencyKey,
    }),

  list: (spaceId: string, kbId: string, params?: BatchListParams) =>
    http.get<Page<Batch>>(`${kbBase(spaceId, kbId)}/batches`, {
      query: params ? { ...params } : undefined,
    }),

  get: (spaceId: string, kbId: string, batchId: string) =>
    http.get<Batch>(`${kbBase(spaceId, kbId)}/batches/${seg(batchId)}`),

  items: (
    spaceId: string,
    kbId: string,
    batchId: string,
    params?: BatchItemListParams,
  ) =>
    http.get<Page<BatchItem>>(`${kbBase(spaceId, kbId)}/batches/${seg(batchId)}/items`, {
      query: params ? { ...params } : undefined,
    }),

  retryFailed: (spaceId: string, kbId: string, batchId: string) =>
    http.post<Batch>(`${kbBase(spaceId, kbId)}/batches/${seg(batchId)}/retry-failed`),

  close: (spaceId: string, kbId: string, batchId: string) =>
    http.post<Batch>(`${kbBase(spaceId, kbId)}/batches/${seg(batchId)}/close`),
};
