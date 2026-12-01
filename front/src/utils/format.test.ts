import { describe, expect, it } from 'vitest';
import {
  formatBytes,
  formatDurationMs,
  formatDurationSeconds,
  formatNumber,
  formatPercent,
} from './format';

describe('format utils', () => {
  it('formats bytes in 1024 base', () => {
    expect(formatBytes(null)).toBe('-');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(16 * 1024 * 1024)).toBe('16.0 MB');
  });

  it('formats numbers, durations, and percentages', () => {
    expect(formatNumber(12345)).toBe('12,345');
    expect(formatNumber(undefined)).toBe('-');
    expect(formatDurationMs(850)).toBe('850 ms');
    expect(formatDurationMs(1420)).toBe('1.4 s');
    expect(formatDurationSeconds(123)).toBe('2 分 03 秒');
    expect(formatPercent(0.9524)).toBe('95.2%');
  });
});
