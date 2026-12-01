import { http } from 'msw';
import type { Batch, BatchCreateRequest, BatchItem, DocumentDetail, VersionSummary } from '@/api/types';
import { versionUploadInFlight } from '@/utils/status';
import { saveMockDb, type MockDatabase } from '../db';
import { makeInitialAttempt, registerMockReparse } from './documents';
import {
  errJson,
  genId,
  loadDb,
  okJson,
  paginate,
  readJsonBody,
  requireKbAccess,
} from './helpers';

function syncBatch(db: MockDatabase, batch: Batch) {
  const items = db.batchItems[batch.id] ?? [];
  // 1. 只读取明细绑定的执行尝试，后续重试不改父批次历史结果。
  for (const item of items) {
    if (!item.version_id || !item.attempt_id) continue;
    const attempt = db.attempts[item.version_id]?.find((a) => a.id === item.attempt_id);
    if (!attempt) continue;
    item.status = attempt.status === 'completed' ? 'succeeded' : attempt.status === 'indexing' ? 'processing' : attempt.status;
    item.updated_at = attempt.finished_at ?? attempt.started_at ?? item.updated_at;
    if (attempt.status === 'failed') item.error = attempt.stages.find((s) => s.error)?.error ?? null;
  }
  // 2. 旧演示样本不带真实尝试，保留其预置统计。
  if (!items.some((i) => i.attempt_id) && batch.counts.unsubmitted === undefined) return;
  const count = (...statuses: BatchItem['status'][]) => items.filter((i) => statuses.includes(i.status)).length;
  const missing = batch.counts.total - items.length;
  const queued = count('pending', 'queued');
  const running = count('processing');
  const failed = count('failed', 'cancelled');
  const retryable = items.filter((i) => canRetryItem(db, batch, i)).length;
  const open = batch.status === 'open';
  batch.counts = {
    ...batch.counts, pending: queued + (open ? missing : 0), running, failed,
    succeeded: count('succeeded'), skipped: count('skipped_duplicate'),
    unsubmitted: open ? 0 : missing, retryable: open || queued || running ? 0 : retryable,
  };
  if (!open) {
    batch.status = queued || running ? 'running' : failed || missing ? 'completed_with_errors' : 'completed';
    if (batch.status !== 'running') batch.finished_at ??= new Date().toISOString();
  }
}

function canRetryItem(db: MockDatabase, batch: Batch, item: BatchItem & { attempt_id?: string }): boolean {
  if (item.status !== 'failed') return false;
  if (!item.attempt_id) return !db.batches.some((b) => b.parent_batch_id === batch.id);
  const doc = db.documents.find((d) => d.id === item.document_id && d.kb_id === batch.kb_id);
  return Boolean(doc && !doc.withdrawn && item.version_id === doc.latest_version.id &&
    doc.latest_version.processing_status === 'failed' && db.attempts[doc.latest_version.id]?.[0]?.id === item.attempt_id);
}

function registerMockRetry(db: MockDatabase, v: VersionSummary, actor: Batch['created_by']) {
  v.processing_status = 'queued';
  v.attempt += 1;
  v.error = null;
  const a = makeInitialAttempt(v.id, v.attempt, v.filename, 'retry', actor);
  db.attempts[v.id] = [a, ...(db.attempts[v.id] ?? [])];
  db.simMeta[`ver:${v.id}`] = { kind: 'ingest', sim_started_at: Date.now() };
  return a.id;
}

