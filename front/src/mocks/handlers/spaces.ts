import { http } from 'msw';
import { saveMockDb } from '../db';
import {
  errJson,
  loadDb,
  okJson,
  readJsonBody,
  requireSpacePerm,
  resolveKbAccess,
} from './helpers';

export const spaceHandlers = [
  http.get('/api/v1/spaces/:spaceId', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'space.view');
    if (guard instanceof Response) return guard;
    const space = db.spaces.find((s) => s.id === spaceId);
    return space ? okJson(space) : errJson(404, 'not_found');
  }),

  http.patch('/api/v1/spaces/:spaceId', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'space.update');
    if (guard instanceof Response) return guard;
    const space = db.spaces.find((s) => s.id === spaceId);
    if (!space) return errJson(404, 'not_found');
    const body = await readJsonBody<{ name?: string; description?: string }>(request);
    if (body.name !== undefined) space.name = body.name;
    if (body.description !== undefined) space.description = body.description;
    space.updated_at = new Date().toISOString();
    saveMockDb(db);
    return okJson(space);
  }),

  http.get('/api/v1/spaces/:spaceId/overview', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'space.view');
    if (guard instanceof Response) return guard;
    const spaceKbs = db.kbs.filter((k) => {
      if (k.space_id !== spaceId || k.status === 'deleting') return false;
      const access = resolveKbAccess(db, guard.userId, spaceId, k);
      return access.can_read_content || access.can_manage;
    });
    const readableKbIds = new Set(
      spaceKbs
        .filter((k) => resolveKbAccess(db, guard.userId, spaceId, k).can_read_content)
        .map((k) => k.id),
    );
    const docs = db.documents.filter((d) => readableKbIds.has(d.kb_id));
    const kbMap = new Map(spaceKbs.map((k) => [k.id, k.name]));

    const recentFailures = docs
      .filter((d) => d.latest_version.processing_status === 'failed')
      .slice(0, 10)
      .map((d) => ({
        kb_id: d.kb_id,
        kb_name: kbMap.get(d.kb_id) ?? d.kb_id,
        document_id: d.id,
        title: d.title,
        version_id: d.latest_version.id,
        error: d.latest_version.error ?? { code: 'processing_failed', message: '处理失败' },
        at: d.latest_version.created_at,
      }));

    const recentBatches = db.batches
      .filter((b) => readableKbIds.has(b.kb_id))
      .slice(0, 5);

    const canManageMcp = guard.membership.permissions.includes('mcp.manage');
    const activeTokens = db.mcpTokens.filter(
      (t) =>
        t.space_id === spaceId &&
        t.status === 'active' &&
        (canManageMcp || t.owner.id === guard.userId),
    ).length;

    return okJson({
      kb_count: spaceKbs.length,
      document_count: docs.length,
      published_document_count: docs.filter((d) => d.searchable).length,
      processing_count: docs.filter((d) =>
        ['queued', 'processing', 'indexing'].includes(d.latest_version.processing_status),
      ).length,
      failed_count: docs.filter((d) => d.latest_version.processing_status === 'failed').length,
      withdrawn_count: docs.filter((d) => d.withdrawn !== null).length,
      chunk_count: spaceKbs.reduce((sum, k) => sum + k.stats.chunks, 0),
      storage_bytes: spaceKbs.reduce((sum, k) => sum + k.stats.storage_bytes, 0),
      recent_batches: recentBatches,
      recent_failures: recentFailures,
      mcp: {
        active_tokens: activeTokens,
        calls_24h: 312,
        denied_24h: 4,
      },
      egress: {
        external_enabled: db.egressPolicies[spaceId]?.external_enabled ?? false,
      },
    });
  }),

  http.get('/api/v1/spaces/:spaceId/settings', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'space.update');
    if (guard instanceof Response) return guard;
    return okJson(
      db.spaceSettings[spaceId] ?? {
        version: 1,
        graph_budget: { tokens_per_day: 500_000, calls_per_minute: 60, concurrency: 4 },
      },
    );
  }),

  http.put('/api/v1/spaces/:spaceId/settings', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'space.update');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{
      expected_version: number;
      graph_budget: { tokens_per_day: number; calls_per_minute: number; concurrency: number };
    }>(request);
    const current = db.spaceSettings[spaceId] ?? {
      version: 1,
      graph_budget: { tokens_per_day: 500_000, calls_per_minute: 60, concurrency: 4 },
    };
    if (body.expected_version !== current.version) {
      return errJson(409, 'stale_settings_version');
    }
    const next = { version: current.version + 1, graph_budget: body.graph_budget };
    db.spaceSettings[spaceId] = next;
    saveMockDb(db);
    return okJson(next);
  }),
];
