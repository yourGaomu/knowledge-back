import { http, HttpResponse } from 'msw';
import type {
  Attempt,
  Chunk,
  ChunkRevision,
  DisableReason,
  DocumentCreateMeta,
  DocumentDetail,
  DocumentPatch,
  FileFormat,
  VersionSummary,
} from '@/api/types';
import { inferFormatFromFilename } from '@/api/legacy/legacyMappers';
import { sha256Hex } from '@/utils/file';
import { versionUploadInFlight } from '@/utils/status';
import { saveMockDb, type MockDatabase } from '../db';
import { shouldTriggerMockChaos } from '../simulate';
import {
  errJson,
  genId,
  loadDb,
  okJson,
  paginate,
  parseUploadMultipart,
  readJsonBody,
  requireKbAccess,
} from './helpers';

export function makeInitialAttempt(versionId: string, number: number, filename: string, trigger: Attempt['trigger'], user: { id: string; display_name: string }): Attempt {
  const isHeavy = /ocr|\.pdf$|\.xls$|\.doc$|\.ppt$/i.test(filename);
  return {
    id: genId('att'),
    version_id: versionId,
    number,
    status: 'queued',
    trigger,
    queue: isHeavy ? 'heavy' : 'light',
    triggered_by: user,
    started_at: new Date().toISOString(),
    stale: false,
    stages: [
      { name: 'store', status: 'pending' },
      { name: 'parse', status: 'pending' },
      ...(isHeavy ? [{ name: 'ocr' as const, status: 'pending' as const }] : []),
      { name: 'chunk', status: 'pending' },
      { name: 'embed', status: 'pending' },
      { name: 'index_bm25', status: 'pending' },
      { name: 'index_vector', status: 'pending' },
      { name: 'publish', status: 'pending' },
      { name: 'graph_extract', status: 'pending' },
    ],
  };
}

export function registerMockReparse(db: MockDatabase, doc: DocumentDetail, base: VersionSummary, actor: NonNullable<VersionSummary['created_by']>): VersionSummary {
  const id = genId('ver');
  const now = new Date().toISOString();
  const version: VersionSummary = {
    ...base, id, number: doc.latest_version.number + 1, processing_status: 'queued', publish_state: 'pending',
    attempt: 1, current_stage: 'parse', manual_changes: null, chunk_count: null, error: null,
    published_at: null, created_by: actor, created_at: now,
  };
  db.versions[doc.id] = [version, ...(db.versions[doc.id] ?? [])];
  doc.latest_version = version;
  doc.updated_at = now;
  db.attempts[id] = [makeInitialAttempt(id, 1, version.filename, 'reparse', actor)];
  db.simMeta[`ver:${id}`] = { sim_started_at: Date.now(), kind: 'ingest' };
  return version;
}

function scopedMockChunk(db: MockDatabase, kbId: string, id: string) {
  for (const doc of db.documents) {
    if (doc.kb_id !== kbId) continue;
    for (const version of db.versions[doc.id] ?? []) {
      const list = db.chunks[version.id] ?? [];
      const index = list.findIndex((chunk) => chunk.id === id);
      if (index < 0) continue;
      const chunk = list[index]!;
      const editable = !doc.withdrawn && version.processing_status === 'completed' &&
        (doc.current_version?.id === version.id
          ? doc.latest_version.id === version.id || ['failed', 'cancelled'].includes(doc.latest_version.processing_status) || doc.latest_version.publish_state === 'superseded'
          : doc.latest_version.id === version.id && version.publish_state === 'pending');
      return { chunk, doc, version, list, index, editable };
    }
  }
}

function recordMockChunkChange(db: MockDatabase, chunk: Chunk, version: VersionSummary, kind: ChunkRevision['kind'], actor: NonNullable<Chunk['updated_by']>, reason?: string, text?: string) {
  const original = { revision: 1, kind: 'original' as const, by: null, at: version.created_at, text: chunk.text };
  const history = db.chunkRevisions[chunk.id];
  chunk.revision += 1;
  chunk.updated_at = new Date().toISOString();
  chunk.updated_by = actor;
  chunk.index_sync = { bm25: 'pending', vector: 'pending', graph: 'pending' };
  db.chunkRevisions[chunk.id] = [{ revision: chunk.revision, kind, text, reason, by: actor, at: chunk.updated_at }, ...(history?.length ? history : [original])];
  db.simMeta[`chunk:${chunk.id}`] = { sim_started_at: Date.now(), kind: 'chunk' };
}