export const batchHandlers = [
  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches', async ({ params, request }) => {
    const db = loadDb();
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, String(params.spaceId), kbId, 'batch.manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<BatchCreateRequest>(request);
    if (guard.kb.status === 'archived') return errJson(403, 'forbidden');
    const ids = body.type === 'reparse' ? body.document_ids : body.type === 'retry_failed' ? body.version_ids : [];
    const total = body.type === 'upload' ? body.total : ids.length;
    if (!Number.isInteger(total) || total < 1 || total > 20 || new Set(ids).size !== ids.length) return errJson(422, 'validation_failed');
    const targets: { doc: DocumentDetail; version: VersionSummary }[] = [];
    if (body.type !== 'upload') {
      for (const id of ids) {
        const doc = db.documents.find((d) => d.kb_id === kbId && (body.type === 'reparse' ? d.id === id : db.versions[d.id]?.some((v) => v.id === id)));
        if (!doc) return errJson(404, 'not_found');
        const version = body.type === 'reparse' ? doc.current_version : doc.latest_version;
        if (doc.withdrawn || !version || (body.type === 'reparse' ? versionUploadInFlight(doc.latest_version) : version.id !== id || version.processing_status !== 'failed')) {
          return errJson(409, 'version_state_conflict');
        }
        targets.push({ doc, version });
      }
    }

    if (body.type === 'reparse' && !body.acknowledge_manual_changes) {
      const affected = targets.map(({ doc }) => doc).filter(
        (d) =>
          (d.current_version?.manual_changes?.edited_chunks ?? 0) +
            (d.current_version?.manual_changes?.disabled_chunks ?? 0) >
            0,
      );
      if (affected.length > 0) {
        return errJson(409, 'manual_changes_unacknowledged', '部分选中文档存在人工修订，请确认', {
          details: {
            documents: affected.map((d) => ({
              id: d.id,
              title: d.title,
              manual_changes: d.current_version?.manual_changes,
            })),
          },
        });
      }
    }

    const batchId = genId('batch');
    const batch: Batch = {
      id: batchId,
      kb_id: kbId,
      type: body.type,
      status: body.type === 'upload' ? 'open' : 'running',
      counts: { total, pending: total, running: 0, succeeded: 0, failed: 0, skipped: 0, retryable: 0, unsubmitted: 0 },
      created_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: new Date().toISOString(),
    };
    db.batches.unshift(batch);
    db.batchItems[batchId] = targets.map(({ doc, version }) => {
      const v = body.type === 'reparse' ? registerMockReparse(db, doc, version, batch.created_by) : version;
      const aid = body.type === 'reparse' ? db.attempts[v.id]?.[0]?.id : registerMockRetry(db, v, batch.created_by);
      return { id: genId('bi'), batch_id: batchId, filename: v.filename, document_id: doc.id, version_id: v.id, attempt_id: aid, status: 'queued', updated_at: batch.created_at };
    });
    saveMockDb(db);
    return okJson(batch, 201);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches', ({ params, request }) => {
    const db = loadDb();
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, String(params.spaceId), kbId, 'batch.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const status = url.searchParams.get('status');
    const type = url.searchParams.get('type');
    let items = db.batches.filter((b) => b.kb_id === kbId);
    items.forEach((b) => syncBatch(db, b));
    if (status) items = items.filter((b) => b.status === status);
    if (type) items = items.filter((b) => b.type === type);
    return okJson(paginate(items, url));
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches/:batchId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'batch.view');
    if (guard instanceof Response) return guard;
    const batch = db.batches.find(
      (b) => b.kb_id === String(params.kbId) && b.id === String(params.batchId),
    );
    if (!batch) return errJson(404, 'not_found');
    syncBatch(db, batch);
    return okJson(batch);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches/:batchId/items', ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'batch.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const status = url.searchParams.get('status');
    const batch = db.batches.find((b) => b.id === String(params.batchId) && b.kb_id === String(params.kbId));
    if (!batch) return errJson(404, 'not_found');
    syncBatch(db, batch);
    let items = db.batchItems[batch.id] ?? [];
    if (status) items = items.filter((i) => i.status === status);
    return okJson(paginate(items, url));
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches/:batchId/retry-failed', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'batch.manage');
    if (guard instanceof Response) return guard;
    if (guard.kb.status === 'archived') return errJson(403, 'forbidden');
    const orig = db.batches.find(
      (b) => b.kb_id === String(params.kbId) && b.id === String(params.batchId),
    );
    if (!orig) return errJson(404, 'not_found');
    syncBatch(db, orig);
    if (orig.status === 'open' || orig.status === 'running') return errJson(409, 'batch_state_conflict');
    const prior = db.batches.find((b) => b.parent_batch_id === orig.id);
    if (prior) return okJson(prior, 202);
    const failedItems = (db.batchItems[orig.id] ?? []).filter((i) => canRetryItem(db, orig, i));
    if (!failedItems.length) return errJson(409, 'no_retryable_items');
    const actor = { id: guard.userId, display_name: guard.me.user.display_name };
    const pending = failedItems.filter((i) => i.attempt_id).length;
    const newId = genId('batch');
    const nextBatch: Batch = {
      id: newId,
      kb_id: orig.kb_id,
      type: 'retry_failed',
      parent_batch_id: orig.id,
      status: pending ? 'running' : 'completed',
      counts: {
        total: failedItems.length,
        pending,
        running: 0,
        succeeded: failedItems.length - pending,
        failed: 0,
        skipped: 0,
      },
      created_by: actor,
      created_at: new Date().toISOString(),
      finished_at: pending ? null : new Date().toISOString(),
    };
    db.batches.unshift(nextBatch);
    db.batchItems[newId] = failedItems.map((i) => {
      const version = i.attempt_id ? db.documents.find((d) => d.id === i.document_id && d.kb_id === orig.kb_id)?.latest_version : undefined;
      return { ...i, id: genId('bi'), batch_id: newId, attempt_id: version ? registerMockRetry(db, version, actor) : undefined, status: version ? 'queued' : 'succeeded', error: null, updated_at: nextBatch.created_at };
    });
    orig.counts.retryable = 0;
    saveMockDb(db);
    return okJson(nextBatch, 202);
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/batches/:batchId/close', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'batch.manage');
    if (guard instanceof Response) return guard;
    const batch = db.batches.find((b) => b.id === String(params.batchId) && b.kb_id === String(params.kbId));
    if (!batch) return errJson(404, 'not_found');
    if (guard.kb.status === 'archived' || batch.created_by.id !== guard.userId) return errJson(403, 'forbidden');
    if (batch.type !== 'upload') return errJson(409, 'batch_state_conflict');
    if (batch.status === 'open') {
      batch.status = 'running';
      batch.counts.unsubmitted = 0;
    }
    syncBatch(db, batch);
    saveMockDb(db);
    return okJson(batch);
  }),
];
