import { http } from '../http';
import { kbBase, seg, spaceBase } from '../paths';
import type {
  CursorParams,
  KbAccessGrant,
  KbCreateRequest,
  KbGrantUpdate,
  KbManagementSummary,
  KbSettings,
  KbSettingsUpdateResult,
  KbVisibility,
  KnowledgeBase,
  Page,
  ReindexJob,
} from '../types';

export interface KbListParams extends CursorParams {
  q?: string;
  status?: 'active' | 'archived';
}

export const kbApi = {
  list: (spaceId: string, params?: KbListParams) =>
    http.get<Page<KnowledgeBase>>(`${spaceBase(spaceId)}/knowledge-bases`, {
      query: params ? { ...params } : undefined,
    }),
  listManagement: (spaceId: string, params?: KbListParams) =>
    http.get<Page<KbManagementSummary>>(`${spaceBase(spaceId)}/knowledge-bases`, {
      query: { ...params, view: 'management' },
    }),
  create: (spaceId: string, body: KbCreateRequest) =>
    http.post<KnowledgeBase>(`${spaceBase(spaceId)}/knowledge-bases`, { body }),
  get: (spaceId: string, kbId: string) => http.get<KnowledgeBase>(kbBase(spaceId, kbId)),
  getManagement: (spaceId: string, kbId: string) =>
    http.get<KbManagementSummary>(kbBase(spaceId, kbId), { query: { view: 'management' } }),
  update: (
    spaceId: string,
    kbId: string,
    body: { name?: string; description?: string; tags?: string[]; visibility?: KbVisibility },
  ) => http.patch<KbManagementSummary>(kbBase(spaceId, kbId), { body }),
  listAccess: (spaceId: string, kbId: string) =>
    http.get<KbAccessGrant[]>(`${kbBase(spaceId, kbId)}/access-grants`),
  upsertAccess: (spaceId: string, kbId: string, userId: string, body: KbGrantUpdate) =>
    http.put<KbAccessGrant>(`${kbBase(spaceId, kbId)}/access-grants/${seg(userId)}`, { body }),
  archive: (spaceId: string, kbId: string) =>
    http.post<KnowledgeBase>(`${kbBase(spaceId, kbId)}/archive`),
  unarchive: (spaceId: string, kbId: string) =>
    http.post<KnowledgeBase>(`${kbBase(spaceId, kbId)}/unarchive`),
  remove: (spaceId: string, kbId: string, confirmName: string) =>
    http.del<KnowledgeBase>(kbBase(spaceId, kbId), {
      body: { confirm_name: confirmName },
    }),
  getSettings: (spaceId: string, kbId: string) =>
    http.get<KbSettings>(`${kbBase(spaceId, kbId)}/settings`),
  updateSettings: (
    spaceId: string,
    kbId: string,
    body: KbSettings & { expected_settings_version: number },
  ) => http.put<KbSettingsUpdateResult>(`${kbBase(spaceId, kbId)}/settings`, { body }),
  getReindexJob: (spaceId: string, kbId: string, jobId: string) =>
    http.get<ReindexJob>(`${kbBase(spaceId, kbId)}/reindex-jobs/${seg(jobId)}`),
};
