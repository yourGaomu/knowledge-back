import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from './errors';
import { uploadFile } from './upload';

interface FakeXhrBehavior {
  status: number;
  responseText: string;
  headers?: Record<string, string>;
  progressEvents?: Array<[number, number]>;
}

function createFakeXhrFactory(queue: FakeXhrBehavior[]): () => XMLHttpRequest {
  class FakeXhr {
    status = 0;
    responseText = '';
    withCredentials = false;
    headers: Record<string, string> = {};
    upload: { onprogress: ((ev: ProgressEvent) => void) | null } = { onprogress: null };
    onload: (() => void) | null = null;
    onerror: (() => void) | null = null;
    ontimeout: (() => void) | null = null;
    onabort: (() => void) | null = null;
    private responseHeaders: Record<string, string> = {};
    private aborted = false;

    open() {}
    setRequestHeader(k: string, v: string) {
      this.headers[k] = v;
    }
    getResponseHeader(k: string) {
      return this.responseHeaders[k] ?? null;
    }
    abort() {
      this.aborted = true;
      this.onabort?.();
    }
    send() {
      const next = queue.shift();
      if (!next) throw new Error('unexpected xhr send');
      queueMicrotask(() => {
        if (this.aborted) return;
        for (const [loaded, total] of next.progressEvents ?? []) {
          this.upload.onprogress?.({
            lengthComputable: true,
            loaded,
            total,
          } as ProgressEvent);
        }
        this.status = next.status;
        this.responseText = next.responseText;
        this.responseHeaders = next.headers ?? {};
        this.onload?.();
      });
    }
  }

  return () => new FakeXhr() as unknown as XMLHttpRequest;
}

describe('uploadFile', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('reports progress and retries 429 with backoff before succeeding', async () => {
    const createXhr = createFakeXhrFactory([
      {
        status: 429,
        responseText: JSON.stringify({ error: '上传任务较多，请稍后重试' }),
        headers: { 'Retry-After': '0' },
      },
      {
        status: 202,
        responseText: JSON.stringify({ id: 'v1' }),
        progressEvents: [
          [50, 100],
          [100, 100],
        ],
      },
    ]);

    const progressCalls: number[] = [];
    const file = new File(['abc'], 'a.txt', { type: 'text/plain' });
    const res = await uploadFile({
      url: '/v1/documents',
      file,
      baseDelayMs: 1,
      createXhr,
      onProgress: (loaded, total) => progressCalls.push(Math.round((loaded / total) * 100)),
    });
    expect(res).toEqual({ id: 'v1' });
    expect(progressCalls).toEqual([50, 100]);
  });

  it('fails after exhausting 429 retries', async () => {
    const createXhr = createFakeXhrFactory([
      { status: 429, responseText: JSON.stringify({ error: 'busy' }), headers: { 'Retry-After': '0' } },
      { status: 429, responseText: JSON.stringify({ error: 'busy' }), headers: { 'Retry-After': '0' } },
    ]);

    const file = new File(['abc'], 'a.txt', { type: 'text/plain' });
    await expect(
      uploadFile({ url: '/v1/documents', file, maxRetries: 1, baseDelayMs: 1, createXhr }),
    ).rejects.toMatchObject({ code: 'upload_slots_busy', status: 429 });
  });

  it('aborts cleanly via AbortSignal', async () => {
    const controller = new AbortController();
    controller.abort();
    const file = new File(['abc'], 'a.txt', { type: 'text/plain' });
    await expect(
      uploadFile({ url: '/v1/documents', file, signal: controller.signal }),
    ).rejects.toBeInstanceOf(ApiError);
  });
});
