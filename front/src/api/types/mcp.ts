import type { AuditLog } from './audit';
import type { ID, ISODateTime, UserRef } from './common';

export type McpTool =
  | 'list_knowledge_bases'
  | 'search_knowledge'
  | 'read_source'
  | 'read_chunk_context'
  | 'query_graph';

export interface McpToken {
  id: ID;
  space_id: ID;
  name: string;
  prefix: string;
  kb_scope: { mode: 'all' | 'selected'; kb_ids: ID[] };
  tools: McpTool[];
  rate_limit_per_minute: number;
  max_response_tokens: number;
  status: 'active' | 'revoked' | 'expired';
  expires_at: ISODateTime | null;
  last_used_at?: ISODateTime | null;
  owner: UserRef;
  created_by: UserRef;
  created_at: ISODateTime;
}

export interface McpTokenCreateRequest {
  name: string;
  expires_in_days: number | null;
  kb_scope: McpToken['kb_scope'];
  tools: McpTool[];
  rate_limit_per_minute: number;
  max_response_tokens: number;
}

export type McpTokenUpdateRequest = Partial<Omit<McpTokenCreateRequest, 'expires_in_days'>>;

export interface McpTokenSecret {
  token: McpToken;
  secret: string;
  endpoint_url: string;
}

export interface McpUsage {
  window: '24h' | '7d';
  calls: number;
  errors: number;
  denied: number;
  rate_limited: number;
  by_tool: Partial<Record<McpTool, number>>;
  recent: AuditLog[];
}
