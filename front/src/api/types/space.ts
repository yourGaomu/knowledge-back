import type { SpaceSummary } from './auth';
import type { Batch } from './batch';
import type { ID, ISODateTime } from './common';

export interface Space extends SpaceSummary {
  created_at: ISODateTime;
  updated_at: ISODateTime;
}

export interface SpaceOverview {
  kb_count: number;
  document_count: number;
  published_document_count: number;
  processing_count: number;
  failed_count: number;
  withdrawn_count: number;
  chunk_count: number;
  storage_bytes: number;
  recent_batches: Batch[];
  recent_failures: Array<{
    kb_id: ID;
    kb_name: string;
    document_id: ID;
    title: string;
    version_id: ID;
    error: { code: string; message: string };
    at: ISODateTime;
  }>;
  mcp: { active_tokens: number; calls_24h: number; denied_24h: number };
  egress: { external_enabled: boolean };
}

export interface SpaceSettings {
  version: number;
  graph_budget: {
    tokens_per_day: number;
    calls_per_minute: number;
    concurrency: number;
  };
}
