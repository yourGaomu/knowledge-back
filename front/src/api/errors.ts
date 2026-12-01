import { t } from '@/locales/zh-CN';
import type { ErrorCode } from './types';

export const DEFAULT_ERROR_MESSAGES: Record<ErrorCode, string> = {
  unauthenticated: t.errors.unauthenticated,
  invalid_credentials: t.errors.invalid_credentials,
  forbidden: t.errors.forbidden,
  not_found: t.errors.not_found,
  validation_failed: t.errors.validation_failed,
  conflict: t.errors.conflict,
  version_state_conflict: t.errors.version_state_conflict,
  batch_state_conflict: t.errors.batch_state_conflict,
  no_retryable_items: t.errors.no_retryable_items,
  idempotency_conflict: t.errors.idempotency_conflict,
  stale_metadata_version: t.errors.stale_metadata_version,
  stale_chunk_revision: t.errors.stale_chunk_revision,
  stale_schema_version: t.errors.stale_schema_version,
  stale_settings_version: t.errors.stale_settings_version,
  manual_changes_unacknowledged: t.errors.manual_changes_unacknowledged,
  duplicate_document: t.errors.duplicate_document,
  name_taken: t.errors.name_taken,
  last_owner: t.errors.last_owner,
  last_platform_admin: t.errors.last_platform_admin,
  owner_transfer_required: t.errors.owner_transfer_required,
  space_pending_owner: t.errors.space_pending_owner,
  invitation_reissue_required: t.errors.invitation_reissue_required,
  invitation_pending: t.errors.invitation_pending,
  already_member: t.errors.already_member,
  kb_access_required: t.errors.kb_access_required,
  download_forbidden: t.errors.download_forbidden,
  self_grant_confirmation_required: t.errors.self_grant_confirmation_required,
  credential_in_use: t.errors.credential_in_use,
  read_only_version: t.errors.read_only_version,
  kb_archived: t.errors.kb_archived,
  payload_too_large: t.errors.payload_too_large,
  unsupported_media_type: t.errors.unsupported_media_type,
  rate_limited: t.errors.rate_limited,
  upload_slots_busy: t.errors.upload_slots_busy,
  upload_parts_missing: t.errors.upload_parts_missing,
  upload_part_invalid: t.errors.upload_part_invalid,
  upload_session_expired: t.errors.upload_session_expired,
  upload_session_limit: t.errors.upload_session_limit,
  multipart_upload_gone: t.errors.multipart_upload_gone,
  url_blocked: t.errors.url_blocked,
  url_fetch_failed: t.errors.url_fetch_failed,
  url_empty_content: t.errors.url_empty_content,
  url_html_too_large: t.errors.url_html_too_large,
  processing_failed: t.errors.processing_failed,
  metadata_limit_exceeded: t.errors.metadata_limit_exceeded,
  egress_not_authorized: t.errors.egress_not_authorized,
  endpoint_not_approved: t.errors.endpoint_not_approved,
  credential_invalid: t.errors.credential_invalid,
  budget_exceeded: t.errors.budget_exceeded,
  feature_unavailable: t.errors.feature_unavailable,
  invitation_invalid: t.errors.invitation_invalid,
  invitation_email_mismatch: t.errors.invitation_email_mismatch,
  password_policy: t.errors.password_policy,
  internal: t.errors.internal,
  network_error: t.errors.network_error,
  timeout: t.errors.timeout,
  aborted: t.errors.aborted,
};

export class ApiError extends Error {
  constructor(
    public code: ErrorCode,
    message: string,
    public status: number,
    public fieldErrors?: Record<string, string>,
    public details?: Record<string, unknown>,
    public requestId?: string,
    public retryAfterMs?: number,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export function isRetryable(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    (err.code === 'network_error' || err.code === 'timeout' || err.status >= 500)
  );
}

function isErrorCode(value: unknown): value is ErrorCode {
  return typeof value === 'string' && value in DEFAULT_ERROR_MESSAGES;
}

function inferCodeFromStatus(status: number, method = 'GET'): ErrorCode {
  if (status === 401) return 'unauthenticated';
  if (status === 403) return 'forbidden';
  if (status === 404) return 'not_found';
  if (status === 409) return 'version_state_conflict';
  if (status === 413) return 'payload_too_large';
  if (status === 415) return 'unsupported_media_type';
  if (status === 429) return method.toUpperCase() === 'POST' ? 'upload_slots_busy' : 'rate_limited';
  if (status === 400 || status === 422) return 'validation_failed';
  if (status === 501) return 'feature_unavailable';
  if (status >= 500) return 'internal';
  return 'internal';
}

export function parseRetryAfterMs(headerValue: string | null | undefined): number | undefined {
  if (!headerValue) return undefined;
  const trimmed = headerValue.trim();
  const seconds = Number(trimmed);
  if (Number.isFinite(seconds) && seconds >= 0) {
    return Math.round(seconds * 1000);
  }
  const parsedDate = Date.parse(trimmed);
  if (!Number.isNaN(parsedDate)) {
    return Math.max(0, parsedDate - Date.now());
  }
  return undefined;
}

export function normalizeError(
  status: number,
  body: unknown,
  headers?: Pick<Headers, 'get'> | null,
  method = 'GET',
): ApiError {
  const headerRequestId = headers?.get('X-Request-Id') ?? undefined;
  const retryAfterMs = parseRetryAfterMs(headers?.get('Retry-After'));

  if (body && typeof body === 'object' && 'error' in body) {
    const rawError = (body as { error: unknown }).error;

    // 现有 Go 开发后端格式：{ "error": "中文消息" }
    if (typeof rawError === 'string') {
      const code = inferCodeFromStatus(status, method);
      const message = rawError.trim() || DEFAULT_ERROR_MESSAGES[code];
      return new ApiError(code, message, status, undefined, undefined, headerRequestId, retryAfterMs);
    }

    // 目标契约格式：{ "error": { code, message, field_errors?, details?, request_id? } }
    if (rawError && typeof rawError === 'object') {
      const errObj = rawError as Record<string, unknown>;
      const code = isErrorCode(errObj.code) ? errObj.code : inferCodeFromStatus(status, method);
      const message =
        typeof errObj.message === 'string' && errObj.message.trim()
          ? errObj.message
          : DEFAULT_ERROR_MESSAGES[code];
      const fieldErrors =
        errObj.field_errors && typeof errObj.field_errors === 'object'
          ? (errObj.field_errors as Record<string, string>)
          : undefined;
      const details =
        errObj.details && typeof errObj.details === 'object'
          ? (errObj.details as Record<string, unknown>)
          : undefined;
      const requestId =
        typeof errObj.request_id === 'string' && errObj.request_id.trim()
          ? errObj.request_id
          : headerRequestId;

      return new ApiError(code, message, status, fieldErrors, details, requestId, retryAfterMs);
    }
  }

  const fallbackCode = inferCodeFromStatus(status, method);
  return new ApiError(
    fallbackCode,
    DEFAULT_ERROR_MESSAGES[fallbackCode],
    status,
    undefined,
    undefined,
    headerRequestId,
    retryAfterMs,
  );
}
