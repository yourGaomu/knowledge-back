import { http } from '../http';
import { kbBase, seg } from '../paths';
import type {
  CursorParams,
  Entity,
  EntityDetail,
  GraphStats,
  Page,
  Relation,
  RelationDetail,
} from '../types';

export interface EntityListParams extends CursorParams {
  q?: string;
  type?: string;
  hub?: boolean;
}

export interface RelationListParams extends CursorParams {
  q?: string;
  type?: string;
}

export const graphApi = {
  stats: (spaceId: string, kbId: string) =>
    http.get<GraphStats>(`${kbBase(spaceId, kbId)}/graph/stats`),

  entityTypes: (spaceId: string, kbId: string) =>
    http.get<{ types: Array<{ name: string; count: number }> }>(
      `${kbBase(spaceId, kbId)}/graph/entity-types`,
    ),

  entities: (spaceId: string, kbId: string, params?: EntityListParams) =>
    http.get<Page<Entity>>(`${kbBase(spaceId, kbId)}/graph/entities`, {
      query: params ? { ...params } : undefined,
    }),

  entity: (spaceId: string, kbId: string, entityId: string) =>
    http.get<EntityDetail>(`${kbBase(spaceId, kbId)}/graph/entities/${seg(entityId)}`),

  entityRelations: (
    spaceId: string,
    kbId: string,
    entityId: string,
    params?: CursorParams,
  ) =>
    http.get<Page<Relation>>(
      `${kbBase(spaceId, kbId)}/graph/entities/${seg(entityId)}/relations`,
      { query: params ? { ...params } : undefined },
    ),

  relations: (spaceId: string, kbId: string, params?: RelationListParams) =>
    http.get<Page<Relation>>(`${kbBase(spaceId, kbId)}/graph/relations`, {
      query: params ? { ...params } : undefined,
    }),

  relation: (spaceId: string, kbId: string, relationId: string) =>
    http.get<RelationDetail>(`${kbBase(spaceId, kbId)}/graph/relations/${seg(relationId)}`),
};
