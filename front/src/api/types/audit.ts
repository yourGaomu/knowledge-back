import type { CursorParams, ID, ISODateTime } from './common';

export interface AuditLog {
  id: ID;
  at: ISODateTime;
  actor: {
    type: 'user' | 'mcp_token' | 'api_token' | 'system';
    id: ID | null;
    name: string;
  };
  space_id?: ID | null;
  kb_id?: ID | null;
  action: string;
  resource: { type: string; id: ID | null; name?: string | null };
  result: 'success' | 'denied' | 'failed';
  ip?: string | null;
  user_agent?: string | null;
  details?: Record<string, string | number | boolean | null>;
}

export interface AuditQuery extends CursorParams {
  from?: ISODateTime;
  to?: ISODateTime;
  actor_type?: AuditLog['actor']['type'];
  actor_id?: ID;
  action?: string[];
  result?: AuditLog['result'][];
  resource_type?: string;
  kb_id?: ID;
}

export interface AuditActionDef {
  action: string;
  label: string;
  group: string;
}
