import { t } from '@/locales/zh-CN';
import { ApiError, normalizeError, parseRetryAfterMs } from './errors';
import { resolveCsrfToken } from './http';

export interface UploadFileOptions {
  url: string;
  file: File;
  fields?: Record<string, string>;
  onProgress?: (loaded: number, total: number) => void;
  signal?: AbortSignal;
  idempotencyKey?: string;
  maxRetries?: number;
  baseDelayMs?: number;
  createXhr?: () => XMLHttpRequest;
}

function sleepWithAbort(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new ApiError('aborted', t.errors.aborted, 0));
      return;
    }
    const onAbort = () => {
      clearTimeout(timer);
      reject(new ApiError('aborted', t.errors.aborted, 0));
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

interface UploadRequest {
  url: string; // 已授权的目标 REST 路径。
  body: Blob | FormData; // 请求体为单个文件分片或旧入口的表单。
  method: 'PUT' | 'POST'; // 分片用 PUT，单请求表单用 POST。
  timeoutMs?: number; // 请求超时毫秒，省略时使用浏览器默认值。
  onProgress?: (loaded: number, total: number) => void; // 当前请求字节级进度。
  signal?: AbortSignal; // 调用方取消信号。
  idempotencyKey?: string; // 表单上传用操作键，可省略。
  createXhr?: () => XMLHttpRequest; // 供测试注入的浏览器请求工厂。
}

function sendOnce(opts: UploadRequest): Promise<unknown> {
  return new Promise((resolve, reject) => {
    if (opts.signal?.aborted) {
      reject(new ApiError('aborted', t.errors.aborted, 0));
      return;
    }

    const xhr = opts.createXhr ? opts.createXhr() : new XMLHttpRequest();

    const onAbort = () => {
      xhr.abort();
    };
    opts.signal?.addEventListener('abort', onAbort, { once: true });

    const cleanup = () => {
      opts.signal?.removeEventListener('abort', onAbort);
    };

    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable) {
        opts.onProgress?.(ev.loaded, ev.total);
      }
    };

    xhr.onload = () => {
      cleanup();
      let parsed: unknown = undefined;
      if (xhr.responseText) {
        try {
          parsed = JSON.parse(xhr.responseText) as unknown;
        } catch {
          parsed = xhr.responseText;
        }
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(parsed);
        return;
      }
      const headersProxy = {
        get: (name: string) => xhr.getResponseHeader(name),
      };
      const apiErr = normalizeError(xhr.status, parsed, headersProxy, opts.method);
      const retryAfter = parseRetryAfterMs(xhr.getResponseHeader('Retry-After'));
      if (retryAfter !== undefined) {
        apiErr.retryAfterMs = retryAfter;
      }
      reject(apiErr);
    };

    xhr.onerror = () => {
      cleanup();
      reject(new ApiError('network_error', t.errors.network_error, 0));
    };

    xhr.ontimeout = () => {
      cleanup();
      reject(new ApiError('timeout', t.errors.timeout, 0));
    };

    xhr.onabort = () => {
      cleanup();
      reject(new ApiError('aborted', t.errors.aborted, 0));
    };

    xhr.open(opts.method, opts.url, true);
    if (opts.timeoutMs) xhr.timeout = opts.timeoutMs;
    if (opts.body instanceof Blob) xhr.setRequestHeader('Content-Type', 'application/octet-stream');
    xhr.withCredentials = true;

    const csrf = resolveCsrfToken();
    if (csrf) {
      xhr.setRequestHeader('X-CSRF-Token', csrf);
    }
    if (opts.idempotencyKey) {
      xhr.setRequestHeader('Idempotency-Key', opts.idempotencyKey);
    }

    xhr.send(opts.body);
  });
}

export async function uploadFile(opts: UploadFileOptions): Promise<unknown> {
  const formData = new FormData();
  formData.append('file', opts.file);
  for (const [key, value] of Object.entries(opts.fields ?? {})) formData.append(key, value);
  const request: UploadRequest = { ...opts, method: 'POST', body: formData };
  const maxRetries = opts.maxRetries ?? 3;
  const baseDelayMs = opts.baseDelayMs ?? 1000;

  let attempt = 0;
  while (true) {
    try {
      return await sendOnce(request);
    } catch (err) {
      if (err instanceof ApiError && err.status === 429 && attempt < maxRetries) {
        const delayMs = err.retryAfterMs ?? baseDelayMs * 2 ** attempt;
        attempt += 1;
        await sleepWithAbort(delayMs, opts.signal);
        continue;
      }
      throw err;
    }
  }
}

interface BinaryPartOptions {
  url: string; // 当前上传会话的单个分片路径。
  data: Blob; // 该分片的原始字节。
  onProgress?: (loaded: number) => void; // 已发送的当前分片字节数。
  signal?: AbortSignal; // 中止本次发送及其重试。
}

/** 发送可幂等重试的二进制分片。收到临时故障时重试该分片。 */
export async function uploadBinaryPart(opts: BinaryPartOptions): Promise<void> {
  for (let retry = 0; ; retry += 1) {
    try {
      await sendOnce({ ...opts, method: 'PUT', body: opts.data, timeoutMs: 60_000 });
      return;
    } catch (error) {
      const transient = error instanceof ApiError && (
        error.code === 'network_error' || error.code === 'timeout' || error.status === 429 || error.status >= 500
      );
      if (!transient || retry >= 3) throw error;
      opts.onProgress?.(0);
      await sleepWithAbort(error.retryAfterMs ?? 500 * 2 ** retry, opts.signal);
    }
  }
}
