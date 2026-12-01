import { describe, expect, it } from 'vitest';
import { getFileExtension, sha256Hex, validateUploadFile } from './file';

describe('file utils', () => {
  const cap = {
    allowed_extensions: ['md', 'txt', 'docx', 'xlsx', 'pdf'],
    max_file_bytes: 16 * 1024 * 1024,
  };

  it('extracts lowercase extensions safely', () => {
    expect(getFileExtension('handbook.PDF')).toBe('pdf');
    expect(getFileExtension('noext')).toBe('');
    expect(getFileExtension('.gitignore')).toBe('');
  });

  it('validates upload files against extensions, size, and filename rules', () => {
    expect(validateUploadFile({ name: 'a.pdf', size: 1024 }, cap).valid).toBe(true);
    expect(validateUploadFile({ name: 'a.exe', size: 1024 }, cap).valid).toBe(false);
    expect(validateUploadFile({ name: 'a.pdf', size: 0 }, cap).valid).toBe(false);
    expect(validateUploadFile({ name: 'a.pdf', size: cap.max_file_bytes + 1 }, cap).valid).toBe(
      false,
    );
    expect(validateUploadFile({ name: 'dir/a.pdf', size: 100 }, cap).valid).toBe(false);
  });

  it('computes deterministic SHA-256 hex digest', async () => {
    const bytes = new TextEncoder().encode('hello');
    const hash = await sha256Hex(bytes);
    expect(hash).toBe('2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824');
  });
});
