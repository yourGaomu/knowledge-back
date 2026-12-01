import { http } from '../http';
import { kbBase } from '../paths';
import type { MetadataFieldInput, MetadataSchema } from '../types';

export const metadataApi = {
  getSchema: (spaceId: string, kbId: string) =>
    http.get<MetadataSchema>(`${kbBase(spaceId, kbId)}/metadata-fields`),
  updateSchema: (
    spaceId: string,
    kbId: string,
    body: { fields: MetadataFieldInput[]; expected_schema_version: number },
  ) => http.put<MetadataSchema>(`${kbBase(spaceId, kbId)}/metadata-fields`, { body }),
  listTags: (spaceId: string, kbId: string, q?: string) =>
    http.get<{ tags: Array<{ name: string; count: number }> }>(
      `${kbBase(spaceId, kbId)}/tags`,
      { query: { q } },
    ),
};
