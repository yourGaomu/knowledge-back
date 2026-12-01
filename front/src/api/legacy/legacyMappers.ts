import type {
  Capabilities,
  Chunk,
  DocumentDetail,
  DocumentSummary,
  FileFormat,
  Locator,
  McpToolDef,
  ProcessingStatus,
  VersionSummary,
} from '../types';
import { getFileExtension } from '@/utils/file';
import type { LegacyChunk, LegacySource, LegacyStatus, LegacyVersion } from './legacyTypes';

export const MCP_TOOL_DEFS: McpToolDef[] = [
  {
    name: 'list_knowledge_bases',
    title: '列出知识库',
    description: '列出令牌授权范围内的知识库及可用元数据过滤字段 Schema',
  },
  {
    name: 'search_knowledge',
    title: '知识检索',
    description: '按查询和过滤条件检索已发布切片并附带来源定位',
  },
  {
    name: 'read_source',
    title: '读取来源原文',
    description: '读取命中文档或切片的详细正文与来源位置',
  },
  {
    name: 'read_chunk_context',
    title: '读取邻接上下文',
    description: '显式读取同生效版本内目标切片前后的限量邻接切片',
  },
  {
    name: 'query_graph',
    title: '图谱关系查询',
    description: '查询授权知识库内的受限实体关系及有效证据（不开放任意 Cypher）',
    requires_graph: true,
  },
];

export const HYBRID_CAPABILITIES: Capabilities = {
  upload: {
    max_file_bytes: 16 * 1024 * 1024,
    allowed_extensions: ['md', 'txt', 'docx', 'xlsx', 'pdf'],
    max_files_per_batch: 100,
    max_concurrent_uploads: 3,
  },
  text_import: { max_chars: 0 },
  url_import: { enabled: false, max_bytes: 0 },
  metadata: {
    max_fields_per_kb: 0,
    max_attrs_per_doc: 0,
    max_value_length: 0,
    max_tags_per_doc: 0,
  },
  invitation: { expires_in_hours: 72 },
  password_policy: { min_length: 10, require_classes: 3 },
  features: {
    upload: true,
    versions: true,
    retry: true,
    text_import: false,
    url_import: false,
    reparse: false,
    withdraw: false,
    restore: false,
    cancel: false,
    chunk_edit: false,
    chunk_toggle: false,
    ir_preview: false,
    pdf_preview: false,
    batches: false,
    metadata_schema: false,
    search: false,
    rerank: false,
    graph: false,
    auth: true,
    spaces: true,
    members: true,
    kb_crud: true,
    mcp_tokens: true,
    byok: true,
    audit: true,
    platform_admin: true,
    password_reset: true,
    invite_email: false,
  },
  mcp: {
    tools: MCP_TOOL_DEFS,
    endpoint_url: 'http://127.0.0.1:8091/mcp',
    max_rate_limit_per_minute: 120,
    max_response_tokens: 8000,
  },
};

export function mapLegacyStatus(status: LegacyStatus): ProcessingStatus {
  switch (status) {
    case 'queued':
      return 'queued';
    case 'processing':
      return 'processing';
    case 'prepared':
      return 'completed';
    case 'failed':
      return 'failed';
  }
}

const KNOWN_FORMATS = new Set<string>([
  'pdf',
  'doc',
  'docx',
  'xls',
  'xlsx',
  'ppt',
  'pptx',
  'md',
  'txt',
  'html',
]);

export function inferFormatFromFilename(filename: string): FileFormat | null {
  const ext = getFileExtension(filename);
  return KNOWN_FORMATS.has(ext) ? (ext as FileFormat) : null;
}

export function mapLegacyLocator(source: LegacySource): Locator {
  const headingPath = source.heading ? [source.heading] : undefined;

  if (source.page !== undefined && source.page > 0) {
    return {
      kind: 'pdf',
      page: source.page,
      ...(headingPath ? { heading_path: headingPath } : {}),
    };
  }
  if (source.sheet) {
    return {
      kind: 'sheet',
      sheet: source.sheet,
      ...(source.row !== undefined && source.row > 0 ? { row_start: source.row } : {}),
      ...(headingPath ? { heading_path: headingPath } : {}),
    };
  }
  if (source.line !== undefined && source.line > 0) {
    return {
      kind: 'text',
      line_start: source.line,
      ...(headingPath ? { heading_path: headingPath } : {}),
    };
  }
  if (headingPath) {
    return {
      kind: 'docx',
      heading_path: headingPath,
    };
  }
  return { kind: 'unknown' };
}

export function mapLegacyVersion(v: LegacyVersion): VersionSummary {
  return {
    id: v.id,
    document_id: v.document_id,
    number: v.version,
    filename: v.filename,
    format: inferFormatFromFilename(v.filename),
    sha256: v.sha256,
    size_bytes: null,
    processing_status: mapLegacyStatus(v.status),
    publish_state: 'pending',
    graph_status: 'disabled',
    attempt: v.attempt,
    error: v.error ? { code: 'processing_failed', message: v.error } : null,
    chunk_count: null,
    created_by: null,
    created_at: v.created_at,
  };
}

export function mapLegacyChunk(
  chunk: LegacyChunk,
  versionId: string,
  documentId: string,
  createdAt: string,
): Chunk {
  const locator = mapLegacyLocator(chunk.source);
  return {
    id: `${versionId}:${chunk.ordinal}`,
    version_id: versionId,
    document_id: documentId,
    ordinal: chunk.ordinal,
    text: chunk.text,
    char_count: chunk.text.length,
    heading_path: chunk.source.heading ? [chunk.source.heading] : [],
    locator,
    status: 'enabled',
    revision: 1,
    edited: false,
    index_sync: { bm25: 'n/a', vector: 'n/a', graph: 'n/a' },
    editable: false,
    updated_at: createdAt,
    updated_by: null,
  };
}

export function groupLegacyVersionsToDocuments(
  versions: LegacyVersion[],
  kbId: string,
): DocumentSummary[] {
  const groups = new Map<string, LegacyVersion[]>();
  for (const v of versions) {
    const existing = groups.get(v.document_id);
    if (existing) {
      existing.push(v);
    } else {
      groups.set(v.document_id, [v]);
    }
  }

  const docs: DocumentSummary[] = [];
  for (const [docId, docVersions] of groups.entries()) {
    const sorted = [...docVersions].sort(
      (a, b) => b.version - a.version || b.created_at.localeCompare(a.created_at),
    );
    const latestRaw = sorted[0];
    const earliestRaw = sorted[sorted.length - 1];
    if (!latestRaw || !earliestRaw) continue;

    docs.push({
      id: docId,
      kb_id: kbId,
      title: latestRaw.filename,
      source_type: 'upload',
      source_url: null,
      tags: [],
      current_version: null,
      latest_version: mapLegacyVersion(latestRaw),
      searchable: false,
      withdrawn: null,
      metadata_sync: 'synced',
      created_by: null,
      created_at: earliestRaw.created_at,
      updated_at: latestRaw.created_at,
    });
  }

  return docs.sort((a, b) => b.updated_at.localeCompare(a.updated_at));
}

export function toLegacyDocumentDetail(
  summary: DocumentSummary,
): DocumentDetail {
  return {
    ...summary,
    builtin: {},
    metadata: {},
    metadata_version: 1,
  };
}
