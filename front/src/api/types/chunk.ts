import type { ID, ISODateTime, UserRef } from './common';
import type { SyncState } from './document';

export interface Locator {
  kind: 'pdf' | 'sheet' | 'slide' | 'docx' | 'text' | 'html' | 'unknown';
  page?: number;
  bbox?: [number, number, number, number];
  sheet?: string;
  row_start?: number;
  row_end?: number;
  slide?: number;
  heading_path?: string[];
  paragraph?: number;
  line_start?: number;
  line_end?: number;
  block_range?: [number, number];
}

export type IndexSync = SyncState | 'n/a';

export type DisableReason = 'header_footer' | 'disclaimer' | 'ocr_noise' | 'duplicate' | 'other';

export interface Chunk {
  id: ID;
  version_id: ID;
  document_id: ID;
  ordinal: number;
  text: string;
  char_count: number;
  heading_path: string[];
  locator: Locator;
  status: 'enabled' | 'disabled';
  disabled?: {
    reason_code: DisableReason;
    reason?: string;
    by: UserRef;
    at: ISODateTime;
  } | null;
  revision: number;
  edited: boolean;
  index_sync: { bm25: IndexSync; vector: IndexSync; graph: IndexSync };
  editable: boolean;
  updated_at: ISODateTime;
  updated_by?: UserRef | null;
}

export interface ChunkRevision {
  revision: number;
  kind: 'original' | 'edit' | 'disable' | 'enable';
  text?: string;
  reason?: string;
  by: UserRef | null;
  at: ISODateTime;
}

export interface ChunkContext {
  target: Chunk;
  before: Chunk[];
  after: Chunk[];
  truncated: boolean;
}
