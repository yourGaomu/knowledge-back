import type { ID, ISODateTime } from './common';

export type PlatformRole = 'platform_admin' | 'none';
export type SpaceRole = 'owner' | 'admin' | 'editor' | 'viewer';

export type Permission =
  | 'space.view'
  | 'space.update'
  | 'member.view'
  | 'member.manage'
  | 'kb.view'
  | 'kb.create'
  | 'kb.manage_access'
  | 'kb.update_settings'
  | 'kb.archive'
  | 'kb.delete'
  | 'schema.manage'
  | 'doc.view'
  | 'doc.download'
  | 'doc.create'
  | 'doc.new_version'
  | 'doc.reparse'
  | 'doc.retry'
  | 'doc.cancel'
  | 'doc.edit_metadata'
  | 'doc.withdraw'
  | 'doc.restore'
  | 'doc.delete'
  | 'chunk.edit'
  | 'chunk.toggle'
  | 'batch.view'
  | 'batch.manage'
  | 'search.debug'
  | 'graph.view'
  | 'graph.retry'
  | 'mcp.view'
  | 'mcp.self_manage'
  | 'mcp.manage'
  | 'model.view'
  | 'model.manage'
  | 'audit.view';

export interface User {
  id: ID;
  email: string;
  display_name: string;
  status: 'active' | 'disabled' | 'invited';
  platform_role: PlatformRole;
  created_at: ISODateTime;
  last_login_at?: ISODateTime | null;
}

export interface SpaceSummary {
  id: ID;
  name: string;
  description?: string;
  status: 'pending_owner' | 'active' | 'archived';
}

export interface Membership {
  space: SpaceSummary;
  role: SpaceRole;
  permissions: Permission[];
}

export interface Me {
  user: User;
  memberships: Membership[];
  csrf_token?: string;
}

export interface InvitationPublic {
  email: string;
  space_name: string;
  role: SpaceRole;
  inviter_name: string;
  expires_at: ISODateTime;
  account_exists: boolean;
}

export interface ApiToken {
  id: ID;
  name: string;
  prefix: string;
  created_at: ISODateTime;
  expires_at: ISODateTime | null;
  last_used_at?: ISODateTime | null;
  status: 'active' | 'revoked' | 'expired';
}

export interface ApiTokenSecret {
  token: ApiToken;
  secret: string;
}
