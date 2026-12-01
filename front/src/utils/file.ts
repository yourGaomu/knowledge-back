import { sha256 } from '@noble/hashes/sha256';
import { bytesToHex } from '@noble/hashes/utils';
import type { Capabilities } from '@/api/types';
import { formatBytes } from './format';

export function getFileExtension(filename: string): string {
  const trimmed = filename.trim();
  const lastDot = trimmed.lastIndexOf('.');
  if (lastDot <= 0 || lastDot === trimmed.length - 1) {
    return '';
  }
  return trimmed.slice(lastDot + 1).toLowerCase();
}

export interface FileValidationResult {
  valid: boolean;
  reason?: string;
}

export function validateUploadFile(
  file: Pick<File, 'name' | 'size'>,
  uploadCap: Pick<Capabilities['upload'], 'allowed_extensions' | 'max_file_bytes'>,
): FileValidationResult {
  if (!file.name || file.name.length > 255 || /[/\\\0\r\n]/.test(file.name)) {
    return { valid: false, reason: '文件名不合法或长度超过 255 个字符' };
  }
  const ext = getFileExtension(file.name);
  const allowed = uploadCap.allowed_extensions.map((e) => e.toLowerCase());
  if (!ext || !allowed.includes(ext)) {
    return {
      valid: false,
      reason: `不支持的文件格式，支持：${allowed.join('、')}`,
    };
  }
  if (file.size <= 0) {
    return { valid: false, reason: '文件为空，无法上传' };
  }
  if (file.size > uploadCap.max_file_bytes) {
    return {
      valid: false,
      reason: `文件大小超过上限（最大 ${formatBytes(uploadCap.max_file_bytes)}）`,
    };
  }
  return { valid: true };
}

export async function sha256Hex(input: Blob | ArrayBuffer | Uint8Array): Promise<string> {
  let buffer: ArrayBuffer;
  if (
    input instanceof ArrayBuffer ||
    Object.prototype.toString.call(input) === '[object ArrayBuffer]'
  ) {
    buffer = input as ArrayBuffer;
  } else if (ArrayBuffer.isView(input)) {
    const copy = new Uint8Array(input.byteLength);
    copy.set(new Uint8Array(input.buffer, input.byteOffset, input.byteLength));
    buffer = copy.buffer;
  } else {
    buffer = await input.arrayBuffer();
  }
  const digest = globalThis.crypto?.subtle
    ? new Uint8Array(await crypto.subtle.digest('SHA-256', buffer))
    : sha256(new Uint8Array(buffer));
  return bytesToHex(digest);
}
