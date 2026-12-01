import { http } from 'msw';
import { errJson, loadDb, okJson, paginate, requireKbAccess } from './helpers';

export const graphHandlers = [
  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/stats', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const stats = db.graphStats[String(params.kbId)];
    return stats ? okJson(stats) : errJson(404, 'not_found');
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/entity-types', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const counts = new Map<string, number>();
    for (const e of db.entities[String(params.kbId)] ?? []) {
      counts.set(e.type, (counts.get(e.type) ?? 0) + 1);
    }
    return okJson({
      types: Array.from(counts.entries()).map(([name, count]) => ({ name, count })),
    });
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/entities', ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const type = url.searchParams.get('type');
    const hub = url.searchParams.get('hub');
    let items = [...(db.entities[String(params.kbId)] ?? [])];
    if (q) {
      items = items.filter(
        (e) =>
          e.name.toLowerCase().includes(q) ||
          e.aliases.some((a) => a.toLowerCase().includes(q)),
      );
    }
    if (type) items = items.filter((e) => e.type === type);
    if (hub === 'true') items = items.filter((e) => e.is_hub);
    items.sort((a, b) => b.degree - a.degree);
    return okJson(paginate(items, url));
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/entities/:entityId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const kbId = String(params.kbId);
    const entId = String(params.entityId);
    const entity = (db.entities[kbId] ?? []).find((e) => e.id === entId);
    if (!entity) return errJson(404, 'not_found');
    const topRelations = (db.relations[kbId] ?? [])
      .filter((r) => r.source.id === entId || r.target.id === entId)
      .slice(0, 10);
    return okJson({
      ...entity,
      evidence: db.entityEvidence[entId] ?? [],
      top_relations: topRelations,
    });
  }),

  http.get(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/entities/:entityId/relations',
    ({ params, request }) => {
      const db = loadDb();
      const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
      if (guard instanceof Response) return guard;
      const entId = String(params.entityId);
      const items = (db.relations[String(params.kbId)] ?? []).filter(
        (r) => r.source.id === entId || r.target.id === entId,
      );
      return okJson(paginate(items, new URL(request.url)));
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/relations', ({ params, request }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const type = url.searchParams.get('type');
    let items = db.relations[String(params.kbId)] ?? [];
    if (q) {
      items = items.filter(
        (r) =>
          r.source.name.toLowerCase().includes(q) ||
          r.target.name.toLowerCase().includes(q) ||
          r.type.toLowerCase().includes(q),
      );
    }
    if (type) items = items.filter((r) => r.type === type);
    return okJson(paginate(items, url));
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/graph/relations/:relationId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'graph.view');
    if (guard instanceof Response) return guard;
    const relId = String(params.relationId);
    const rel = (db.relations[String(params.kbId)] ?? []).find((r) => r.id === relId);
    if (!rel) return errJson(404, 'not_found');
    return okJson({ ...rel, evidence: db.relationEvidence[relId] ?? [] });
  }),
];
