import { t } from '@/locales/zh-CN';
import { ApiError, normalizeError } from './errors';

export type QueryValue =
  | string
  | number
  | boolean
  | string[]
  | number[]
  | undefined
  | null;

export interface RequestOptions {
  query?: Record<string, QueryValue>;
  body?: unknown;
  headers?: Record<string, string>;
  signal?: AbortSignal;
  timeoutMs?: number;
  idempotencyKey?: string;
  skipAuthRedirect?: boolean;
}

interface HttpConfig {
  getCsrfToken?: () => string | undefined;
  onUnauthenticated?: () => void;
}

let httpConfig: HttpConfig = {};

export function configureHttp(config: HttpConfig): void {
  httpConfig = config;
}

export function readCsrfCookie(): string | undefined {
  if (typeof document === 'undefined' || !document.cookie) {
    return undefined;
  }
  const pairs = document.cookie.split(';');
  for (const pair of pairs) {
    const idx = pair.indexOf('=');
    if (idx <= 0) continue;
    const key = pair.slice(0, idx).trim();
    if (key === 'mk_csrf') {
      return decodeURIComponent(pair.slice(idx + 1).trim());
    }
  }
  return undefined;
}

export function resolveCsrfToken(): string | undefined {
  return httpConfig.getCsrfToken?.() ?? readCsrfCookie();
}

export function buildUrl(path: string, query?: Record<string, QueryValue>): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, raw] of Object.entries(query)) {
    if (raw === undefined || raw === null || raw === '') continue;
    if (Array.isArray(raw)) {
      for (const item of raw) {
        if (item !== undefined && item !== null && item !== '') {
          params.append(key, String(item));
        }
      }
      continue;
    }
    params.append(key, String(raw));
  }
  const qs = params.toString();
  if (!qs) return path;
  return path.includes('?') ? `${path}&${qs}` : `${path}?${qs}`;
}

async function parseResponseBody(res: Response): Promise<unknown> {
  if (res.status === 204) return undefined;
  const text = await res.text();
  if (!text) return undefined;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return text;
  }
}

export async function request<T>(
  method: string,
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  const {
    query,
    body,
    headers: customHeaders,
    signal: externalSignal,
    timeoutMs = 20_000,
    idempotencyKey,
    skipAuthRedirect = false,
  } = options;

  const url = buildUrl(path, query);
  const headers = new Headers(customHeaders);
  const upperMethod = method.toUpperCase();

  if (upperMethod !== 'GET' && upperMethod !== 'HEAD') {
    const csrf = resolveCsrfToken();
    if (csrf && !headers.has('X-CSRF-Token')) {
      headers.set('X-CSRF-Token', csrf);
    }
  }
  if (idempotencyKey) {
    headers.set('Idempotency-Key', idempotencyKey);
  }

  let requestBody: BodyInit | undefined;
  if (body !== undefined) {
    if (body instanceof FormData || typeof body === 'string') {
      requestBody = body;
    } else {
      if (!headers.has('Content-Type')) {
        headers.set('Content-Type', 'application/json; charset=utf-8');
      }
      requestBody = JSON.stringify(body);
    }
  }

  const controller = new AbortController();
  let timedOut = false;
  let abortedByCaller = externalSignal?.aborted ?? false;

  const onExternalAbort = () => {
    abortedByCaller = true;
    controller.abort();
  };
  if (externalSignal) {
    if (externalSignal.aborted) {
      throw new ApiError('aborted', t.errors.aborted, 0);
    }
    externalSignal.addEventListener('abort', onExternalAbort, { once: true });
  }

  const timer =
    timeoutMs > 0
      ? setTimeout(() => {
          timedOut = true;
          controller.abort();
        }, timeoutMs)
      : undefined;

  try {
    const res = await fetch(url, {
      method: upperMethod,
      headers,
      body: requestBody,
      credentials: 'include',
      signal: controller.signal,
    });

    const parsed = await parseResponseBody(res);

    if (!res.ok) {
      const apiErr = normalizeError(res.status, parsed, res.headers, upperMethod);
      if (res.status === 401 && !skipAuthRedirect) {
        httpConfig.onUnauthenticated?.();
      }
      throw apiErr;
    }

    return parsed as T;
  } catch (err) {
    if (err instanceof ApiError) {
      throw err;
    }
    if (abortedByCaller) {
      throw new ApiError('aborted', t.errors.aborted, 0);
    }
    if (timedOut) {
      throw new ApiError('timeout', t.errors.timeout, 0);
    }
    throw new ApiError('network_error', t.errors.network_error, 0);
  } finally {
    if (timer !== undefined) {
      clearTimeout(timer);
    }
    if (externalSignal) {
      externalSignal.removeEventListener('abort', onExternalAbort);
    }
  }
}

export const http = {
  get: <T>(url: string, o?: RequestOptions) => request<T>('GET', url, o),
  post: <T>(url: string, o?: RequestOptions) => request<T>('POST', url, o),
  put: <T>(url: string, o?: RequestOptions) => request<T>('PUT', url, o),
  patch: <T>(url: string, o?: RequestOptions) => request<T>('PATCH', url, o),
  del: <T>(url: string, o?: RequestOptions) => request<T>('DELETE', url, o),
};
