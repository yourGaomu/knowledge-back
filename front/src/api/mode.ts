export type ApiMode = 'mock' | 'hybrid' | 'real';

function parseApiMode(raw: string | undefined): ApiMode {
  if (raw === 'hybrid' || raw === 'real' || raw === 'mock') {
    return raw;
  }
  return 'mock';
}

export const apiMode: ApiMode = parseApiMode(import.meta.env.VITE_API_MODE);

export const devScopeConfig = {
  spaceId: import.meta.env.VITE_DEV_SPACE_ID || 'dev-space',
  kbId: import.meta.env.VITE_DEV_KB_ID || 'dev-library',
  mcpPublicUrl: import.meta.env.VITE_MCP_PUBLIC_URL || '',
};
