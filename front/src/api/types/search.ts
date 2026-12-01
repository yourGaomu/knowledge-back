import type { Locator } from './chunk';
import type { ID } from './common';
import type { MetadataFilter } from './metadata';

export type SearchChannel = 'bm25' | 'vector' | 'graph';

export interface SearchRequest {
  kb_ids: ID[];
  query: string;
  top_k: number;
  channels: Record<SearchChannel, boolean>;
  rerank: 'auto' | 'off';
  filters?: {
    tags_any?: string[];
    doc_types?: string[];
    metadata?: MetadataFilter[];
  };
  debug: boolean;
}

export interface SearchHit {
  rank: number;
  chunk_id: ID;
  document_id: ID;
  version_id: ID;
  kb_id: ID;
  document_title: string;
  version_number: number;
  text: string;
  highlights: Array<[number, number]>;
  heading_path: string[];
  locator: Locator;
  score: { fused: number; rerank?: number | null };
  channels: {
    bm25?: { rank: number; score: number } | null;
    vector?: { rank: number; score: number } | null;
    graph?: { rank: number; via_entities: string[] } | null;
  };
}

export interface DegradedReason {
  channel: SearchChannel | 'rerank' | 'embed_query';
  code: string;
  message: string;
}

export interface SearchDiagnostics {
  published_seq: Record<ID, number>;
  degraded: DegradedReason[];
  truncated: boolean;
  retried_due_to_publish_switch: boolean;
  timings_ms: {
    total: number;
    embed_query?: number;
    bm25?: number;
    vector?: number;
    graph?: number;
    fusion?: number;
    rerank?: number;
    hydrate?: number;
  };
  candidates: {
    bm25?: number;
    vector?: number;
    graph?: number;
    after_fusion: number;
    after_filter: number;
    returned: number;
  };
  graph?: {
    matched_entities: Array<{ id: ID; name: string; type: string; matched_text: string }>;
    skipped_hubs: Array<{ id: ID; name: string; degree: number }>;
    expanded_relations: number;
  } | null;
  rerank?: {
    status: 'applied' | 'skipped' | 'failed' | 'disabled' | 'not_configured';
    model_id?: string;
    endpoint_host?: string;
  } | null;
  channel_results?: Partial<
    Record<SearchChannel, Array<{ chunk_id: ID; rank: number; score?: number }>>
  >;
}

export interface SearchResponse {
  hits: SearchHit[];
  diagnostics?: SearchDiagnostics;
  request_id: string;
}
