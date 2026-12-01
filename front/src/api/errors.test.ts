import { describe, expect, it } from 'vitest';
import { ApiError, isRetryable, normalizeError, parseRetryAfterMs } from './errors';

describe('errors', () => {
  it('normalizes target API error payload', () => {
    const headers = new Headers({ 'X-Request-Id': 'req-from-header', 'Retry-After': '5' });
    const err = normalizeError(
      422,
      {
        error: {
          code: 'url_blocked',
          message: '禁止内网地址',
          field_errors: { url: '私网地址不可达' },
          details: { ip: '127.0.0.1' },
          request_id: 'req-body',
        },
      },
      headers,
      'POST',
    );
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe('url_blocked');
    expect(err.message).toBe('禁止内网地址');
    expect(err.fieldErrors).toEqual({ url: '私网地址不可达' });
    expect(err.details).toEqual({ ip: '127.0.0.1' });
    expect(err.requestId).toBe('req-body');
    expect(err.retryAfterMs).toBe(5000);
  });

  it('normalizes legacy Go error payload { error: string }', () => {
    const headers = new Headers({ 'X-Request-Id': 'req-legacy' });
    const err429 = normalizeError(429, { error: '上传任务较多，请稍后重试' }, headers, 'POST');
    expect(err429.code).toBe('upload_slots_busy');
    expect(err429.message).toBe('上传任务较多，请稍后重试');
    expect(err429.requestId).toBe('req-legacy');

    const err415 = normalizeError(415, { error: '不支持的格式' }, headers, 'POST');
    expect(err415.code).toBe('unsupported_media_type');

    const err409 = normalizeError(409, { error: '只能重试当前知识库中的失败版本' }, headers, 'POST');
    expect(err409.code).toBe('version_state_conflict');
  });

  it('falls back to default message when body is malformed', () => {
    const err = normalizeError(502, 'bad gateway', null, 'GET');
    expect(err.code).toBe('internal');
    expect(err.message).toBeTruthy();
    expect(isRetryable(err)).toBe(true);
  });

  it('checks retryability properly', () => {
    expect(isRetryable(new ApiError('network_error', 'net', 0))).toBe(true);
    expect(isRetryable(new ApiError('timeout', 'to', 0))).toBe(true);
    expect(isRetryable(new ApiError('internal', 'err', 503))).toBe(true);
    expect(isRetryable(new ApiError('validation_failed', 'bad', 422))).toBe(false);
    expect(isRetryable(new Error('other'))).toBe(false);
  });

  it('parses Retry-After header in seconds', () => {
    expect(parseRetryAfterMs('12')).toBe(12000);
    expect(parseRetryAfterMs(undefined)).toBeUndefined();
  });
});
