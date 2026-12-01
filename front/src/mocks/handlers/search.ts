import { http } from 'msw';
import type { SearchRequest } from '@/api/types';
import { simulateSearch } from '../simulate';
import {
  errJson,
  loadDb,
  okJson,
  readJsonBody,
  reqId,
  requireSpacePerm,
  resolveKbAccess,
} from './helpers';

export const searchHandlers = [
  http.post('/api/v1/spaces/:spaceId/search', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'search.debug');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<SearchRequest>(request);
    const spaceKbs = db.kbs.filter((k) => k.space_id === spaceId && k.status !== 'deleting');
    if (body.kb_ids && body.kb_ids.length > 0) {
      for (const kbId of body.kb_ids) {
        const kb = spaceKbs.find((k) => k.id === kbId);
        if (!kb) return errJson(404, 'not_found');
        if (!resolveKbAccess(db, guard.userId, spaceId, kb).can_read_content) {
          return errJson(403, 'kb_access_required');
        }
      }
      return okJson(simulateSearch(db, body, reqId()));
    }
    const readableIds = spaceKbs
      .filter((k) => resolveKbAccess(db, guard.userId, spaceId, k).can_read_content)
      .map((k) => k.id);
    return okJson(simulateSearch(db, { ...body, kb_ids: readableIds }, reqId()));
  }),
];
