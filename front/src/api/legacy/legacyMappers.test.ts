import { describe, expect, it } from 'vitest';
import {
  groupLegacyVersionsToDocuments,
  mapLegacyChunk,
  mapLegacyLocator,
  mapLegacyStatus,
  mapLegacyVersion,
} from './legacyMappers';
import type { LegacyVersion } from './legacyTypes';

describe('legacyMappers', () => {
  it('maps legacy statuses and keeps publish_state pending', () => {
    expect(mapLegacyStatus('queued')).toBe('queued');
    expect(mapLegacyStatus('processing')).toBe('processing');
    expect(mapLegacyStatus('prepared')).toBe('completed');
    expect(mapLegacyStatus('failed')).toBe('failed');

    const mapped = mapLegacyVersion({
      id: 'ver-1',
      document_id: 'doc-1',
      space_id: 'dev-space',
      version: 2,
      filename: 'guide.pdf',
      sha256: 'deadbeef',
      status: 'prepared',
      attempt: 1,
      created_at: '2026-11-28T01:00:00Z',
    });
    expect(mapped.number).toBe(2);
    expect(mapped.format).toBe('pdf');
    expect(mapped.publish_state).toBe('pending');
    expect(mapped.graph_status).toBe('disabled');
  });

  it('applies locator precedence page > sheet > line > heading > unknown', () => {
    expect(mapLegacyLocator({ page: 3, line: 10, heading: 'H1' })).toEqual({
      kind: 'pdf',
      page: 3,
      heading_path: ['H1'],
    });
    expect(mapLegacyLocator({ sheet: '员工', row: 8 })).toEqual({
      kind: 'sheet',
      sheet: '员工',
      row_start: 8,
    });
    expect(mapLegacyLocator({ line: 15, heading: '章节' })).toEqual({
      kind: 'text',
      line_start: 15,
      heading_path: ['章节'],
    });
    expect(mapLegacyLocator({ heading: '总则' })).toEqual({
      kind: 'docx',
      heading_path: ['总则'],
    });
    expect(mapLegacyLocator({})).toEqual({ kind: 'unknown' });
  });

  it('groups versions by document_id with latest version first and maps chunks', () => {
    const raw: LegacyVersion[] = [
      {
        id: 'v1',
        document_id: 'doc-a',
        space_id: 'dev-space',
        version: 1,
        filename: 'a_v1.docx',
        sha256: '111',
        status: 'prepared',
        attempt: 1,
        created_at: '2026-11-28T01:00:00Z',
      },
      {
        id: 'v2',
        document_id: 'doc-a',
        space_id: 'dev-space',
        version: 2,
        filename: 'a_v2.docx',
        sha256: '222',
        status: 'failed',
        attempt: 2,
        error: '解析超时',
        created_at: '2026-11-28T02:00:00Z',
      },
    ];
    const docs = groupLegacyVersionsToDocuments(raw, 'dev-library');
    expect(docs).toHaveLength(1);
    expect(docs[0]?.title).toBe('a_v2.docx');
    expect(docs[0]?.current_version).toBeNull();
    expect(docs[0]?.latest_version.number).toBe(2);
    expect(docs[0]?.latest_version.error?.message).toBe('解析超时');

    const chunk = mapLegacyChunk(
      { ordinal: 3, text: '报销规定', source: { heading: '差旅' } },
      'v1',
      'doc-a',
      '2026-11-28T01:00:00Z',
    );
    expect(chunk.id).toBe('v1:3');
    expect(chunk.editable).toBe(false);
    expect(chunk.index_sync).toEqual({ bm25: 'n/a', vector: 'n/a', graph: 'n/a' });
  });
});
