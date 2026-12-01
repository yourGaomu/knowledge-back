import { http } from '../http';
import { spaceBase } from '../paths';
import type { SearchRequest, SearchResponse } from '../types';

export const searchApi = {
  debug: (spaceId: string, body: SearchRequest, signal?: AbortSignal) =>
    http.post<SearchResponse>(`${spaceBase(spaceId)}/search`, {
      body,
      signal,
      timeoutMs: 30_000,
    }),
};
