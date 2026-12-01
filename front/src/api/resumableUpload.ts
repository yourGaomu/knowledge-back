import { sha256Hex } from '@/utils/file';
import { t } from '@/locales/zh-CN';
import { ApiError } from './errors';
import { http } from './http';
import { seg } from './paths';
import { uploadBinaryPart } from './upload';

export interface ResumableUploadSettings {
  part_bytes: number; // 原件的固定分片字节数。
  parallel_parts: number; // 同一文件允许并行发送的最大分片数。
}

interface Options {
  url: string; // 当前知识库的上传会话 REST 路径。
  file: File; // 用户本次从浏览器选择的文件。
  settings: ResumableUploadSettings; // 正式后端公开的分片大小和并发上限。
  batchItem?: number; // 批次内的文件序号，用于区分完全相同的两个批次项。
  batchId?: string; // 首版登记时可选的批次 UUID。
  documentId?: string; // 换版目标文档 UUID，首次导入时不传。
  title?: string; // 首次导入的标题覆盖值。
  tags?: string[]; // 首次导入的文档标签。
  acknowledge?: boolean; // 换版时是否确认旧人工修改不继承。
  signal?: AbortSignal; // 取消等待或正在进行的上传请求。
  onProgress?: (loaded: number, total: number) => void; // 字节级文件合计进度。
}

interface UploadSession {
  id: string; // 服务端持久化的上传会话 UUID。
  parts: number[]; // 服务端已接收的分片序号，从 1 开始。
}

function checkAbort(signal?: AbortSignal) {
  if (signal?.aborted) throw new ApiError('aborted', t.errors.aborted, 0);
}

/** 根据文件分片摘要获取续传会话，并行发送缺失分片并确认入库。 */
export async function uploadResumable<T>(opts: Options): Promise<T> {
  const { file, settings, signal } = opts;
  const { part_bytes: partSize, parallel_parts: parallel } = settings;
  if (!Number.isSafeInteger(partSize) || partSize <= 0 || !Number.isSafeInteger(parallel) || parallel <= 0) {
    throw new ApiError('validation_failed', '上传配置无效，请刷新后重试', 0);
  }
  const slices: Blob[] = [];
  const hashes: string[] = [];
  // 1. 逐片计算摘要，避免一次性读取整个大文件。重选同一文件可恢复同一会话。
  for (let offset = 0; offset < file.size; offset += partSize) {
    checkAbort(signal);
    const part = file.slice(offset, offset + partSize);
    slices.push(part);
    hashes.push(await sha256Hex(part));
  }
  checkAbort(signal);
  const session = await http.post<UploadSession>(opts.url, {
    body: {
      filename: file.name,
      size_bytes: file.size,
      part_sha256: hashes,
      document_id: opts.documentId,
      batch_id: opts.batchId,
      batch_item: opts.batchItem,
      title: opts.title,
      tags: opts.tags,
      acknowledge: opts.acknowledge,
    },
    signal,
  });

  // 2. 使用服务端已确认的进度，剩余分片交给有限并发的任务池。
  const received = new Set(session.parts);
  const loaded = slices.map((slice, index) => received.has(index + 1) ? slice.size : 0);
  const report = () => opts.onProgress?.(loaded.reduce((total, size) => total + size, 0), file.size);
  report();
  let cursor = 0;
  let failed = false;
  const worker = async () => {
    while (!failed && cursor < slices.length) {
      const index = cursor++;
      const slice = slices[index];
      if (!slice || received.has(index + 1)) continue;
      try {
        await uploadBinaryPart({
          url: `${opts.url}/${seg(session.id)}/parts/${index + 1}`,
          data: slice,
          signal,
          onProgress: (bytes) => {
            loaded[index] = bytes;
            report();
          },
        });
        loaded[index] = slice.size;
        report();
      } catch (error) {
        failed = true;
        throw error;
      }
    }
  };
  const results = await Promise.allSettled(Array.from({ length: Math.min(parallel, slices.length) }, worker));
  const failure = results.find((result) => result.status === 'rejected');
  if (failure?.status === 'rejected') throw failure.reason;
  checkAbort(signal);

  // 3. 服务端验证完整原件后登记解析任务。响应丢失时重新选同一文件即可重放完成。
  return http.post<T>(`${opts.url}/${seg(session.id)}/complete`, {
    body: {},
    signal,
    timeoutMs: 65_000,
  });
}
