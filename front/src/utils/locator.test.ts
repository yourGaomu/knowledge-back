import { describe, expect, it } from 'vitest';
import { formatLocator } from './locator';

describe('formatLocator', () => {
  it('formats pdf, sheet, slide, docx, text, and unknown without fabricating pages', () => {
    expect(formatLocator({ kind: 'pdf', page: 5 })).toBe('第 5 页');
    expect(formatLocator({ kind: 'sheet', sheet: '费用明细', row_start: 12, row_end: 18 })).toBe(
      '工作表 费用明细 第 12-18 行',
    );
    expect(formatLocator({ kind: 'sheet', sheet: 'Sheet1', row_start: 3 })).toBe(
      '工作表 Sheet1 第 3 行',
    );
    expect(formatLocator({ kind: 'slide', slide: 4 })).toBe('第 4 页幻灯片');
    expect(
      formatLocator({
        kind: 'docx',
        heading_path: ['总则', '第一章', '报销标准'],
        paragraph: 7,
      }),
    ).toBe('第一章 / 报销标准 · 第 7 段');
    expect(formatLocator({ kind: 'text', line_start: 10, line_end: 25 })).toBe('第 10-25 行');
    expect(formatLocator({ kind: 'unknown' })).toBe('未定位');
  });
});
