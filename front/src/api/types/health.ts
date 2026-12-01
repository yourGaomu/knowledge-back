import type { ISODateTime } from './common';

export type ComponentName =
  | 'api'
  | 'worker'
  | 'postgres'
  | 'redis'
  | 'opensearch'
  | 'neo4j'
  | 'object_storage'
  | 'parser_light'
  | 'parser_heavy';

export interface HealthReport {
  status: 'ok' | 'degraded' | 'down';
  checked_at: ISODateTime;
  components: Array<{
    name: ComponentName;
    status: 'ok' | 'degraded' | 'down' | 'unknown';
    latency_ms?: number;
    version?: string;
    message?: string;
  }>;
  queues: Array<{
    name: string;
    pending: number;
    active: number;
    failed_24h: number;
    oldest_pending_age_s: number;
  }>;
  metrics?: {
    ingest_success_rate_24h?: number;
    search_p95_ms_1h?: number;
    mcp_calls_1h?: number;
  };
}

export interface ParserMode {
  id: 'grpc_v1' | 'opensandbox_v1';
  display_name: string;
  available: boolean;
  status: 'ready' | 'unconfigured';
}

export interface ParserSettings {
  active_mode: ParserMode['id'];
  settings_version: number;
  updated_at: ISODateTime;
  available_modes: ParserMode[];
}
