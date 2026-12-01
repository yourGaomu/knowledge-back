import { http } from '../http';
import { kbBase, seg } from '../paths';
import type { Attempt, Chunk, IrPage, Page, VersionSummary } from '../types';

export interface VersionChunkParams {
  cursor?: string;
  page_size?: number;
  q?: string;
  status?: 'enabled' | 'disabled';
  edited?: boolean;
}

export const versionsApi = {
  get: (spaceId: string, kbId: string, versionId: string) =>
    http.get<VersionSummary>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}`),

  attempts: (spaceId: string, kbId: string, versionId: string) =>
    http.get<Attempt[]>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/attempts`),

  retry: (spaceId: string, kbId: string, versionId: string) =>
    http.post<VersionSummary>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/retry`),

  cancel: (spaceId: string, kbId: string, versionId: string) =>
    http.post<VersionSummary>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/cancel`),

  retryGraph: (spaceId: string, kbId: string, versionId: string) =>
    http.post<VersionSummary>(
      `${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/graph/retry`,
    ),

  chunks: (
    spaceId: string,
    kbId: string,
    versionId: string,
    params?: VersionChunkParams,
  ) =>
    http.get<Page<Chunk>>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/chunks`, {
      query: params ? { ...params } : undefined,
    }),

  ir: (spaceId: string, kbId: string, versionId: string, from = 0, limit = 200) =>
    http.get<IrPage>(`${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/ir`, {
      query: { from, limit },
    }),

  previewPageUrl: (spaceId: string, kbId: string, versionId: string, page = 1) =>
    `${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/preview-pages/${page}`,

  originalUrl: (
    spaceId: string,
    kbId: string,
    versionId: string,
    disposition: 'inline' | 'attachment' = 'attachment',
  ) =>
    `${kbBase(spaceId, kbId)}/versions/${seg(versionId)}/original?disposition=${disposition}`,
};