function refreshMockManualCounts(db: MockDatabase, doc: DocumentDetail, version: VersionSummary) {
  const list = db.chunks[version.id] ?? [];
  version.manual_changes = { edited_chunks: list.filter((c) => c.edited).length, disabled_chunks: list.filter((c) => c.status === 'disabled').length };
  for (const summary of [doc.current_version, doc.latest_version]) {
    if (summary?.id === version.id) summary.manual_changes = version.manual_changes;
  }
}

export const documentHandlers = [
  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'doc.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const procStatuses = url.searchParams.getAll('processing_status');
    const pubStates = url.searchParams.getAll('publish_state');
    const graphStatuses = url.searchParams.getAll('graph_status');
    const sourceTypes = url.searchParams.getAll('source_type');
    const formats = url.searchParams.getAll('format');
    const tags = url.searchParams.getAll('tags');
    const withdrawnParam = url.searchParams.get('withdrawn');
    const sort = url.searchParams.get('sort') ?? 'updated_at:desc';

    let items = db.documents.filter((d) => d.kb_id === kbId);
    if (q) {
      items = items.filter(
        (d) =>
          d.title.toLowerCase().includes(q) ||
          d.latest_version.filename.toLowerCase().includes(q),
      );
    }
    if (procStatuses.length > 0) {
      items = items.filter((d) => procStatuses.includes(d.latest_version.processing_status));
    }
    if (pubStates.length > 0) {
      items = items.filter((d) => pubStates.includes(d.latest_version.publish_state));
    }
    if (graphStatuses.length > 0) {
      items = items.filter((d) => graphStatuses.includes(d.latest_version.graph_status));
    }
    if (sourceTypes.length > 0) {
      items = items.filter((d) => sourceTypes.includes(d.source_type));
    }
    if (formats.length > 0) {
      items = items.filter((d) => d.latest_version.format && formats.includes(d.latest_version.format));
    }
    if (tags.length > 0) {
      items = items.filter((d) => tags.some((tag) => d.tags.includes(tag)));
    }
    if (withdrawnParam === 'true') {
      items = items.filter((d) => d.withdrawn !== null);
    }

    items = [...items].sort((a, b) => {
      if (sort === 'title:asc') return a.title.localeCompare(b.title);
      if (sort === 'size_bytes:desc') {
        return (b.latest_version.size_bytes ?? 0) - (a.latest_version.size_bytes ?? 0);
      }
      return b.updated_at.localeCompare(a.updated_at);
    });

    return okJson(paginate(items, url));
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'doc.create');
    if (guard instanceof Response) return guard;
    if (shouldTriggerMockChaos()) {
      return errJson(429, 'upload_slots_busy', undefined, undefined, { 'Retry-After': '1' });
    }
    const kb = guard.kb;
    if (kb.status === 'archived') return errJson(409, 'kb_archived');

    const parsed = await parseUploadMultipart(request);
    if (!parsed) {
      return errJson(422, 'validation_failed', '缺少上传文件');
    }
    const meta = parsed.metaRaw
      ? (JSON.parse(parsed.metaRaw) as DocumentCreateMeta)
      : undefined;
    const batchId = parsed.batchId;
    if (batchId) {
      const batch = db.batches.find((b) => b.id === batchId && b.kb_id === kbId);
      if (!batch) return errJson(404, 'not_found');
      if (batch.created_by.id !== guard.userId || batch.type !== 'upload') return errJson(403, 'forbidden');
      if (batch.status !== 'open' || (db.batchItems[batchId]?.length ?? 0) >= batch.counts.total) {
        return errJson(409, 'batch_state_conflict');
      }
    }

    const sha = await sha256Hex(parsed.bytes);
    const duplicateDoc = db.documents.find((d) => {
      if (d.kb_id !== kbId || d.withdrawn) return false;
      const vers = db.versions[d.id] ?? [];
      return vers.some(
        (v) =>
          v.sha256 === sha &&
          (['queued', 'processing', 'indexing'].includes(v.processing_status) ||
            v.publish_state === 'published'),
      );
    });
    if (duplicateDoc) {
      if (batchId && db.batchItems[batchId]) {
        db.batchItems[batchId]!.push({
          id: genId('bi'),
          batch_id: batchId,
          filename: parsed.filename,
          document_id: duplicateDoc.id,
          status: 'skipped_duplicate',
          updated_at: new Date().toISOString(),
        });
        saveMockDb(db);
      }
      return errJson(409, 'duplicate_document', '知识库中已存在相同文件', {
        details: { existing_document_id: duplicateDoc.id },
      });
    }

    const now = new Date().toISOString();
    const docId = genId('doc');
    const verId = genId('ver');
    const actor = { id: guard.userId, display_name: guard.me.user.display_name };
    const format = inferFormatFromFilename(parsed.filename);
    const version: VersionSummary = {
      id: verId,
      document_id: docId,
      number: 1,
      filename: parsed.filename,
      format,
      sha256: sha,
      size_bytes: parsed.size,
      processing_status: 'queued',
      publish_state: 'pending',
      graph_status: kb.channels.graph ? 'pending' : 'disabled',
      attempt: 1,
      current_stage: 'store',
      chunk_count: null,
      created_by: actor,
      created_at: now,
    };
    const doc: DocumentDetail = {
      id: docId,
      kb_id: kbId,
      title: meta?.title?.trim() || parsed.filename,
      source_type: 'upload',
      source_url: null,
      tags: meta?.tags ?? [],
      current_version: null,
      latest_version: version,
      searchable: false,
      withdrawn: null,
      metadata_sync: 'synced',
      builtin: meta?.builtin ?? {},
      metadata: meta?.metadata ?? {},
      metadata_version: 1,
      created_by: actor,
      created_at: now,
      updated_at: now,
    };
    db.documents.unshift(doc);
    db.versions[docId] = [version];
    db.attempts[verId] = [makeInitialAttempt(verId, 1, parsed.filename, 'upload', actor)];
    db.simMeta[`ver:${verId}`] = {
      sim_started_at: Date.now(),
      kind: 'ingest',
      has_ocr: parsed.filename.toLowerCase().includes('ocr'),
      should_fail: parsed.filename.toLowerCase().includes('fail'),
    };
    if (batchId && db.batchItems[batchId]) {
      db.batchItems[batchId]!.push({
        id: genId('bi'),
        batch_id: batchId,
        filename: parsed.filename,
        document_id: docId,
        version_id: verId,
        attempt_id: db.attempts[verId]?.[0]?.id,
        status: 'queued',
        updated_at: now,
      });
    }
    saveMockDb(db);
    return okJson({ document: doc, version }, 202);
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/text', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'doc.create');
    if (guard instanceof Response) return guard;
    const kb = guard.kb;
    if (kb.status === 'archived') return errJson(409, 'kb_archived');

    const body = await readJsonBody<{
      title: string;
      format: 'markdown' | 'text';
      content: string;
      meta?: DocumentCreateMeta;
    }>(request);

    const now = new Date().toISOString();
    const docId = genId('doc');
    const verId = genId('ver');
    const actor = { id: guard.userId, display_name: guard.me.user.display_name };
    const ext: FileFormat = body.format === 'markdown' ? 'md' : 'txt';
    const sha = await sha256Hex(new TextEncoder().encode(body.content));
    const version: VersionSummary = {
      id: verId,
      document_id: docId,
      number: 1,
      filename: `${body.title}.${ext}`,
      format: ext,
      sha256: sha,
      size_bytes: body.content.length,
      processing_status: 'queued',
      publish_state: 'pending',
      graph_status: kb.channels.graph ? 'pending' : 'disabled',
      attempt: 1,
      current_stage: 'store',
      chunk_count: null,
      created_by: actor,
      created_at: now,
    };
    const doc: DocumentDetail = {
      id: docId,
      kb_id: kbId,
      title: body.title,
      source_type: 'text',
      source_url: null,
      tags: body.meta?.tags ?? [],
      current_version: null,
      latest_version: version,
      searchable: false,
      withdrawn: null,
      metadata_sync: 'synced',
      builtin: body.meta?.builtin ?? {},
      metadata: body.meta?.metadata ?? {},
      metadata_version: 1,
      created_by: actor,
      created_at: now,
      updated_at: now,
    };
    db.documents.unshift(doc);
    db.versions[docId] = [version];
    db.attempts[verId] = [makeInitialAttempt(verId, 1, version.filename, 'upload', actor)];
    db.simMeta[`ver:${verId}`] = { sim_started_at: Date.now(), kind: 'ingest' };
    saveMockDb(db);
    return okJson({ document: doc, version }, 202);
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/url', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'doc.create');
    if (guard instanceof Response) return guard;
    const kb = guard.kb;

    const body = await readJsonBody<{ url: string; title?: string; meta?: DocumentCreateMeta }>(request);
    const source = URL.canParse(body.url) ? new URL(body.url) : null;
    if (!source || !['http:', 'https:'].includes(source.protocol) || source.port || source.username || source.password ||
      /^(?:localhost|127\.|169\.254\.|10\.|192\.168\.|\[::1\])/i.test(source.hostname)) {
      return errJson(422, 'url_blocked', undefined, {
        field_errors: { url: '禁止导入本机、内网或链路本地地址' },
      });
    }

    const now = new Date().toISOString();
    const docId = genId('doc');
    const verId = genId('ver');
    const actor = { id: guard.userId, display_name: guard.me.user.display_name };
    // 1. Mock 使用与正式环境相同的来源字段，且不保存查询参数。
    const displayUrl = source.origin + source.pathname;
    const guessed = source.pathname.split('/').pop() || '';
    const isDirect = /\.(?:pdf|docx|xlsx|md|txt)$/i.test(guessed);
    const filename = isDirect ? guessed : 'webpage.md';
    const title = body.title?.trim() || (isDirect ? filename : displayUrl);
    const version: VersionSummary = {
      id: verId,
      document_id: docId,
      number: 1,
      filename,
      format: inferFormatFromFilename(filename),
      sha256: await sha256Hex(new TextEncoder().encode(body.url)),
      size_bytes: 18_400,
      processing_status: 'queued',
      publish_state: 'pending',
      graph_status: kb.channels.graph ? 'pending' : 'disabled',
      attempt: 1,
      current_stage: 'parse',
      chunk_count: null,
      created_by: actor,
      created_at: now,
    };
    const doc: DocumentDetail = {
      id: docId,
      kb_id: kbId,
      title,
      source_type: 'url',
      source_url: displayUrl,
      tags: body.meta?.tags ?? [],
      current_version: null,
      latest_version: version,
      searchable: false,
      withdrawn: null,
      metadata_sync: 'synced',
      builtin: body.meta?.builtin ?? {},
      metadata: body.meta?.metadata ?? {},
      metadata_version: 1,
      created_by: actor,
      created_at: now,
      updated_at: now,
    };
    db.documents.unshift(doc);
    db.versions[docId] = [version];
    db.attempts[verId] = [makeInitialAttempt(verId, 1, filename, 'upload', actor)];
    db.simMeta[`ver:${verId}`] = { sim_started_at: Date.now(), kind: 'ingest' };
    saveMockDb(db);
    return okJson({ document: doc, version }, 202);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const doc = db.documents.find(
      (d) => d.kb_id === String(params.kbId) && d.id === String(params.docId),
    );
    return doc ? okJson(doc) : errJson(404, 'not_found');
  }),

  http.patch(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId',
    async ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.edit_metadata');
      if (guard instanceof Response) return guard;
      const doc = db.documents.find(
        (d) => d.kb_id === String(params.kbId) && d.id === String(params.docId),
      );
      if (!doc) return errJson(404, 'not_found');
      const body = await readJsonBody<DocumentPatch>(request);
      if (body.expected_metadata_version !== doc.metadata_version) {
        return errJson(409, 'stale_metadata_version');
      }
      if (body.title !== undefined) doc.title = body.title;
      if (body.tags !== undefined) doc.tags = body.tags;
      if (body.builtin !== undefined) doc.builtin = body.builtin;
      if (body.metadata !== undefined) doc.metadata = body.metadata;
      doc.metadata_version += 1;
      doc.metadata_sync = 'pending';
      doc.updated_at = new Date().toISOString();
      db.simMeta[`meta:${doc.id}`] = { sim_started_at: Date.now(), kind: 'metadata' };
      saveMockDb(db);
      return okJson(doc);
    },
  ),

  http.delete('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.delete');
    if (guard instanceof Response) return guard;
    const docId = String(params.docId);
    const doc = db.documents.find((d) => d.kb_id === String(params.kbId) && d.id === docId);
    if (!doc) return errJson(404, 'not_found');
    db.documents = db.documents.filter((d) => d.id !== docId);
    saveMockDb(db);
    return okJson(doc, 202);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/versions', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    return okJson(db.versions[String(params.docId)] ?? []);
  }),

  http.post(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/versions',
    async ({ params, request }) => {
      const db = loadDb();
      const spaceId = String(params.spaceId);
      const guard = requireKbAccess(db, spaceId, String(params.kbId), 'doc.new_version');
      if (guard instanceof Response) return guard;
      const docId = String(params.docId);
      const doc = db.documents.find((d) => d.kb_id === String(params.kbId) && d.id === docId);
      if (!doc) return errJson(404, 'not_found');

      const parsed = await parseUploadMultipart(request);
      if (!parsed) {
        return errJson(422, 'validation_failed', '缺少文件');
      }
      const ack = parsed.acknowledgeManualChanges;
      const curMc = doc.current_version?.manual_changes;
      if (curMc && curMc.edited_chunks + curMc.disabled_chunks > 0 && !ack) {
        return errJson(409, 'manual_changes_unacknowledged');
      }

      const vers = db.versions[docId] ?? [];
      const nextNum = (vers[0]?.number ?? 0) + 1;
      const verId = genId('ver');
      const now = new Date().toISOString();
      const actor = { id: guard.userId, display_name: guard.me.user.display_name };
      const version: VersionSummary = {
        id: verId,
        document_id: docId,
        number: nextNum,
        filename: parsed.filename,
        format: inferFormatFromFilename(parsed.filename),
        sha256: await sha256Hex(parsed.bytes),
        size_bytes: parsed.size,
        processing_status: 'queued',
        publish_state: 'pending',
        graph_status: 'pending',
        attempt: 1,
        current_stage: 'store',
        chunk_count: null,
        created_by: actor,
        created_at: now,
      };
      vers.unshift(version);
      db.versions[docId] = vers;
      doc.latest_version = version;
      doc.updated_at = now;
      db.attempts[verId] = [makeInitialAttempt(verId, 1, parsed.filename, 'new_version', actor)];
      db.simMeta[`ver:${verId}`] = { sim_started_at: Date.now(), kind: 'ingest' };
      saveMockDb(db);
      return okJson(version, 202);
    },
  ),

  http.post(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/reparse',
    async ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.reparse');
      if (guard instanceof Response) return guard;
      const docId = String(params.docId);
      const doc = db.documents.find((d) => d.kb_id === String(params.kbId) && d.id === docId);
      if (!doc) return errJson(404, 'not_found');
      if (!doc.current_version || doc.withdrawn || versionUploadInFlight(doc.latest_version)) return errJson(409, 'version_state_conflict');
      const body = await readJsonBody<{ acknowledge_manual_changes: boolean }>(request);
      const curMc = doc.current_version?.manual_changes;
      if (curMc && curMc.edited_chunks + curMc.disabled_chunks > 0 && !body.acknowledge_manual_changes) {
        return errJson(409, 'manual_changes_unacknowledged');
      }
      const actor = { id: guard.userId, display_name: guard.me.user.display_name };
      const version = registerMockReparse(db, doc, doc.current_version, actor);
      saveMockDb(db);
      return okJson(version, 202);
    },
  ),

  http.post(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/withdraw',
    async ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.withdraw');
      if (guard instanceof Response) return guard;
      const doc = db.documents.find(
        (d) => d.kb_id === String(params.kbId) && d.id === String(params.docId),
      );
      if (!doc) return errJson(404, 'not_found');
      const body = await readJsonBody<{ reason: string }>(request);
      if (!doc.current_version) return errJson(409, 'version_state_conflict');
      if (doc.withdrawn && doc.restore_state !== 'pending') return okJson(doc);
      doc.withdrawn = {
        at: new Date().toISOString(),
        by: { id: guard.userId, display_name: guard.me.user.display_name },
        reason: body.reason,
      };
      delete doc.restore_state;
      delete db.simMeta[`restore:${doc.id}`];
      if (doc.current_version) doc.current_version.publish_state = 'withdrawn';
      for (const version of db.versions[doc.id] ?? []) {
        delete db.simMeta[`ver:${version.id}`];
        if (version.id !== doc.current_version.id && ['queued', 'processing', 'indexing'].includes(version.processing_status)) {
          version.processing_status = 'cancelled';
          const a = db.attempts[version.id]?.[0];
          if (a) { a.status = 'cancelled'; a.finished_at = new Date().toISOString(); }
        }
      }
      doc.searchable = false;
      saveMockDb(db);
      return okJson(doc);
    },
  ),

  http.post(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/restore',
    ({ params }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.restore');
      if (guard instanceof Response) return guard;
      const doc = db.documents.find(
        (d) => d.kb_id === String(params.kbId) && d.id === String(params.docId),
      );
      if (!doc) return errJson(404, 'not_found');
      if (!doc.withdrawn || !doc.current_version) return errJson(409, 'version_state_conflict');
      if (doc.restore_state === 'pending') return okJson(doc, 202);
      doc.restore_state = 'pending';
      db.simMeta[`restore:${doc.id}`] = { sim_started_at: Date.now(), kind: 'restore' };
      saveMockDb(db);
      return okJson(doc, 202);
    },
  ),

  http.get(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/manual-changes',
    ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
      if (guard instanceof Response) return guard;
      const doc = db.documents.find(
        (d) => d.kb_id === String(params.kbId) && d.id === String(params.docId),
      );
      if (!doc) return errJson(404, 'not_found');
      const requestedVerId = new URL(request.url).searchParams.get('version_id');
      const targetVer = requestedVerId ? (db.versions[doc.id] ?? []).find((v) => v.id === requestedVerId) : doc.current_version ?? doc.latest_version;
      if (!targetVer) return errJson(404, 'not_found');
      const verChunks = db.chunks[targetVer.id] ?? [];
      const items = verChunks
        .filter((c) => c.edited || c.status === 'disabled')
        .map((c) => ({
          chunk_id: c.id,
          ordinal: c.ordinal,
          kind: (c.status === 'disabled' ? 'disabled' : 'edited') as 'edited' | 'disabled',
          heading_path: c.heading_path,
          excerpt: c.text.slice(0, 120),
          revision: c.revision,
          reason: c.disabled?.reason ?? '人工校正',
          by: c.updated_by ?? { id: 'user-editor', display_name: '李编辑' },
          at: c.updated_at,
        }));
      return okJson({
        version_id: targetVer.id,
        version_number: targetVer.number,
        items,
      });
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/documents/:docId/graph', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const kbId = String(params.kbId);
    const doc = db.documents.find((d) => d.kb_id === kbId && d.id === String(params.docId));
    if (!doc) return errJson(404, 'not_found');
    const ents = (db.entities[kbId] ?? []).slice(0, 6).map((e) => ({
      ...e,
      evidence_in_document: 2,
    }));
    return okJson({
      version_id: doc.current_version?.id ?? doc.latest_version.id,
      graph_status: doc.latest_version.graph_status,
      entities: ents,
      relations_count: ents.length * 2,
    });
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    for (const list of Object.values(db.versions)) {
      const found = list.find((v) => v.id === vid);
      if (found) return okJson(found);
    }
    return errJson(404, 'not_found');
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/attempts', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    return okJson(db.attempts[String(params.versionId)] ?? []);
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/retry', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.retry');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    for (const list of Object.values(db.versions)) {
      const ver = list.find((v) => v.id === vid);
      if (ver) {
        if (ver.processing_status !== 'failed') return errJson(409, 'version_state_conflict');
        ver.processing_status = 'queued';
        ver.attempt += 1;
        ver.error = null;
        const actor = { id: guard.userId, display_name: guard.me.user.display_name };
        const att = makeInitialAttempt(vid, ver.attempt, ver.filename, 'retry', actor);
        const existing = db.attempts[vid] ?? [];
        for (const old of existing) old.stale = true;
        db.attempts[vid] = [att, ...existing];
        db.simMeta[`ver:${vid}`] = { sim_started_at: Date.now(), kind: 'ingest' };
        saveMockDb(db);
        return okJson(ver, 202);
      }
    }
    return errJson(404, 'not_found');
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/cancel', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.cancel');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    for (const list of Object.values(db.versions)) {
      const ver = list.find((v) => v.id === vid);
      if (ver) {
        ver.processing_status = 'cancelled';
        saveMockDb(db);
        return okJson(ver, 202);
      }
    }
    return errJson(404, 'not_found');
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/graph/retry', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.retry');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    for (const list of Object.values(db.versions)) {
      const ver = list.find((v) => v.id === vid);
      if (ver) {
        ver.graph_status = 'ready';
        saveMockDb(db);
        return okJson(ver, 202);
      }
    }
    return errJson(404, 'not_found');
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/chunks', ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const status = url.searchParams.get('status');
    const edited = url.searchParams.get('edited');

    let items = db.chunks[vid] ?? [];
    if (q) items = items.filter((c) => c.text.toLowerCase().includes(q));
    if (status === 'enabled' || status === 'disabled') {
      items = items.filter((c) => c.status === status);
    }
    if (edited === 'true') items = items.filter((c) => c.edited);
    return okJson(paginate(items, url));
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/ir', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const vid = String(params.versionId);
    const ir = db.irs[vid] ?? {
      version_id: vid,
      format: 'md',
      location_precision: 'line',
      next_from: null,
      blocks: [
        { ordinal: 1, type: 'heading', level: 1, text: '文档预览', path: ['文档预览'] },
        { ordinal: 2, type: 'paragraph', text: '该版本已完成结构化解析，暂无更多片段。' },
      ],
    };
    return okJson(ir);
  }),

  http.get(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/preview-pages/:page',
    ({ params }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
      if (guard instanceof Response) return guard;
      const vid = String(params.versionId);
      const pageNum = Math.max(1, Number(params.page) || 1);
      let ver: VersionSummary | undefined;
      for (const list of Object.values(db.versions)) {
        const found = list.find((v) => v.id === vid);
        if (found) {
          ver = found;
          break;
        }
      }
      if (!ver) return errJson(404, 'not_found');
      const title = (ver.filename || 'Document').replace(/[<>&"']/g, '');
      const svg = `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" width="720" height="920" viewBox="0 0 720 920">
  <rect width="720" height="920" fill="#fefefe" stroke="#1e1e1e" stroke-width="2"/>
  <rect x="0" y="0" width="720" height="44" fill="#1e1e1e"/>
  <text x="24" y="28" fill="#fefefe" font-family="monospace" font-size="13">DERIVED PREVIEW · PAGE ${pageNum} · ${guard.kb.name.replace(/[<>&"']/g, '')}</text>
  <text x="696" y="28" fill="#f386a1" font-family="monospace" font-size="12" text-anchor="end">PREVIEW ONLY (NO ORIGINAL STREAM)</text>
  <text x="48" y="96" fill="#1e1e1e" font-family="sans-serif" font-size="22" font-weight="700">${title} (v${ver.number})</text>
  <line x1="48" y1="116" x2="672" y2="116" stroke="#1e1e1e" stroke-width="1"/>
  <rect x="48" y="148" width="624" height="110" fill="rgba(243,134,161,0.16)" stroke="#d45bb6" stroke-width="2" stroke-dasharray="6 4"/>
  <text x="64" y="178" fill="#1e1e1e" font-family="sans-serif" font-size="14" font-weight="600">第 ${pageNum} 页派生图像预览（受控预览端点）</text>
  <text x="64" y="206" fill="#3a3a3a" font-family="sans-serif" font-size="13">系统通过服务端派生页面图像输出预览内容，不暴露原始二进制文件流，</text>
  <text x="64" y="228" fill="#3a3a3a" font-family="sans-serif" font-size="13">因此未获原件下载授权的 Viewer 亦可安全核对页码与高亮边界框。</text>
  <rect x="48" y="292" width="624" height="16" fill="#ececec"/>
  <rect x="48" y="324" width="560" height="16" fill="#ececec"/>
  <rect x="48" y="356" width="600" height="16" fill="#ececec"/>
  <rect x="48" y="408" width="624" height="140" fill="#fafafa" stroke="#d9d9d9"/>
  <text x="64" y="440" fill="#5a5a5a" font-family="monospace" font-size="12">version_id: ${vid} | page: ${pageNum}</text>
  <text x="64" y="468" fill="#5a5a5a" font-family="monospace" font-size="12">download_authorized: ${String(guard.access.can_download)}</text>
</svg>`;
      return new HttpResponse(svg, {
        status: 200,
        headers: {
          'Content-Type': 'image/svg+xml; charset=utf-8',
          'Cache-Control': 'no-store',
        },
      });
    },
  ),

  http.get(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/versions/:versionId/original',
    ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view', {
        requireDownload: true,
      });
      if (guard instanceof Response) return guard;
      const vid = String(params.versionId);
      let ver: VersionSummary | undefined;
      for (const list of Object.values(db.versions)) {
        const found = list.find((v) => v.id === vid);
        if (found) {
          ver = found;
          break;
        }
      }
      if (!ver) return errJson(404, 'not_found');
      const disp = new URL(request.url).searchParams.get('disposition') === 'inline' ? 'inline' : 'attachment';
      const content = `Mock Original Stream for ${ver.filename} (version ${ver.number})`;
      return new HttpResponse(content, {
        status: 200,
        headers: {
          'Content-Type': 'application/octet-stream',
          'Content-Disposition': `${disp}; filename="${encodeURIComponent(ver.filename)}"`,
        },
      });
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const found = scopedMockChunk(db, String(params.kbId), String(params.chunkId));
    return found ? okJson({ ...found.chunk, editable: found.editable && guard.kb.status !== 'archived' }) : errJson(404, 'not_found');
  }),

  http.patch('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId', async ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'chunk.edit');
    if (guard instanceof Response) return guard;
    const cid = String(params.chunkId);
    const body = await readJsonBody<{ text: string; reason?: string; expected_revision: number }>(request);
    const found = scopedMockChunk(db, String(params.kbId), cid);
    if (found) {
      const { chunk, doc, version } = found;
      if (!found.editable || guard.kb.status === 'archived') return errJson(422, 'read_only_version');
      if (body.expected_revision !== chunk.revision) return errJson(409, 'stale_chunk_revision');
      if (!body.text?.trim() || Array.from(body.text).length > 4000) return errJson(422, 'validation_failed');
      if (body.text === chunk.text) return okJson(chunk);
      recordMockChunkChange(db, chunk, version, 'edit', { id: guard.userId, display_name: guard.me.user.display_name }, body.reason, body.text);
      chunk.text = body.text;
      chunk.char_count = Array.from(body.text).length;
      chunk.edited = true;
      refreshMockManualCounts(db, doc, version);
      saveMockDb(db);
      return okJson({ ...chunk, editable: found.editable });
    }
    return errJson(404, 'not_found');
  }),

  http.post(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId/disable',
    async ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'chunk.toggle');
      if (guard instanceof Response) return guard;
      const cid = String(params.chunkId);
      const body = await readJsonBody<{ reason_code: DisableReason; reason?: string }>(request);
      const found = scopedMockChunk(db, String(params.kbId), cid);
      if (found) {
        const { chunk, doc, version } = found;
        if (!found.editable || guard.kb.status === 'archived') return errJson(422, 'read_only_version');
        if (!['header_footer', 'disclaimer', 'ocr_noise', 'duplicate', 'other'].includes(body.reason_code)) return errJson(422, 'validation_failed');
        if (chunk.disabled?.reason_code === body.reason_code && chunk.disabled?.reason === body.reason) return okJson(chunk);
        const now = new Date().toISOString();
        const actor = { id: guard.userId, display_name: guard.me.user.display_name };
        recordMockChunkChange(db, chunk, version, 'disable', actor, body.reason);
        chunk.status = 'disabled';
        chunk.disabled = { reason_code: body.reason_code, reason: body.reason, by: actor, at: now };
        refreshMockManualCounts(db, doc, version);
        saveMockDb(db);
        return okJson({ ...chunk, editable: found.editable });
      }
      return errJson(404, 'not_found');
    },
  ),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId/enable', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'chunk.toggle');
    if (guard instanceof Response) return guard;
    const cid = String(params.chunkId);
    const found = scopedMockChunk(db, String(params.kbId), cid);
    if (found) {
      const { chunk, doc, version } = found;
      if (!found.editable || guard.kb.status === 'archived') return errJson(422, 'read_only_version');
      if (chunk.status === 'enabled') return okJson(chunk);
      recordMockChunkChange(db, chunk, version, 'enable', { id: guard.userId, display_name: guard.me.user.display_name });
      chunk.status = 'enabled';
      chunk.disabled = null;
      refreshMockManualCounts(db, doc, version);
      saveMockDb(db);
      return okJson({ ...chunk, editable: found.editable });
    }
    return errJson(404, 'not_found');
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId/revisions', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const found = scopedMockChunk(db, String(params.kbId), String(params.chunkId));
    if (!found) return errJson(404, 'not_found');
    return okJson(db.chunkRevisions[found.chunk.id] ?? [{ revision: 1, kind: 'original', by: null, at: found.version.created_at, text: found.chunk.text }]);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/chunks/:chunkId/context', ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'doc.view');
    if (guard instanceof Response) return guard;
    const cid = String(params.chunkId);
    const url = new URL(request.url);
    const beforeCount = Math.min(5, Math.max(1, Number(url.searchParams.get('before') ?? '2') || 2));
    const afterCount = Math.min(5, Math.max(1, Number(url.searchParams.get('after') ?? '2') || 2));
    const found = scopedMockChunk(db, String(params.kbId), cid);
    if (found) {
      const { chunk: target, doc, list, index: idx } = found;
      if (doc.withdrawn || doc.current_version?.id !== target.version_id || target.status !== 'enabled') return errJson(422, 'read_only_version');
      const enabledBefore = list.slice(0, idx).filter((c) => c.status === 'enabled').slice(-beforeCount);
      const enabledAfter = list.slice(idx + 1).filter((c) => c.status === 'enabled').slice(0, afterCount);
      return okJson({
        target,
        before: enabledBefore,
        after: enabledAfter,
        truncated: false,
      });
    }
    return errJson(404, 'not_found');
  }),
];
