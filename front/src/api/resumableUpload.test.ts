// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest';
import { http } from './http';
import { uploadResumable } from './resumableUpload';
import { uploadBinaryPart } from './upload';

vi.mock('./http', () => ({ http: { post: vi.fn() } }));
vi.mock('./upload', () => ({ uploadBinaryPart: vi.fn() }));

afterEach(() => vi.resetAllMocks());

describe('分片上传', () => {
  it('恢复已存分片，以限定并行度发送其余分片，并绑定批次', async () => {
    const options = {
      url: '/upload-sessions', file: new File(['abcdef'], 'fixture.txt'),
      settings: { part_bytes: 2, parallel_parts: 2 }, batchId: 'batch', batchItem: 1,
      onProgress: vi.fn(),
    };
    const release: Array<() => void> = [];
    vi.mocked(http.post).mockResolvedValueOnce({ id: 'session', parts: [1] }).mockResolvedValueOnce({ accepted: true });
    vi.mocked(uploadBinaryPart).mockImplementation(() => new Promise((resolve) => release.push(resolve)));

    const result = uploadResumable(options);
    await vi.waitFor(() => expect(release).toHaveLength(2));
    expect(options.onProgress).toHaveBeenNthCalledWith(1, 2, 6);
    expect(vi.mocked(uploadBinaryPart).mock.calls.map(([request]) => request.url)).toEqual([
      '/upload-sessions/session/parts/2', '/upload-sessions/session/parts/3',
    ]);
    expect(http.post).toHaveBeenCalledWith('/upload-sessions', expect.objectContaining({
      body: expect.objectContaining({ batch_id: 'batch', batch_item: 1, part_sha256: [
        'fb8e20fc2e4c3f248c60c39bd652f3c1347298bb977b8b4d5903b85055620603',
        '21e721c35a5823fdb452fa2f9f0a612c74fb952e06927489c6b27a43b817bed4',
        '4ca669ac3713d1f4aea07dae8dcc0d1c9867d27ea82a3ba4e6158a42206f959b',
      ] }),
    }));
    expect(http.post).toHaveBeenCalledTimes(1);
    release.forEach((resolve) => resolve());
    await expect(result).resolves.toEqual({ accepted: true });
    expect(options.onProgress).toHaveBeenLastCalledWith(6, 6);
    expect(http.post).toHaveBeenLastCalledWith('/upload-sessions/session/complete', expect.objectContaining({ body: {} }));
  });
});
