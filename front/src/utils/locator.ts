import type { Locator } from '@/api/types';

function formatRange(prefix: string, start?: number, end?: number): string {
  if (start === undefined) return '';
  if (end !== undefined && end !== start) {
    return `${prefix} ${start}-${end}`;
  }
  return `${prefix} ${start}`;
}

export function formatLocator(locator: Locator, fallbackHeadingPath?: string[]): string {
  const headings =
    locator.heading_path && locator.heading_path.length > 0
      ? locator.heading_path
      : (fallbackHeadingPath ?? []);

  switch (locator.kind) {
    case 'pdf': {
      if (locator.page !== undefined) {
        return `第 ${locator.page} 页`;
      }
      return '未定位';
    }
    case 'sheet': {
      if (!locator.sheet) return '未定位';
      const rows = formatRange('第', locator.row_start, locator.row_end);
      return rows ? `工作表 ${locator.sheet} ${rows} 行` : `工作表 ${locator.sheet}`;
    }
    case 'slide': {
      if (locator.slide !== undefined) {
        return `第 ${locator.slide} 页幻灯片`;
      }
      return '未定位';
    }
    case 'docx': {
      const headingLabel = headings.slice(-2).join(' / ');
      if (headingLabel && locator.paragraph !== undefined) {
        return `${headingLabel} · 第 ${locator.paragraph} 段`;
      }
      if (headingLabel) return headingLabel;
      if (locator.paragraph !== undefined) return `第 ${locator.paragraph} 段`;
      return '未定位';
    }
    case 'text':
    case 'html': {
      if (headings.length > 0) {
        const headingLabel = headings.slice(-2).join(' / ');
        if (locator.line_start !== undefined) {
          return `${headingLabel} · ${formatRange('第', locator.line_start, locator.line_end)} 行`;
        }
        return headingLabel;
      }
      if (locator.line_start !== undefined) {
        return `${formatRange('第', locator.line_start, locator.line_end)} 行`;
      }
      return '未定位';
    }
    case 'unknown':
    default:
      return '未定位';
  }
}
