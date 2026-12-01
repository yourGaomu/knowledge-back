export const qk = {
  me: ['me'] as const,
  capabilities: ['capabilities'] as const,
  auditActions: ['audit-actions'] as const,
  myApiTokens: ['me', 'api-tokens'] as const,
  invitation: (token: string) => ['invitations', token] as const,
  space: (s: string) => ['spaces', s] as const,
  spaceOverview: (s: string) => ['spaces', s, 'overview'] as const,
  spaceSettings: (s: string) => ['spaces', s, 'settings'] as const,
  kbs: (s: string, p?: object) => ['spaces', s, 'kbs', p ?? {}] as const,
  kb: (s: string, k: string) => ['spaces', s, 'kb', k] as const,
  kbManagement: (s: string, k: string) => ['spaces', s, 'kb', k, 'management'] as const,
  kbAccess: (s: string, k: string) => ['spaces', s, 'kb', k, 'access'] as const,
  kbSettings: (s: string, k: string) => ['spaces', s, 'kb', k, 'settings'] as const,
  reindexJob: (s: string, k: string, j: string) =>
    ['spaces', s, 'kb', k, 'reindex-job', j] as const,
  metadataFields: (s: string, k: string) => ['spaces', s, 'kb', k, 'metadata-fields'] as const,
  kbTags: (s: string, k: string, q?: string) => ['spaces', s, 'kb', k, 'tags', q ?? ''] as const,
  documents: (s: string, k: string, p?: object) =>
    ['spaces', s, 'kb', k, 'documents', p ?? {}] as const,
  document: (s: string, k: string, d: string) => ['spaces', s, 'kb', k, 'document', d] as const,
  versions: (s: string, k: string, d: string) =>
    ['spaces', s, 'kb', k, 'document', d, 'versions'] as const,
  manualChanges: (s: string, k: string, d: string, v?: string) =>
    ['spaces', s, 'kb', k, 'document', d, 'manual-changes', v ?? ''] as const,
  documentGraph: (s: string, k: string, d: string) =>
    ['spaces', s, 'kb', k, 'document', d, 'graph'] as const,
  version: (s: string, k: string, v: string) => ['spaces', s, 'kb', k, 'version', v] as const,
  attempts: (s: string, k: string, v: string) =>
    ['spaces', s, 'kb', k, 'version', v, 'attempts'] as const,
  chunks: (s: string, k: string, v: string, p?: object) =>
    ['spaces', s, 'kb', k, 'version', v, 'chunks', p ?? {}] as const,
  chunk: (s: string, k: string, c: string) => ['spaces', s, 'kb', k, 'chunk', c] as const,
  chunkRevisions: (s: string, k: string, c: string) =>
    ['spaces', s, 'kb', k, 'chunk', c, 'revisions'] as const,
  chunkContext: (s: string, k: string, c: string, before: number, after: number) =>
    ['spaces', s, 'kb', k, 'chunk', c, 'context', before, after] as const,
  ir: (s: string, k: string, v: string, from = 0) =>
    ['spaces', s, 'kb', k, 'version', v, 'ir', from] as const,
  batches: (s: string, k: string, p?: object) =>
    ['spaces', s, 'kb', k, 'batches', p ?? {}] as const,
  batch: (s: string, k: string, b: string) => ['spaces', s, 'kb', k, 'batch', b] as const,
  batchItems: (s: string, k: string, b: string, p?: object) =>
    ['spaces', s, 'kb', k, 'batch', b, 'items', p ?? {}] as const,
  graphStats: (s: string, k: string) => ['spaces', s, 'kb', k, 'graph', 'stats'] as const,
  entityTypes: (s: string, k: string) => ['spaces', s, 'kb', k, 'graph', 'entity-types'] as const,
  entities: (s: string, k: string, p?: object) =>
    ['spaces', s, 'kb', k, 'graph', 'entities', p ?? {}] as const,
  entity: (s: string, k: string, e: string) =>
    ['spaces', s, 'kb', k, 'graph', 'entity', e] as const,
  entityRelations: (s: string, k: string, e: string, p?: object) =>
    ['spaces', s, 'kb', k, 'graph', 'entity', e, 'relations', p ?? {}] as const,
  relations: (s: string, k: string, p?: object) =>
    ['spaces', s, 'kb', k, 'graph', 'relations', p ?? {}] as const,
  relation: (s: string, k: string, r: string) =>
    ['spaces', s, 'kb', k, 'graph', 'relation', r] as const,
  members: (s: string, p?: object) => ['spaces', s, 'members', p ?? {}] as const,
  invitations: (s: string, p?: object) => ['spaces', s, 'invitations', p ?? {}] as const,
  mcpTokens: (s: string) => ['spaces', s, 'mcp-tokens'] as const,
  mcpUsage: (s: string, id: string, window: '24h' | '7d') =>
    ['spaces', s, 'mcp-tokens', id, 'usage', window] as const,
  egress: (s: string) => ['spaces', s, 'egress'] as const,
  credentials: (s: string) => ['spaces', s, 'credentials'] as const,
  spaceEndpoints: (s: string) => ['spaces', s, 'endpoints'] as const,
  audit: (s: string, p?: object) => ['spaces', s, 'audit', p ?? {}] as const,
  admin: {
    spaces: (p?: object) => ['admin', 'spaces', p ?? {}] as const,
    users: (p?: object) => ['admin', 'users', p ?? {}] as const,
    endpoints: ['admin', 'endpoints'] as const,
    health: ['admin', 'health'] as const,
    runtimeConfig: ['admin', 'runtime-config'] as const,
    parser: ['admin', 'parser'] as const,
    audit: (p?: object) => ['admin', 'audit', p ?? {}] as const,
  },
};
