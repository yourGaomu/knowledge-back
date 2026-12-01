import { describe, expect, it } from 'vitest';
import type { DocumentSummary, VersionSummary } from '@/api/types';
import {
  documentNeedsPolling,
  isGraphTerminal,
  isProcessingTerminal,
  isPublishTerminal,
  versionUploadInFlight,
} from './status';

function makeVersion(overrides: Partial<VersionSummary> = {}): VersionSummary {
  return {
    id: 'v1',
    document_id: 'd1',
    number: 1,
    filename: 'doc.pdf',
    format: 'pdf',
    sha256: 'abc',
    size_bytes: 100,
    processing_status: 'completed',
    publish_state: 'published',
    graph_status: 'ready',
    attempt: 1,
    chunk_count: 5,
    created_by: null,
    created_at: '2026-11-28T00:00:00Z',
    ...overrides,
  };
}

function makeDoc(
  versionOverrides: Partial<VersionSummary> = {},
  docOverrides: Partial<DocumentSummary> = {},
): DocumentSummary {
  const v = makeVersion(versionOverrides);
  return {
    id: 'd1',
    kb_id: 'kb1',
    title: 'doc.pdf',
    source_type: 'upload',
    tags: [],
    current_version: v,
    latest_version: v,
    searchable: true,
    withdrawn: null,
    metadata_sync: 'synced',
    created_by: null,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...docOverrides,
  };
}

describe('status terminal checks', () => {
  it('checks individual status terminal states', () => {
    expect(isProcessingTerminal('completed')).toBe(true);
    expect(isProcessingTerminal('failed')).toBe(true);
    expect(isProcessingTerminal('processing')).toBe(false);
    expect(isPublishTerminal('pending', false)).toBe(false);
    expect(isPublishTerminal('pending', true)).toBe(true);
    expect(isGraphTerminal('running')).toBe(false);
    expect(isGraphTerminal('disabled')).toBe(true);
  });

  it('determines documentNeedsPolling across normal and hybrid modes', () => {
    expect(documentNeedsPolling(makeDoc())).toBe(false);
    expect(documentNeedsPolling(makeDoc({ processing_status: 'indexing' }))).toBe(true);
    expect(documentNeedsPolling(makeDoc({ publish_state: 'pending' }), false)).toBe(true);
    expect(
      documentNeedsPolling(makeDoc({ publish_state: 'pending', graph_status: 'disabled' }), true),
    ).toBe(false);
    expect(documentNeedsPolling(makeDoc({}, { metadata_sync: 'pending' }))).toBe(true);
  });

  it('stops polling a withdrawn document even if its replacement did not publish', () => {
    const doc = makeDoc({ number: 2, publish_state: 'pending' }, {
      withdrawn: { at: '2026-11-28T00:00:00Z', by: { id: 'u1', display_name: '管理员' }, reason: '撤回' },
    });
    expect(documentNeedsPolling(doc)).toBe(false);
    expect(documentNeedsPolling({ ...doc, restore_state: 'pending' })).toBe(true);
    expect(documentNeedsPolling({ ...doc, restore_state: 'blocked' })).toBe(false);
  });

  it('treats a replacement as in flight until it has failed or published', () => {
    expect(versionUploadInFlight(makeVersion({ number: 2, publish_state: 'pending' }))).toBe(true);
    expect(versionUploadInFlight(makeVersion({ number: 2, publish_state: 'published' }))).toBe(false);
    expect(versionUploadInFlight(makeVersion({ number: 2, processing_status: 'failed', publish_state: 'pending' }))).toBe(false);
  });
});
