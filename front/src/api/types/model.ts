import type { ID, ISODateTime, UserRef } from './common';

export type ModelCapability = 'embedding' | 'rerank' | 'graph_extraction' | 'vlm' | 'chat';
export type EndpointAdapter =
  | 'openai_embeddings'
  | 'openai_chat'
  | 'openai_multimodal_chat'
  | 'cohere_rerank'
  | 'bailian_rerank';

export interface ModelEndpoint {
  id: ID;
  name: string;
  adapter: EndpointAdapter;
  base_url: string;
  host: string;
  category: 'external' | 'internal';
  capabilities: ModelCapability[];
  version: number;
  status: 'active' | 'disabled';
  allowed_spaces: { mode: 'all' | 'selected'; space_ids: ID[] };
  shared_credential: { id: ID; masked_key: string } | null;
  created_at: ISODateTime;
  updated_at: ISODateTime;
}

export interface ModelEndpointInput {
  name: string;
  adapter: EndpointAdapter;
  base_url: string;
  category: 'external' | 'internal';
  capabilities: ModelCapability[];
  status: 'active' | 'disabled';
  allowed_spaces: ModelEndpoint['allowed_spaces'];
  shared_api_key?: string;
}

export interface SpaceEndpointView {
  id: ID;
  name: string;
  adapter: EndpointAdapter;
  host: string;
  category: 'external' | 'internal';
  capabilities: ModelCapability[];
  version: number;
  status: 'active' | 'disabled';
  shared_credential_available: boolean;
}

export interface EgressPolicy {
  external_enabled: boolean;
  grants: Array<{ endpoint_id: ID; capabilities: ModelCapability[] }>;
  updated_by?: UserRef | null;
  updated_at?: ISODateTime | null;
}

export type EgressPolicyUpdate = Omit<EgressPolicy, 'updated_by' | 'updated_at'>;

export interface CredentialVerifyResult {
  ok: boolean;
  latency_ms?: number;
  code?: string;
  message: string;
  checked_at: ISODateTime;
}

export interface Credential {
  id: ID;
  owner: 'space' | 'platform_shared';
  endpoint_id: ID;
  endpoint_name: string;
  name: string;
  masked_key: string;
  status: 'active' | 'invalid' | 'revoked';
  last_verified_at?: ISODateTime | null;
  last_verify?: CredentialVerifyResult | null;
  bindings_count: number;
  created_by: UserRef | null;
  created_at: ISODateTime;
  rotated_at?: ISODateTime | null;
}
