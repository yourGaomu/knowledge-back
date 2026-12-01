import type { ID, ISODateTime, UserRef } from './common';
import type { DocumentCreateMeta, ErrorInfo } from './document';

export type BatchType = 'upload' | 'reparse' | 'retry_failed';
export type BatchStatus = 'open' | 'running' | 'completed' | 'completed_with_errors' | 'cancelled';

export interface Batch {
  id: ID;
  kb_id: ID;
  type: BatchType;
  status: BatchStatus;
  parent_batch_id?: ID | null;
  counts: {
    total: number;
    pending: number;
    running: number;
    succeeded: number;
    failed: number;
    skipped: number;
    unsubmitted?: number;
    retryable?: number;
  };
  created_by: UserRef;
  created_at: ISODateTime;
  finished_at?: ISODateTime | null;
}

export type BatchItemStatus =
  | 'pending'
  | 'queued'
  | 'processing'
  | 'succeeded'
  | 'failed'
  | 'skipped_duplicate'
  | 'cancelled';

export interface BatchItem {
  id: ID;
  batch_id: ID;
  filename: string;
  document_id?: ID | null;
  version_id?: ID | null;
  status: BatchItemStatus;
  error?: ErrorInfo | null;
  updated_at: ISODateTime;
}

export type BatchCreateRequest =
  | { type: 'upload'; total: number; meta?: DocumentCreateMeta }
  | { type: 'reparse'; document_ids: ID[]; acknowledge_manual_changes: boolean }
  | { type: 'retry_failed'; version_ids: ID[] };
