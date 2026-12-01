import { sha256 } from '@noble/hashes/sha256';
import { bytesToHex, utf8ToBytes } from '@noble/hashes/utils';
import { newUploadId } from '@/utils/uploadId';
import type { DocumentCreateMeta } from './types';

const resumeTTL = 24 * 60 * 60 * 1000;

/** 用选件的稳定顺序给批次条目编号，重新选择时不依赖队列生成的临时 ID。 */
export function uploadFileIdentity(file: File): string {
  return JSON.stringify([file.name, file.size, file.lastModified]);
}

/** 计算批次恢复键。会话存储只写摘要、操作键和过期时间。 */
export function uploadBatchResumeKey(scope: string[], files: File[], meta?: DocumentCreateMeta): string {
  const input = JSON.stringify([scope, files.map(uploadFileIdentity).sort(), meta]);
  return 'mk.upload-batch.' + bytesToHex(sha256(utf8ToBytes(input)));
}

/** 恢复同一浏览器标签页的批次创建操作键，存储不可用时仍可在当前队列重试。 */
export function resumeBatchCreate(storeKey: string): string {
  try {
    const existing = sessionStorage.getItem(storeKey);
    if (existing) {
      const [expiresAt, id] = existing.split(':');
      if (Number(expiresAt) > Date.now() && id) return id;
    }
  } catch { /* 浏览器禁用会话存储时，仅保留当前队列内的批次。 */ }
  const id = newUploadId();
  try {
    sessionStorage.setItem(storeKey, String(Date.now() + resumeTTL) + ':' + id);
  } catch { /* 浏览器禁用会话存储时，仍可新建批次。 */ }
  return id;
}

/** 已经明确关闭的批次不再作为新选件的恢复目标。 */
export function forgetUploadBatch(storeKey: string): void {
  try {
    sessionStorage.removeItem(storeKey);
  } catch { /* 浏览器禁用会话存储时没有需清理的记录。 */ }
}
