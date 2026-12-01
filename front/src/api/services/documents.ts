import { http } from '../http';
import { kbBase, seg } from '../paths';
import type {
  DocumentCreateMeta,
  DocumentDetail,
  DocumentGraph,
  DocumentListParams,
  DocumentPatch,
  DocumentSummary,
  ManualChangeList,
  Page,
  VersionSummary,
} from '../types';
import { uploadFile } from '../upload';
import { uploadResumable, type ResumableUploadSettings } from '../resumableUpload';

export interface UploadDocumentResult {
  document: DocumentSummary;
  version: VersionSummary;
}

export const documentsApi = {
  list: (spaceId: string, kbId: string, params?: DocumentListParams) =>
    http.get<Page<DocumentSummary>>(`${kbBase(spaceId, kbId)}/documents`, {
      query: params ? { ...params } : undefined,
    }),

  upload: async (
    spaceId: string,
    kbId: string,
    opts: {
      file: File;
      meta?: DocumentCreateMeta;
      resumable?: ResumableUploadSettings; // 服务端的正式分片上传参数。
      batchId?: string; // 上传批次标识。
      batchItem?: number; // 批次内的文件序号。
      onProgress?: (loaded: number, total: number) => void;
      signal?: AbortSignal;
      idempotencyKey?: string;
    },
  ): Promise<UploadDocumentResult> => {
    if (opts.resumable) {
      return uploadResumable<UploadDocumentResult>({
        ...opts,
        url: `${kbBase(spaceId, kbId)}/upload-sessions`,
        settings: opts.resumable,
        title: opts.meta?.title,
        tags: opts.meta?.tags,
      });
    }
    const fields: Record<string, string> = {};
    if (opts.meta) {
      fields.meta = JSON.stringify(opts.meta);
    }
    if (opts.batchId) {
      fields.batch_id = opts.batchId;
    }
    const res = await uploadFile({
      url: `${kbBase(spaceId, kbId)}/documents`,
      file: opts.file,
      fields,
      onProgress: opts.onProgress,
      signal: opts.signal,
      idempotencyKey: opts.idempotencyKey,
    });
    return res as UploadDocumentResult;
  },

  importText: (
    spaceId: string,
    kbId: string,
    body: {
      title: string;
      format: 'markdown' | 'text';
      content: string;
      meta?: DocumentCreateMeta;
    },
    idempotencyKey?: string,
  ) =>
    http.post<UploadDocumentResult>(`${kbBase(spaceId, kbId)}/documents/text`, {
      body,
      idempotencyKey,
    }),

  importUrl: (
    spaceId: string,
    kbId: string,
    body: { url: string; title?: string; meta?: DocumentCreateMeta },
    idempotencyKey?: string,
  ) =>
    http.post<UploadDocumentResult>(`${kbBase(spaceId, kbId)}/documents/url`, {
      body,
      idempotencyKey,
      timeoutMs: 55_000, // 与服务端抓取和登记的总预算对齐。
    }),

  get: (spaceId: string, kbId: string, docId: string) =>
    http.get<DocumentDetail>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}`),

  patch: (spaceId: string, kbId: string, docId: string, body: DocumentPatch) =>
    http.patch<DocumentDetail>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}`, { body }),

  remove: (spaceId: string, kbId: string, docId: string) =>
    http.del<DocumentSummary>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}`),

  listVersions: (spaceId: string, kbId: string, docId: string) =>
    http.get<VersionSummary[]>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}/versions`),

  uploadNewVersion: async (
    spaceId: string,
    kbId: string,
    docId: string,
    opts: {
      file: File;
      acknowledgeManualChanges?: boolean;
      resumable?: ResumableUploadSettings; // 服务端的正式分片上传参数。
      onProgress?: (loaded: number, total: number) => void;
      signal?: AbortSignal;
      idempotencyKey?: string;
    },
  ): Promise<VersionSummary> => {
    if (opts.resumable) {
      const res = await uploadResumable<UploadDocumentResult>({
        ...opts,
        url: `${kbBase(spaceId, kbId)}/upload-sessions`,
        settings: opts.resumable,
        documentId: docId,
        acknowledge: opts.acknowledgeManualChanges,
      });
      return res.version;
    }
    const fields: Record<string, string> = {};
    if (opts.acknowledgeManualChanges) {
      fields.acknowledge_manual_changes = 'true';
    }
    const res = await uploadFile({
      url: `${kbBase(spaceId, kbId)}/documents/${seg(docId)}/versions`,
      file: opts.file,
      fields,
      onProgress: opts.onProgress,
      signal: opts.signal,
      idempotencyKey: opts.idempotencyKey,
    });
    return res as VersionSummary;
  },

  reparse: (
    spaceId: string,
    kbId: string,
    docId: string,
    body: { acknowledge_manual_changes: boolean },
    idempotencyKey?: string,
  ) =>
    http.post<VersionSummary>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}/reparse`, {
      body,
      idempotencyKey,
    }),

  withdraw: (spaceId: string, kbId: string, docId: string, body: { reason: string }) =>
    http.post<DocumentDetail>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}/withdraw`, {
      body,
    }),

  restore: (spaceId: string, kbId: string, docId: string) =>
    http.post<DocumentDetail>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}/restore`),

  manualChanges: (spaceId: string, kbId: string, docId: string, versionId?: string) =>
    http.get<ManualChangeList>(
      `${kbBase(spaceId, kbId)}/documents/${seg(docId)}/manual-changes`,
      { query: { version_id: versionId } },
    ),

  graph: (spaceId: string, kbId: string, docId: string) =>
    http.get<DocumentGraph>(`${kbBase(spaceId, kbId)}/documents/${seg(docId)}/graph`),
};
