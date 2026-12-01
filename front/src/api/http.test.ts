import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from './errors';
import { buildUrl, configureHttp, http } from './http';

describe('http client', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    configureHttp({});
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('serializes array query parameters as repeated keys', () => {
    expect(
      buildUrl('/api/v1/docs', {
        status: ['failed', 'queued'],
        q: '报销',
        empty: '',
        none: undefined,
      }),
    ).toBe('/api/v1/docs?status=failed&status=queued&q=%E6%8A%A5%E9%94%80');
  });

  it('injects CSRF and Idempotency-Key headers on write requests and handles 204', async () => {
    configureHttp({ getCsrfToken: () => 'csrf-xyz' });
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(null, { status: 204, headers: { 'X-Request-Id': 'req-204' } }),
    );
    globalThis.fetch = fetchMock;

    const result = await http.post<void>('/api/v1/items', {
      body: { name: 'test' },
      idempotencyKey: 'idem-1',
    });

    expect(result).toBeUndefined();
    const [, init] = fetchMock.mock.calls[0]!;
    const sentHeaders = init?.headers as Headers;
    expect(sentHeaders.get('X-CSRF-Token')).toBe('csrf-xyz');
    expect(sentHeaders.get('Idempotency-Key')).toBe('idem-1');
    expect(sentHeaders.get('Content-Type')).toBe('application/json; charset=utf-8');
    expect(init?.credentials).toBe('include');
  });

  it('triggers onUnauthenticated on 401 unless skipAuthRedirect is true', async () => {
    const onUnauth = vi.fn();
    configureHttp({ onUnauthenticated: onUnauth });

    globalThis.fetch = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: { code: 'unauthenticated', message: '未登录' } }), {
          status: 401,
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: { code: 'invalid_credentials', message: '密码错误' } }), {
          status: 401,
        }),
      );

    await expect(http.get('/api/v1/spaces/s1')).rejects.toBeInstanceOf(ApiError);
    expect(onUnauth).toHaveBeenCalledTimes(1);

    await expect(
      http.post('/api/v1/auth/login', { body: {}, skipAuthRedirect: true }),
    ).rejects.toBeInstanceOf(ApiError);
    expect(onUnauth).toHaveBeenCalledTimes(1);
  });

  it('normalizes timeout errors cleanly', async () => {
    vi.useFakeTimers();
    globalThis.fetch = vi.fn<typeof fetch>().mockImplementation(
      (_input, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'));
          });
        }),
    );

    const promise = http.get('/api/v1/slow', { timeoutMs: 500 });
    const assertion = expect(promise).rejects.toMatchObject({ code: 'timeout' });
    await vi.advanceTimersByTimeAsync(500);
    await assertion;
  });
});
