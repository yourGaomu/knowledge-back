import { http } from '../http';
import { spaceBase } from '../paths';
import type { Space, SpaceOverview, SpaceSettings } from '../types';

export const spacesApi = {
  get: (spaceId: string) => http.get<Space>(spaceBase(spaceId)),
  update: (spaceId: string, body: { name?: string; description?: string }) =>
    http.patch<Space>(spaceBase(spaceId), { body }),
  overview: (spaceId: string) =>
    http.get<SpaceOverview>(`${spaceBase(spaceId)}/overview`),
  getSettings: (spaceId: string) =>
    http.get<SpaceSettings>(`${spaceBase(spaceId)}/settings`),
  updateSettings: (
    spaceId: string,
    body: Omit<SpaceSettings, 'version'> & { expected_version: number },
  ) => http.put<SpaceSettings>(`${spaceBase(spaceId)}/settings`, { body }),
};
