export type ID = string;
export type ISODateTime = string; // RFC 3339
export type ISODate = string; // YYYY-MM-DD

export interface Page<T> {
  items: T[];
  next_cursor: string | null;
  total?: number;
}

export interface CursorParams {
  cursor?: string;
  page_size?: number;
  sort?: string;
}

export interface UserRef {
  id: ID;
  display_name: string;
  email?: string;
}

export interface ApiErrorBody {
  error: {
    code: ErrorCode;
    message: string;
    field_errors?: Record<string, string>;
    details?: Record<string, unknown>;
    request_id?: string;
  };
}

export type ErrorCode =
  // 通用
  | 'unauthenticated'
  | 'forbidden'
  | 'not_found'
  | 'validation_failed'
  | 'conflict'
  | 'rate_limited'
  | 'payload_too_large'
  | 'unsupported_media_type'
  | 'feature_unavailable'
  | 'internal'
  // 认证
  | 'invalid_credentials'
  | 'invitation_invalid'
  | 'invitation_reissue_required'
  | 'invitation_pending'
  | 'already_member'
  | 'invitation_email_mismatch'
  | 'password_policy'
  // 成员 & 空间治理
  | 'last_owner'
  | 'last_platform_admin'
  | 'owner_transfer_required'
  | 'space_pending_owner'
  // 知识库/文档
  | 'name_taken'
  | 'kb_access_required'
  | 'download_forbidden'
  | 'self_grant_confirmation_required'
  | 'duplicate_document'
  | 'version_state_conflict'
  | 'batch_state_conflict'
  | 'no_retryable_items'
  | 'idempotency_conflict'
  | 'stale_metadata_version'
  | 'stale_chunk_revision'
  | 'stale_schema_version'
  | 'stale_settings_version'
  | 'manual_changes_unacknowledged'
  | 'read_only_version'
  | 'kb_archived'
  | 'upload_slots_busy'
  | 'upload_parts_missing'
  | 'upload_part_invalid'
  | 'upload_session_expired'
  | 'upload_session_limit'
  | 'multipart_upload_gone'
  | 'url_blocked'
  | 'url_fetch_failed'
  | 'url_empty_content'
  | 'url_html_too_large'
  | 'processing_failed'
  | 'metadata_limit_exceeded'
  // 模型/外发
  | 'egress_not_authorized'
  | 'endpoint_not_approved'
  | 'credential_invalid'
  | 'credential_in_use'
  | 'budget_exceeded'
  // 客户端自生成
  | 'network_error'
  | 'timeout'
  | 'aborted';
