import type { CursorParams, ID, ISODate, ISODateTime, UserRef } from './common';
import type { MetadataValue } from './metadata';

export type SourceType = 'upload' | 'text' | 'url';
export type ProcessingStatus =
  | 'queued'
  | 'processing'
  | 'indexing'
  | 'completed'
  | 'failed'
  | 'cancelled';
export type PublishState =
  | 'pending'
  | 'publishing'
  | 'published'
  | 'superseded'
  | 'withdrawn'
  | 'discarded';
export type GraphStatus =
  | 'disabled'
  | 'pending'
  | 'running'
  | 'ready'
  | 'failed'
  | 'budget_exceeded';
export type SyncState = 'synced' | 'pending' | 'failed';
export type FileFormat =
  | 'pdf'
  | 'doc'
  | 'docx'
  | 'xls'
  | 'xlsx'
  | 'ppt'
  | 'pptx'
  | 'md'
  | 'txt'
  | 'html';

export interface ErrorInfo {
  code: string;
  message: string;
}

export type StageName =
  | 'fetch'
  | 'store'
  | 'parse'
  | 'ocr'
  | 'chunk'
  | 'embed'
  | 'index_bm25'
  | 'index_vector'
  | 'publish'
  | 'graph_extract';

export type StageStatus =
  | 'pending'
  | 'running'
  | 'succeeded'
  | 'failed'
  | 'skipped'
  | 'cancelled';

export interface Stage {
  name: StageName;
  status: StageStatus;
  started_at?: ISODateTime | null;
  finished_at?: ISODateTime | null;
  counts?: Partial<
    Record<
      | 'pages'
      | 'blocks'
      | 'chunks'
      | 'embedded'
      | 'reused_vectors'
      | 'indexed'
      | 'entities'
      | 'relations'
      | 'bytes',
      number
    >
  >;
  error?: ErrorInfo | null;
}

export interface Attempt {
  id: ID;
  version_id: ID;
  number: number;
  status: ProcessingStatus;
  trigger: 'upload' | 'retry' | 'restore' | 'reparse' | 'new_version' | 'batch' | 'reindex';
  parser_strategy?: 'grpc_v1' | 'opensandbox_v1';
  parser_config_version?: number;
  queue: 'light' | 'heavy';
  triggered_by: UserRef | null;
  started_at?: ISODateTime | null;
  finished_at?: ISODateTime | null;
  stages: Stage[];
  stale: boolean;
}

export interface VersionSummary {
  id: ID;
  document_id: ID;
  number: number;
  filename: string;
  format: FileFormat | null;
  sha256: string;
  size_bytes: number | null;
  processing_status: ProcessingStatus;
  publish_state: PublishState;
  graph_status: GraphStatus;
  attempt: number;
  current_stage?: StageName | null;
  progress?: { done: number; total: number } | null;
  error?: ErrorInfo | null;
  chunk_count: number | null;
  manual_changes?: { edited_chunks: number; disabled_chunks: number } | null;
  created_by: UserRef | null;
  created_at: ISODateTime;
  published_at?: ISODateTime | null;
}

export interface DocumentSummary {
  id: ID;
  kb_id: ID;
  title: string;
  source_type: SourceType;
  source_url?: string | null;
  tags: string[];
  current_version: VersionSummary | null;
  latest_version: VersionSummary;
  searchable: boolean;
  withdrawn: { at: ISODateTime; by: UserRef; reason: string } | null;
  restore_state?: 'pending' | 'blocked'; // 已撤下文档的恢复状态；普通文档未设置。
  metadata_sync: SyncState;
  created_by: UserRef | null;
  created_at: ISODateTime;
  updated_at: ISODateTime;
}

export interface DocumentBuiltinMetadata {
  doc_type?: string | null;
  source?: string | null;
  created_date?: ISODate | null;
  effective_date?: ISODate | null;
}

export interface DocumentDetail extends DocumentSummary {
  builtin: DocumentBuiltinMetadata;
  metadata: Record<string, MetadataValue>;
  metadata_version: number;
  duplicate_of?: ID | null;
}

export interface DocumentListParams extends CursorParams {
  q?: string;
  processing_status?: ProcessingStatus[];
  publish_state?: PublishState[];
  graph_status?: GraphStatus[];
  source_type?: SourceType[];
  format?: FileFormat[];
  tags?: string[];
  metadata?: string;
  updated_from?: ISODateTime;
  updated_to?: ISODateTime;
  withdrawn?: boolean;
}

export interface DocumentCreateMeta {
  title?: string;
  tags?: string[];
  builtin?: DocumentBuiltinMetadata;
  metadata?: Record<string, MetadataValue>;
}

export interface DocumentPatch {
  title?: string;
  tags?: string[];
  builtin?: DocumentBuiltinMetadata;
  metadata?: Record<string, MetadataValue>;
  expected_metadata_version: number;
}

export interface ManualChangeList {
  version_id: ID;
  version_number: number;
  items: Array<{
    chunk_id: ID;
    ordinal: number;
    kind: 'edited' | 'disabled';
    heading_path: string[];
    excerpt: string;
    revision?: number;
    reason?: string;
    by: UserRef;
    at: ISODateTime;
  }>;
}
