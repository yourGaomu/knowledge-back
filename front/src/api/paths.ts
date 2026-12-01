export const API_PREFIX = '/api/v1';
export const LEGACY_PREFIX = '/v1';

export function seg(value: string): string {
  return encodeURIComponent(value);
}

export function spaceBase(spaceId: string): string {
  return `${API_PREFIX}/spaces/${seg(spaceId)}`;
}

export function kbBase(spaceId: string, kbId: string): string {
  return `${spaceBase(spaceId)}/knowledge-bases/${seg(kbId)}`;
}
