import { t } from '@/locales/zh-CN';
import { ApiError } from '../errors';
import { http } from '../http';
import { LEGACY_PREFIX, seg } from '../paths';
import type { documentsApi } from '../services/documents';
import type { systemApi } from '../services/system';
import type { versionsApi } from '../services/versions';
import type { chunksApi } from '../services/chunks';
import type {
  Chunk,
  DocumentListParams,
  DocumentSummary,
  Page,
  VersionSummary,
} from '../types';
import { uploadFile } from '../upload';
import {
  HYBRID_CAPABILITIES,
  groupLegacyVersionsToDocuments,
  mapLegacyChunk,
  mapLegacyVersion,
  toLegacyDocumentDetail,
} from './legacyMappers';
import type { LegacyChunk, LegacyVersion } from './legacyTypes';

function unavailable(featureName?: string): never {
  throw new ApiError(
    'feature_unavailable',
    featureName ? `${t.common.featureUnavailable}：${featureName}` : t.common.featureUnavailable,
    0,
  );
}

const LEGACY_PAGE_SIZE = 50;
const MAX_COLLECT_PAGES = 10;

async function fetchLegacyVersionsPage(offset: number): Promise<LegacyVersion[]> {
  return http.get<LegacyVersion[]>(`${LEGACY_PREFIX}/versions`, {
    query: { offset },
  });
}

async function collectAllVersionsForDocument(docId: string): Promise<{
  versions: LegacyVersion[];
  truncated: boolean;
}> {
  const matched: LegacyVersion[] = [];
  let offset = 0;
  let truncated = false;

  for (let page = 0; page < MAX_COLLECT_PAGES; page += 1) {
    const batch = await fetchLegacyVersionsPage(offset);
    for (const item of batch) {
      if (item.document_id === docId) {
        matched.push(item);
      }
    }
    if (batch.length < LEGACY_PAGE_SIZE) {
      return { versions: matched, truncated: false };
    }
    offset += LEGACY_PAGE_SIZE;
    if (page === MAX_COLLECT_PAGES - 1) {
      truncated = true;
    }
  }

  return { versions: matched, truncated };
}

function filterLegacyDocuments(
  docs: DocumentSummary[],
  params?: DocumentListParams,
): DocumentSummary[] {
  if (!params) return docs;
  let result = docs;
  if (params.q) {
    const keyword = params.q.toLowerCase();
    result = result.filter(
      (d) =>
        d.title.toLowerCase().includes(keyword) ||
        d.latest_version.filename.toLowerCase().includes(keyword),
    );
  }
  if (params.processing_status && params.processing_status.length > 0) {
    const set = new Set(params.processing_status);
    result = result.filter((d) => set.has(d.latest_version.processing_status));
  }
  if (params.format && params.format.length > 0) {
    const set = new Set(params.format);
    result = result.filter(
      (d) => d.latest_version.format !== null && set.has(d.latest_version.format),
    );
  }
  return result;
}

export const hybridSystemApi: typeof systemApi = {
  capabilities: async () => HYBRID_CAPABILITIES,
};

