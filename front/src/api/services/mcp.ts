import { http } from '../http';
import { seg, spaceBase } from '../paths';
import type {
  McpToken,
  McpTokenCreateRequest,
  McpTokenSecret,
  McpTokenUpdateRequest,
  McpUsage,
} from '../types';

export const mcpApi = {
  listTokens: (spaceId: string, scope?: 'mine' | 'all') =>
    http.get<McpToken[]>(`${spaceBase(spaceId)}/mcp-tokens`, {
      query: scope ? { scope } : undefined,
    }),

  createToken: (spaceId: string, body: McpTokenCreateRequest) =>
    http.post<McpTokenSecret>(`${spaceBase(spaceId)}/mcp-tokens`, { body }),

  updateToken: (spaceId: string, id: string, body: McpTokenUpdateRequest) =>
    http.patch<McpToken>(`${spaceBase(spaceId)}/mcp-tokens/${seg(id)}`, { body }),

  rotateToken: (spaceId: string, id: string) =>
    http.post<McpTokenSecret>(`${spaceBase(spaceId)}/mcp-tokens/${seg(id)}/rotate`),

  revokeToken: (spaceId: string, id: string) =>
    http.post<McpToken>(`${spaceBase(spaceId)}/mcp-tokens/${seg(id)}/revoke`),

  usage: (spaceId: string, id: string, window: '24h' | '7d' = '24h') =>
    http.get<McpUsage>(`${spaceBase(spaceId)}/mcp-tokens/${seg(id)}/usage`, {
      query: { window },
    }),
};
