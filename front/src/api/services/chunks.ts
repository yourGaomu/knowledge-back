import { http } from '../http';
import { kbBase, seg } from '../paths';
import type { Chunk, ChunkContext, ChunkRevision, DisableReason } from '../types';

export const chunksApi = {
  get: (spaceId: string, kbId: string, chunkId: string) =>
    http.get<Chunk>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}`),

  patch: (
    spaceId: string,
    kbId: string,
    chunkId: string,
    body: { text: string; reason?: string; expected_revision: number },
  ) => http.patch<Chunk>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}`, { body }),

  disable: (
    spaceId: string,
    kbId: string,
    chunkId: string,
    body: { reason_code: DisableReason; reason?: string },
  ) => http.post<Chunk>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}/disable`, { body }),

  enable: (spaceId: string, kbId: string, chunkId: string) =>
    http.post<Chunk>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}/enable`),

  revisions: (spaceId: string, kbId: string, chunkId: string) =>
    http.get<ChunkRevision[]>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}/revisions`),

  context: (spaceId: string, kbId: string, chunkId: string, before = 2, after = 2) =>
    http.get<ChunkContext>(`${kbBase(spaceId, kbId)}/chunks/${seg(chunkId)}/context`, {
      query: { before, after },
    }),
};