export const legacyDocumentsApi: typeof documentsApi = {
  list: async (_spaceId, kbId, params): Promise<Page<DocumentSummary>> => {
    const offset = params?.cursor ? Number(params.cursor) || 0 : 0;
    const rawVersions = await fetchLegacyVersionsPage(offset);
    const docs = filterLegacyDocuments(groupLegacyVersionsToDocuments(rawVersions, kbId), params);
    const nextCursor = rawVersions.length === LEGACY_PAGE_SIZE ? String(offset + LEGACY_PAGE_SIZE) : null;
    return { items: docs, next_cursor: nextCursor };
  },

  upload: async (_spaceId, kbId, opts) => {
    const raw = (await uploadFile({
      url: `${LEGACY_PREFIX}/documents`,
      file: opts.file,
      onProgress: opts.onProgress,
      signal: opts.signal,
      idempotencyKey: opts.idempotencyKey,
    })) as LegacyVersion;
    const version = mapLegacyVersion(raw);
    const docs = groupLegacyVersionsToDocuments([raw], kbId);
    const document = docs[0] ?? {
      id: raw.document_id,
      kb_id: kbId,
      title: raw.filename,
      source_type: 'upload',
      source_url: null,
      tags: [],
      current_version: null,
      latest_version: version,
      searchable: false,
      withdrawn: null,
      metadata_sync: 'synced',
      created_by: null,
      created_at: raw.created_at,
      updated_at: raw.created_at,
    };
    return { document, version };
  },

  importText: async () => unavailable('文本粘贴导入'),
  importUrl: async () => unavailable('网页 URL 导入'),

  get: async (_spaceId, kbId, docId) => {
    const { versions } = await collectAllVersionsForDocument(docId);
    if (versions.length === 0) {
      throw new ApiError('not_found', t.errors.not_found, 404);
    }
    const docs = groupLegacyVersionsToDocuments(versions, kbId);
    const summary = docs[0];
    if (!summary) {
      throw new ApiError('not_found', t.errors.not_found, 404);
    }
    return toLegacyDocumentDetail(summary);
  },

  patch: async () => unavailable('元数据编辑'),
  remove: async () => unavailable('文档删除'),

  listVersions: async (_spaceId, _kbId, docId): Promise<VersionSummary[]> => {
    const { versions } = await collectAllVersionsForDocument(docId);
    if (versions.length === 0) {
      throw new ApiError('not_found', t.errors.not_found, 404);
    }
    return [...versions]
      .sort((a, b) => b.version - a.version || b.created_at.localeCompare(a.created_at))
      .map(mapLegacyVersion);
  },

  uploadNewVersion: async (_spaceId, _kbId, docId, opts) => {
    const raw = (await uploadFile({
      url: `${LEGACY_PREFIX}/documents/${seg(docId)}/versions`,
      file: opts.file,
      onProgress: opts.onProgress,
      signal: opts.signal,
      idempotencyKey: opts.idempotencyKey,
    })) as LegacyVersion;
    return mapLegacyVersion(raw);
  },

  reparse: async () => unavailable('重新解析'),
  withdraw: async () => unavailable('紧急撤下'),
  restore: async () => unavailable('恢复文档'),
  manualChanges: async () => unavailable('人工修改清单'),
  graph: async () => unavailable('文档图谱'),
};

export const legacyVersionsApi: typeof versionsApi = {
  get: async (_spaceId, _kbId, versionId) => {
    const res = await http.get<{ version: LegacyVersion; chunks: LegacyChunk[] }>(
      `${LEGACY_PREFIX}/versions/${seg(versionId)}`,
      { query: { after: 0 } },
    );
    return mapLegacyVersion(res.version);
  },

  attempts: async () => [],
  retry: async (_spaceId, _kbId, versionId) => {
    await http.post<{ status: string }>(`${LEGACY_PREFIX}/versions/${seg(versionId)}/retry`);
    const res = await http.get<{ version: LegacyVersion; chunks: LegacyChunk[] }>(
      `${LEGACY_PREFIX}/versions/${seg(versionId)}`,
      { query: { after: 0 } },
    );
    return mapLegacyVersion(res.version);
  },
  cancel: async () => unavailable('取消处理'),
  retryGraph: async () => unavailable('重试图谱'),

  chunks: async (_spaceId, _kbId, versionId, params): Promise<Page<Chunk>> => {
    const after = params?.cursor ? Number(params.cursor) || 0 : 0;
    const res = await http.get<{ version: LegacyVersion; chunks: LegacyChunk[] }>(
      `${LEGACY_PREFIX}/versions/${seg(versionId)}`,
      { query: { after } },
    );
    let items = res.chunks.map((c) =>
      mapLegacyChunk(c, res.version.id, res.version.document_id, res.version.created_at),
    );
    if (params?.q) {
      const kw = params.q.toLowerCase();
      items = items.filter((item) => item.text.toLowerCase().includes(kw));
    }
    const lastChunk = res.chunks[res.chunks.length - 1];
    const nextCursor =
      res.chunks.length === LEGACY_PAGE_SIZE && lastChunk ? String(lastChunk.ordinal) : null;
    return { items, next_cursor: nextCursor };
  },

  ir: async () => unavailable('结构化 IR 预览'),
  previewPageUrl: () => '',
  originalUrl: () => '',
};

export const legacyChunksApi: typeof chunksApi = {
  get: async () => unavailable('单个切片详情'),
  patch: async () => unavailable('切片修订'),
  disable: async () => unavailable('切片停用'),
  enable: async () => unavailable('切片恢复'),
  revisions: async () => unavailable('切片修订历史'),
  context: async () => unavailable('邻接上下文'),
};
