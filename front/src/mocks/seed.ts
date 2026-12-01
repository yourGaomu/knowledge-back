import { apiMode, devScopeConfig } from '@/api/mode';
import { MCP_TOOL_DEFS } from '@/api/legacy/legacyMappers';
import type {
  ApiToken,
  Attempt,
  AuditActionDef,
  AuditLog,
  Batch,
  BatchItem,
  Capabilities,
  Chunk,
  ChunkRevision,
  Credential,
  DocumentDetail,
  EgressPolicy,
  Entity,
  EntityDetail,
  FileFormat,
  GraphStats,
  HealthReport,
  ParserSettings,
  Invitation,
  IrPage,
  KbSettings,
  KnowledgeBase,
  McpToken,
  MetadataSchema,
  ModelEndpoint,
  PlatformRole,
  Relation,
  RelationDetail,
  RuntimeConfig,
  Space,
  SpaceRole,
  SpaceSettings,
  User,
  UserRef,
  VersionSummary,
} from '@/api/types';

export interface MockUserRecord extends User {
  password: string;
}

export interface MockMembershipRecord {
  user_id: string;
  space_id: string;
  role: SpaceRole;
  joined_at: string;
  last_active_at: string | null;
}

export interface MockCredentialRecord extends Credential {
  secret: string;
}

export interface MockApiTokenRecord {
  user_id: string;
  token: ApiToken;
}

export interface MockInvitationRecord extends Invitation {
  space_id: string;
  token: string;
  is_initial_owner?: boolean;
  revoked_reason?: 'manual' | 'inviter_permission_revoked' | 'superseded';
}

export interface MockKbAccessGrantRecord {
  user_id: string;
  can_read: boolean;
  can_download: boolean;
  granted_by: UserRef;
  granted_at: string;
}

export interface MockSimMeta {
  sim_started_at: number;
  kind: 'ingest' | 'metadata' | 'chunk' | 'restore';
  has_ocr?: boolean;
  should_fail?: boolean;
  previous_version_id?: string;
}

export interface MockDatabase {
  users: MockUserRecord[];
  memberships: MockMembershipRecord[];
  invitations: MockInvitationRecord[];
  apiTokens: MockApiTokenRecord[];
  spaces: Space[];
  spaceSettings: Record<string, SpaceSettings>;
  kbs: KnowledgeBase[];
  kbAccessGrants: Record<string, MockKbAccessGrantRecord[]>;
  kbSettings: Record<string, KbSettings>;
  metadataSchemas: Record<string, MetadataSchema>;
  documents: DocumentDetail[];
  versions: Record<string, VersionSummary[]>;
  attempts: Record<string, Attempt[]>;
  chunks: Record<string, Chunk[]>;
  chunkRevisions: Record<string, ChunkRevision[]>;
  irs: Record<string, IrPage>;
  batches: Batch[];
  batchItems: Record<string, (BatchItem & { attempt_id?: string })[]>;
  entities: Record<string, Entity[]>;
  relations: Record<string, Relation[]>;
  entityEvidence: Record<string, EntityDetail['evidence']>;
  relationEvidence: Record<string, RelationDetail['evidence']>;
  graphStats: Record<string, GraphStats>;
  mcpTokens: McpToken[];
  endpoints: ModelEndpoint[];
  egressPolicies: Record<string, EgressPolicy>;
  credentials: Record<string, MockCredentialRecord[]>;
  auditLogs: AuditLog[];
  auditActions: AuditActionDef[];
  health: HealthReport;
  runtimeConfig: RuntimeConfig;
  parserSettings: ParserSettings;
  capabilities: Capabilities;
  simMeta: Record<string, MockSimMeta>;
  currentUserId: string | null;
  passwordResetTokens: Record<string, string>;
}

function mulberry32(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export const MOCK_DEFAULT_PASSWORD = 'Mock#Passw0rd!';

export const AUDIT_ACTIONS: AuditActionDef[] = [
  { action: 'auth.login', label: '账号登录', group: '认证' },
  { action: 'document.upload', label: '上传文档', group: '文档' },
  { action: 'document.new_version', label: '上传新版', group: '文档' },
  { action: 'document.withdraw', label: '紧急撤下', group: '文档' },
  { action: 'document.restore', label: '恢复文档', group: '文档' },
  { action: 'chunk.edit', label: '修订切片', group: '切片' },
  { action: 'chunk.disable', label: '停用切片', group: '切片' },
  { action: 'mcp.tool_call', label: 'MCP 工具调用', group: 'MCP' },
  { action: 'mcp.token_create', label: '创建 MCP 令牌', group: 'MCP' },
  { action: 'mcp.token_revoke', label: '吊销 MCP 令牌', group: 'MCP' },
  { action: 'credential.create', label: '新增模型凭证', group: '模型' },
  { action: 'credential.rotate', label: '轮换模型凭证', group: '模型' },
  { action: 'egress.update', label: '变更外发授权', group: '模型' },
  { action: 'member.invite', label: '邀请成员', group: '成员' },
  { action: 'member.remove', label: '移除空间成员', group: '成员' },
  { action: 'space.ownership_transfer', label: '转让空间所有权', group: '成员' },
  { action: 'kb.visibility_change', label: '变更知识库可见性', group: '知识库' },
  { action: 'kb.access.grant', label: '授予知识库访问权限', group: '知识库' },
  { action: 'kb.access.self_grant', label: '管理员自授受限库访问（高敏）', group: '知识库' },
  { action: 'kb.access.revoke', label: '撤销知识库访问权限', group: '知识库' },
  { action: 'kb.download.grant', label: '变更知识库下载授权', group: '知识库' },
];

export function createSeedDatabase(): MockDatabase {
  const rand = mulberry32(20261128);
  const baseTs = Date.parse('2026-11-28T00:00:00Z');
  const isoAt = (offsetMin: number) => new Date(baseTs - offsetMin * 60_000).toISOString();

  const users: MockUserRecord[] = [
    {
      id: 'user-admin',
      email: 'admin@example.com',
      display_name: '平台管理员',
      password: MOCK_DEFAULT_PASSWORD,
      status: 'active',
      platform_role: 'platform_admin' as PlatformRole,
      created_at: isoAt(10000),
      last_login_at: isoAt(30),
    },
    {
      id: 'user-owner',
      email: 'owner@example.com',
      display_name: '张研发',
      password: MOCK_DEFAULT_PASSWORD,
      status: 'active',
      platform_role: 'none',
      created_at: isoAt(9000),
      last_login_at: isoAt(60),
    },
    {
      id: 'user-editor',
      email: 'editor@example.com',
      display_name: '李编辑',
      password: MOCK_DEFAULT_PASSWORD,
      status: 'active',
      platform_role: 'none',
      created_at: isoAt(8000),
      last_login_at: isoAt(120),
    },
    {
      id: 'user-viewer',
      email: 'viewer@example.com',
      display_name: '王查看',
      password: MOCK_DEFAULT_PASSWORD,
      status: 'active',
      platform_role: 'none',
      created_at: isoAt(7000),
      last_login_at: isoAt(240),
    },
    {
      id: 'user-nospace',
      email: 'nospace@example.com',
      display_name: '新成员（无空间）',
      password: MOCK_DEFAULT_PASSWORD,
      status: 'active',
      platform_role: 'none',
      created_at: isoAt(500),
      last_login_at: null,
    },
  ];

  const isHybrid = apiMode === 'hybrid';
  const rdSpaceId = isHybrid ? devScopeConfig.spaceId : 'space-rd';
  const policyKbId = isHybrid ? devScopeConfig.kbId : 'kb-policy';

  const spaces: Space[] = isHybrid
    ? [
        {
          id: rdSpaceId,
          name: '开发联调空间',
          description: 'Hybrid 模式固定工作空间',
          status: 'active',
          created_at: isoAt(10000),
          updated_at: isoAt(10),
        },
      ]
    : [
        {
          id: 'space-rd',
          name: '研发中心',
          description: '研发规范、架构设计、制度与故障复盘知识空间',
          status: 'active',
          created_at: isoAt(10000),
          updated_at: isoAt(15),
        },
        {
          id: 'space-hr',
          name: '人力资源部',
          description: '员工手册、考勤休假与绩效制度空间',
          status: 'active',
          created_at: isoAt(9500),
          updated_at: isoAt(120),
        },
        {
          id: 'space-legal',
          name: '法务合规空间',
          description: '合同审查标准、监管合规政策与法务知识归档空间（待首位所有者激活）',
          status: 'pending_owner',
          created_at: isoAt(420),
          updated_at: isoAt(420),
        },
      ];

  const memberships: MockMembershipRecord[] = isHybrid
    ? [
        {
          user_id: 'user-admin',
          space_id: rdSpaceId,
          role: 'owner',
          joined_at: isoAt(10000),
          last_active_at: isoAt(10),
        },
        {
          user_id: 'user-owner',
          space_id: rdSpaceId,
          role: 'admin',
          joined_at: isoAt(9000),
          last_active_at: isoAt(60),
        },
      ]
    : [
        {
          user_id: 'user-admin',
          space_id: 'space-rd',
          role: 'owner',
          joined_at: isoAt(10000),
          last_active_at: isoAt(15),
        },
        {
          user_id: 'user-owner',
          space_id: 'space-rd',
          role: 'admin',
          joined_at: isoAt(9000),
          last_active_at: isoAt(60),
        },
        {
          user_id: 'user-owner',
          space_id: 'space-hr',
          role: 'owner',
          joined_at: isoAt(8500),
          last_active_at: isoAt(90),
        },
        {
          user_id: 'user-editor',
          space_id: 'space-rd',
          role: 'editor',
          joined_at: isoAt(8000),
          last_active_at: isoAt(120),
        },
        {
          user_id: 'user-viewer',
          space_id: 'space-rd',
          role: 'viewer',
          joined_at: isoAt(7000),
          last_active_at: isoAt(240),
        },
      ];

  const spaceSettings: Record<string, SpaceSettings> = {};
  for (const s of spaces) {
    spaceSettings[s.id] = {
      version: 1,
      graph_budget: { tokens_per_day: 500_000, calls_per_minute: 60, concurrency: 4 },
    };
  }

  const invitations: MockInvitationRecord[] = [
    {
      id: 'inv-pending-1',
      space_id: rdSpaceId,
      token: 'demo-invite-token-valid',
      email: 'newcomer@example.com',
      role: 'editor',
      status: 'pending',
      invited_by: { id: 'user-owner', display_name: '张研发' },
      created_at: isoAt(180),
      expires_at: new Date(baseTs + 72 * 3600_000).toISOString(),
    },
    {
      id: 'inv-accepted-1',
      space_id: rdSpaceId,
      token: 'demo-invite-used',
      email: 'editor@example.com',
      role: 'editor',
      status: 'accepted',
      invited_by: { id: 'user-owner', display_name: '张研发' },
      created_at: isoAt(8100),
      expires_at: isoAt(4000),
    },
    ...(!isHybrid
      ? [
          {
            id: 'inv-pending-owner-legal',
            space_id: 'space-legal',
            token: 'demo-owner-invite-legal',
            email: 'legal-owner@example.com',
            role: 'owner' as const,
            status: 'pending' as const,
            is_initial_owner: true,
            invited_by: { id: 'user-admin', display_name: '平台管理员' },
            created_at: isoAt(420),
            expires_at: new Date(baseTs + 72 * 3600_000).toISOString(),
          },
        ]
      : []),
  ];

  const apiTokens: MockApiTokenRecord[] = [
    {
      user_id: 'user-admin',
      token: {
        id: 'pat-1',
        name: 'CI 自动巡检脚本',
        prefix: 'mk_api_9x2a',
        created_at: isoAt(2000),
        expires_at: new Date(baseTs + 90 * 86400_000).toISOString(),
        last_used_at: isoAt(45),
        status: 'active',
      },
    },
  ];

  const kbs: KnowledgeBase[] = isHybrid
    ? [
        {
          id: policyKbId,
          space_id: rdSpaceId,
          name: '开发联调知识库',
          description: 'Hybrid 模式映射到真实 Go 入库接口',
          tags: ['开发', '联调'],
          status: 'active',
          visibility: 'space_members',
          access: {
            can_read_content: true,
            can_download: true,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: true, graph: false },
          readiness: {
            embedding_profile_configured: true,
            graph_extractor_configured: false,
            reindexing: false,
          },
          stats: {
            documents: 0,
            published_documents: 0,
            processing: 0,
            failed: 0,
            withdrawn: 0,
            chunks: 0,
            storage_bytes: 0,
          },
          published_seq: 1,
          created_by: { id: 'user-admin', display_name: '平台管理员' },
          created_at: isoAt(9000),
          updated_at: isoAt(10),
        },
      ]
    : [
        {
          id: 'kb-policy',
          space_id: 'space-rd',
          name: '员工制度库',
          description: '差旅报销、采购审批、信息安全与考勤核心制度（含基础知识图谱）',
          tags: ['制度', '财务', '合规'],
          status: 'active',
          visibility: 'space_members',
          access: {
            can_read_content: true,
            can_download: true,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: true, graph: true },
          readiness: {
            embedding_profile_configured: true,
            graph_extractor_configured: true,
            reindexing: false,
          },
          stats: {
            documents: 30,
            published_documents: 26,
            processing: 1,
            failed: 2,
            withdrawn: 1,
            chunks: 580,
            storage_bytes: 48_500_000,
            graph_entities: 64,
            graph_relations: 128,
          },
          published_seq: 18,
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(8500),
          updated_at: isoAt(12),
        },
        {
          id: 'kb-tech',
          space_id: 'space-rd',
          name: '技术文档库',
          description: '架构 RFC、数据库规范、OpenSearch 调优与发布手册',
          tags: ['研发', '架构'],
          status: 'active',
          visibility: 'space_members',
          access: {
            can_read_content: true,
            can_download: true,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: true, graph: false },
          readiness: {
            embedding_profile_configured: true,
            graph_extractor_configured: false,
            reindexing: false,
          },
          stats: {
            documents: 10,
            published_documents: 10,
            processing: 0,
            failed: 0,
            withdrawn: 0,
            chunks: 160,
            storage_bytes: 12_400_000,
          },
          published_seq: 9,
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(7500),
          updated_at: isoAt(80),
        },
        {
          id: 'kb-exec',
          space_id: 'space-rd',
          name: '核心薪酬与战略机密库',
          description: '高管激励方案、核心并购与年度战略规划（受限知识库，仅显式授权成员可读）',
          tags: ['机密', '战略'],
          status: 'active',
          visibility: 'restricted',
          access: {
            can_read_content: false,
            can_download: false,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: true, graph: false },
          readiness: {
            embedding_profile_configured: true,
            graph_extractor_configured: false,
            reindexing: false,
          },
          stats: {
            documents: 2,
            published_documents: 2,
            processing: 0,
            failed: 0,
            withdrawn: 0,
            chunks: 16,
            storage_bytes: 1_850_000,
          },
          published_seq: 4,
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(4200),
          updated_at: isoAt(65),
        },
        {
          id: 'kb-archive',
          space_id: 'space-rd',
          name: '归档示例库',
          description: '2024 旧版历史资料归档库（只读）',
          tags: ['归档'],
          status: 'archived',
          visibility: 'space_members',
          access: {
            can_read_content: true,
            can_download: true,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: false, graph: false },
          readiness: {
            embedding_profile_configured: false,
            graph_extractor_configured: false,
            reindexing: false,
          },
          stats: {
            documents: 3,
            published_documents: 3,
            processing: 0,
            failed: 0,
            withdrawn: 0,
            chunks: 24,
            storage_bytes: 1_200_000,
          },
          published_seq: 3,
          created_by: { id: 'user-admin', display_name: '平台管理员' },
          created_at: isoAt(9800),
          updated_at: isoAt(3000),
        },
        {
          id: 'kb-hr',
          space_id: 'space-hr',
          name: '薪酬与假期制度库',
          description: '年假、病假、调休与入职指引',
          tags: ['人事', '休假'],
          status: 'active',
          visibility: 'space_members',
          access: {
            can_read_content: true,
            can_download: true,
            can_manage: true,
            granted_explicitly: false,
          },
          channels: { bm25: true, vector: true, graph: false },
          readiness: {
            embedding_profile_configured: false,
            graph_extractor_configured: false,
            reindexing: false,
          },
          stats: {
            documents: 2,
            published_documents: 2,
            processing: 0,
            failed: 0,
            withdrawn: 0,
            chunks: 18,
            storage_bytes: 820_000,
          },
          published_seq: 2,
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(6500),
          updated_at: isoAt(200),
        },
      ];

  const kbAccessGrants: Record<string, MockKbAccessGrantRecord[]> = isHybrid
    ? {}
    : {
        'kb-exec': [
          {
            user_id: 'user-editor',
            can_read: true,
            can_download: true,
            granted_by: { id: 'user-admin', display_name: '平台管理员' },
            granted_at: isoAt(4100),
          },
        ],
      };

  const endpoints: ModelEndpoint[] = [
    {
      id: 'ep-embed-internal',
      name: '企业内网 BGE-M3 Embedding',
      adapter: 'openai_embeddings',
      base_url: 'http://10.20.30.15:8000/v1',
      host: '10.20.30.15:8000',
      category: 'internal',
      capabilities: ['embedding'],
      version: 1,
      status: 'active',
      allowed_spaces: { mode: 'all', space_ids: [] },
      shared_credential: { id: 'cred-shared-internal', masked_key: 'sk-int-****8801' },
      created_at: isoAt(9000),
      updated_at: isoAt(500),
    },
    {
      id: 'ep-embed-external',
      name: 'OpenAI Embeddings 云端',
      adapter: 'openai_embeddings',
      base_url: 'https://api.openai.com/v1',
      host: 'api.openai.com',
      category: 'external',
      capabilities: ['embedding'],
      version: 1,
      status: 'active',
      allowed_spaces: { mode: 'all', space_ids: [] },
      shared_credential: null,
      created_at: isoAt(8800),
      updated_at: isoAt(400),
    },
    {
      id: 'ep-rerank-cohere',
      name: 'Cohere Rerank v3',
      adapter: 'cohere_rerank',
      base_url: 'https://api.cohere.com/v2',
      host: 'api.cohere.com',
      category: 'external',
      capabilities: ['rerank'],
      version: 1,
      status: 'active',
      allowed_spaces: { mode: 'selected', space_ids: [rdSpaceId] },
      shared_credential: null,
      created_at: isoAt(8700),
      updated_at: isoAt(400),
    },
    {
      id: 'ep-rerank-bailian',
      name: '阿里云百炼 Rerank',
      adapter: 'bailian_rerank',
      base_url: 'https://dashscope.aliyuncs.com/api/v1',
      host: 'dashscope.aliyuncs.com',
      category: 'external',
      capabilities: ['rerank'],
      version: 1,
      status: 'active',
      allowed_spaces: { mode: 'all', space_ids: [] },
      shared_credential: null,
      created_at: isoAt(8600),
      updated_at: isoAt(300),
    },
    {
      id: 'ep-chat-external',
      name: '企业获准抽取大模型网关',
      adapter: 'openai_multimodal_chat',
      base_url: 'https://llm-gateway.example.com/v1',
      host: 'llm-gateway.example.com',
      category: 'external',
      capabilities: ['graph_extraction', 'vlm', 'chat'],
      version: 2,
      status: 'active',
      allowed_spaces: { mode: 'all', space_ids: [] },
      shared_credential: null,
      created_at: isoAt(8500),
      updated_at: isoAt(200),
    },
  ];

  const egressPolicies: Record<string, EgressPolicy> = {
    [rdSpaceId]: {
      external_enabled: false,
      grants: [],
      updated_by: { id: 'user-owner', display_name: '张研发' },
      updated_at: isoAt(300),
    },
    'space-hr': {
      external_enabled: false,
      grants: [],
      updated_by: { id: 'user-owner', display_name: '张研发' },
      updated_at: isoAt(600),
    },
  };

  const credentials: Record<string, MockCredentialRecord[]> = {
    [rdSpaceId]: [
      {
        id: 'cred-shared-internal',
        owner: 'platform_shared',
        endpoint_id: 'ep-embed-internal',
        endpoint_name: '企业内网 BGE-M3 Embedding',
        name: '平台共享内网 Embedding 凭证',
        masked_key: 'sk-int-****8801',
        secret: 'sk-internal-shared-secret',
        status: 'active',
        last_verified_at: isoAt(30),
        last_verify: {
          ok: true,
          latency_ms: 18,
          message: '合成样例连通正常',
          checked_at: isoAt(30),
        },
        bindings_count: 2,
        created_by: null,
        created_at: isoAt(9000),
      },
      {
        id: 'cred-space-rerank',
        owner: 'space',
        endpoint_id: 'ep-rerank-bailian',
        endpoint_name: '阿里云百炼 Rerank',
        name: '研发中心百炼 Rerank Key',
        masked_key: 'sk-bl-****34a9',
        secret: 'sk-bailian-space-secret',
        status: 'active',
        last_verified_at: isoAt(120),
        last_verify: {
          ok: true,
          latency_ms: 94,
          message: '重排连通正常',
          checked_at: isoAt(120),
        },
        bindings_count: 1,
        created_by: { id: 'user-owner', display_name: '张研发' },
        created_at: isoAt(5000),
      },
      {
        id: 'cred-space-invalid',
        owner: 'space',
        endpoint_id: 'ep-chat-external',
        endpoint_name: '企业获准抽取大模型网关',
        name: '过期测试图谱 Key',
        masked_key: 'sk-gw-****0012',
        secret: 'sk-expired-secret',
        status: 'invalid',
        last_verified_at: isoAt(60),
        last_verify: {
          ok: false,
          code: 'credential_invalid',
          message: '鉴权失败（HTTP 401）',
          checked_at: isoAt(60),
        },
        bindings_count: 0,
        created_by: { id: 'user-owner', display_name: '张研发' },
        created_at: isoAt(4000),
      },
    ],
  };

  const kbSettings: Record<string, KbSettings> = {};
  for (const kb of kbs) {
    kbSettings[kb.id] = {
      version: 1,
      channels: { ...kb.channels },
      parsing: {
        ocr_enabled: true,
        ocr_languages: ['chi_sim', 'eng'],
        vlm_enabled: false,
        vlm: null,
      },
      chunking: {
        max_chars: 800,
        overlap_chars: 80,
        prepend_heading_path: true,
        keep_table_rows: true,
      },
      embedding: kb.readiness.embedding_profile_configured
        ? {
            endpoint_id: 'ep-embed-internal',
            endpoint_version: 1,
            credential_id: 'cred-shared-internal',
            model_id: 'bge-m3',
            model_version: '1.0',
            dimension: 1024,
            distance: 'cosine',
            normalize: true,
            preprocess_version: 'prep-v1',
            fingerprint: 'ep-embed-internal:v1|bge-m3|1024|cosine|norm|prep-v1',
          }
        : null,
      rerank: {
        enabled: false,
        binding: null,
        candidate_limit: 30,
        max_chars_per_candidate: 1000,
        timeout_ms: 2500,
      },
      graph: {
        enabled: kb.channels.graph,
        extractor: 'rule',
        binding: null,
        entity_types: ['制度', '部门', '岗位', '金额阈值', '流程'],
      },
      retrieval_defaults: {
        top_k: 10,
        bm25_candidates: 40,
        vector_candidates: 40,
        rrf_k: 60,
        graph_max_seeds: 5,
        graph_max_degree: 40,
      },
      analyzer_profile: { id: 'zh_ik_smart_v1', label: '中文智能分词 v1（OpenSearch）' },
    };
  }

  const builtinMeta: MetadataSchema['builtin'] = [
    { key: 'doc_type', label: '文档类型', type: 'keyword' },
    { key: 'source', label: '来源', type: 'keyword' },
    { key: 'created_date', label: '创建日期', type: 'date' },
    { key: 'effective_date', label: '生效日期', type: 'date' },
  ];

  const metadataSchemas: Record<string, MetadataSchema> = {};
  for (const kb of kbs) {
    metadataSchemas[kb.id] = {
      version: 1,
      builtin: builtinMeta,
      fields:
        kb.id === 'kb-policy'
          ? [
              {
                key: 'department',
                label: '适用部门',
                type: 'keyword',
                required: false,
                filterable: true,
                enum_values: ['全员', '研发中心', '财务部', '人力资源部'],
                created_at: isoAt(8000),
              },
              {
                key: 'security_level',
                label: '密级数值',
                type: 'number',
                required: false,
                filterable: true,
                created_at: isoAt(8000),
              },
              {
                key: 'review_date',
                label: '复审日期',
                type: 'date',
                required: false,
                filterable: true,
                created_at: isoAt(7900),
              },
              {
                key: 'mandatory',
                label: '全员必读',
                type: 'boolean',
                required: false,
                filterable: true,
                created_at: isoAt(7900),
              },
            ]
          : [],
    };
  }

  const documents: DocumentDetail[] = [];
  const versions: Record<string, VersionSummary[]> = {};
  const attempts: Record<string, Attempt[]> = {};
  const chunks: Record<string, Chunk[]> = {};
  const chunkRevisions: Record<string, ChunkRevision[]> = {};
  const irs: Record<string, IrPage> = {};

  const formats: FileFormat[] = ['pdf', 'docx', 'xlsx', 'pptx', 'md', 'txt', 'html', 'doc', 'xls', 'ppt'];

  const createIrForVersion = (versionId: string, format: FileFormat, docTitle: string): IrPage => {
    const precisionMap: Record<FileFormat, IrPage['location_precision']> = {
      pdf: 'page',
      xls: 'sheet_row',
      xlsx: 'sheet_row',
      ppt: 'slide',
      pptx: 'slide',
      doc: 'heading',
      docx: 'heading',
      md: 'line',
      txt: 'line',
      html: 'heading',
    };
    return {
      version_id: versionId,
      format,
      location_precision: precisionMap[format],
      sheets: format === 'xlsx' || format === 'xls' ? ['差旅标准', '审批矩阵'] : undefined,
      next_from: null,
      blocks: [
        {
          ordinal: 1,
          type: 'heading',
          level: 1,
          text: docTitle,
          path: [docTitle],
          locator: format === 'pdf' ? { kind: 'pdf', page: 1 } : { kind: 'docx', heading_path: [docTitle] },
        },
        {
          ordinal: 2,
          type: 'paragraph',
          text: `本文件规定了「${docTitle}」的适用范围、标准金额及审批流程。差旅费报销超过 3000 元需经部门总监与财务复核审批。`,
          locator:
            format === 'pdf'
              ? { kind: 'pdf', page: 1, bbox: [72, 540, 520, 620] }
              : format === 'xlsx' || format === 'xls'
                ? { kind: 'sheet', sheet: '差旅标准', row_start: 2, row_end: 5 }
                : { kind: 'docx', heading_path: [docTitle, '总则'], paragraph: 1 },
        },
        {
          ordinal: 3,
          type: 'table',
          caption: '费用限额表',
          headers: ['城市等级', '住宿上限(元/晚)', '审批人'],
          rows: [
            ['一线城市', '650', '部门负责人'],
            ['二线城市', '480', '部门负责人'],
            ['超标报销（>3000元）', '实报实销', '部门总监 + 财务部'],
          ],
          locator:
            format === 'xlsx' || format === 'xls'
              ? { kind: 'sheet', sheet: '差旅标准', row_start: 6, row_end: 9 }
              : { kind: 'docx', heading_path: [docTitle, '标准表'], paragraph: 2 },
        },
        {
          ordinal: 4,
          type: 'code',
          language: 'yaml',
          text: 'approval_threshold: 3000\ncurrency: CNY\nrequire_receipt: true',
        },
        {
          ordinal: 5,
          type: 'image',
          alt: '审批流程图截图',
          ocr_text: 'OCR 识别：员工提交申请 -> 主管审批 -> 超过 3000 元追加财务复核 -> 打款归档',
        },
      ],
    };
  };

  if (!isHybrid) {
    const sampleDocs: Array<{
      id: string;
      kbId: string;
      title: string;
      format: FileFormat;
      sourceType: 'upload' | 'text' | 'url';
      processing?: VersionSummary['processing_status'];
      publish?: VersionSummary['publish_state'];
      graph?: VersionSummary['graph_status'];
      chunkCount?: number;
      withdrawn?: boolean;
      metaSync?: DocumentDetail['metadata_sync'];
      multiVersion?: boolean;
    }> = [
      {
        id: 'doc-handbook',
        kbId: 'kb-policy',
        title: '员工差旅与报销制度.pdf',
        format: 'pdf',
        sourceType: 'upload',
        multiVersion: true,
        chunkCount: 24,
      },
      {
        id: 'doc-large',
        kbId: 'kb-policy',
        title: '信息安全合规全册（长文档）.docx',
        format: 'docx',
        sourceType: 'upload',
        chunkCount: 220,
      },
      {
        id: 'doc-excel',
        kbId: 'kb-policy',
        title: '2026 差旅补贴标准表.xlsx',
        format: 'xlsx',
        sourceType: 'upload',
        chunkCount: 16,
      },
      {
        id: 'doc-withdrawn',
        kbId: 'kb-policy',
        title: '旧版采购暂行办法（已撤下）.pdf',
        format: 'pdf',
        sourceType: 'upload',
        publish: 'withdrawn',
        withdrawn: true,
        chunkCount: 10,
      },
      {
        id: 'doc-fail-1',
        kbId: 'kb-policy',
        title: '损坏扫描件_合同模板.pdf',
        format: 'pdf',
        sourceType: 'upload',
        processing: 'failed',
        publish: 'pending',
        graph: 'failed',
        chunkCount: 0,
      },
      {
        id: 'doc-fail-2',
        kbId: 'kb-policy',
        title: '加密旧版报表.xls',
        format: 'xls',
        sourceType: 'upload',
        processing: 'failed',
        publish: 'pending',
        graph: 'disabled',
        chunkCount: 0,
      },
      {
        id: 'doc-meta-pending',
        kbId: 'kb-policy',
        title: '研发中心值班规范.md',
        format: 'md',
        sourceType: 'text',
        metaSync: 'pending',
        chunkCount: 12,
      },
      {
        id: 'doc-url-1',
        kbId: 'kb-tech',
        title: 'OpenSearch HNSW 向量过滤官方说明',
        format: 'html',
        sourceType: 'url',
        graph: 'disabled',
        chunkCount: 14,
      },
      {
        id: 'doc-exec-1',
        kbId: 'kb-exec',
        title: '2026 核心股权激励与高管薪酬框架.pdf',
        format: 'pdf',
        sourceType: 'upload',
        graph: 'disabled',
        chunkCount: 8,
      },
      {
        id: 'doc-exec-2',
        kbId: 'kb-exec',
        title: '2026-2027 产品与并购战略规划.docx',
        format: 'docx',
        sourceType: 'upload',
        graph: 'disabled',
        chunkCount: 8,
      },
    ];

    for (let i = 0; i < 36; i += 1) {
      const fmt = formats[i % formats.length] ?? 'md';
      const kbId = i < 23 ? 'kb-policy' : i < 32 ? 'kb-tech' : i < 34 ? 'kb-archive' : 'kb-hr';
      sampleDocs.push({
        id: `doc-gen-${i + 1}`,
        kbId,
        title: `企业知识样本_${String(i + 1).padStart(2, '0')}.${fmt}`,
        format: fmt,
        sourceType: i % 7 === 0 ? 'url' : i % 5 === 0 ? 'text' : 'upload',
        graph: kbId === 'kb-policy' ? 'ready' : 'disabled',
        chunkCount: 8 + Math.floor(rand() * 12),
      });
    }

    sampleDocs.forEach((spec, idx) => {
      const createdAt = isoAt(2000 - idx * 20);
      const vid = `ver-${spec.id}-1`;
      const processing = spec.processing ?? 'completed';
      const publish = spec.publish ?? 'published';
      const graph = spec.graph ?? (spec.kbId === 'kb-policy' ? 'ready' : 'disabled');
      const chunkCount = spec.chunkCount ?? 10;

      const makeChunksForVer = (verId: string, count: number, editedIdx = -1, disabledIdx = -1) => {
        const list: Chunk[] = [];
        for (let c = 1; c <= count; c += 1) {
          const cid = `${verId}-c-${c}`;
          const isEdited = c === editedIdx;
          const isDisabled = c === disabledIdx;
          const locator: Chunk['locator'] =
            spec.format === 'pdf'
              ? { kind: 'pdf', page: ((c - 1) % 8) + 1, bbox: [72, 520, 520, 620], block_range: [2, 2] }
              : spec.format === 'xlsx' || spec.format === 'xls'
                ? { kind: 'sheet', sheet: '差旅标准', row_start: c * 2, row_end: c * 2 + 1, block_range: [3, 3] }
                : spec.format === 'pptx' || spec.format === 'ppt'
                  ? { kind: 'slide', slide: ((c - 1) % 6) + 1, block_range: [2, 2] }
                  : spec.format === 'md' || spec.format === 'txt'
                    ? { kind: 'text', line_start: c * 10 - 9, line_end: c * 10, heading_path: [spec.title, `第${c}节`], block_range: [2, 2] }
                    : { kind: 'docx', heading_path: [spec.title, `第${c}章`], paragraph: c, block_range: [2, 2] };

          const text =
            c === 1
              ? `${spec.title} 第 ${c} 片段：差旅费报销超过 3000 元需要部门总监与财务部双审批，一线城市住宿标准每晚不超过 650 元。`
              : `${spec.title} 第 ${c} 片段：员工提交报销单时须附完整发票与行程单，审批周期为 3 个工作日。`;

          list.push({
            id: cid,
            version_id: verId,
            document_id: spec.id,
            ordinal: c,
            text,
            char_count: text.length,
            heading_path: locator.heading_path ?? [spec.title],
            locator,
            status: isDisabled ? 'disabled' : 'enabled',
            disabled: isDisabled
              ? {
                  reason_code: 'header_footer',
                  reason: '页眉重复噪声',
                  by: { id: 'user-editor', display_name: '李编辑' },
                  at: isoAt(300),
                }
              : null,
            revision: isEdited ? 2 : 1,
            edited: isEdited,
            index_sync: {
              bm25: processing === 'completed' ? 'synced' : 'n/a',
              vector: processing === 'completed' ? 'synced' : 'n/a',
              graph: graph === 'ready' ? 'synced' : 'n/a',
            },
            editable: spec.kbId !== 'kb-archive' && publish === 'published',
            updated_at: createdAt,
            updated_by: isEdited ? { id: 'user-editor', display_name: '李编辑' } : null,
          });

          chunkRevisions[cid] = isEdited
            ? [
                {
                  revision: 2,
                  kind: 'edit',
                  text,
                  reason: '修正 OCR 金额识别错误',
                  by: { id: 'user-editor', display_name: '李编辑' },
                  at: isoAt(250),
                },
                {
                  revision: 1,
                  kind: 'original',
                  text: text.replace('3000', '30O0'),
                  by: null,
                  at: createdAt,
                },
              ]
            : [
                {
                  revision: 1,
                  kind: 'original',
                  text,
                  by: null,
                  at: createdAt,
                },
              ];
        }
        return list;
      };

      if (spec.multiVersion) {
        const v1: VersionSummary = {
          id: 'ver-doc-handbook-1',
          document_id: spec.id,
          number: 1,
          filename: '员工差旅与报销制度_2025.pdf',
          format: 'pdf',
          sha256: 'a1b2c3d4e5f60001a1b2c3d4e5f60001a1b2c3d4e5f60001a1b2c3d4e5f60001',
          size_bytes: 1_240_000,
          processing_status: 'completed',
          publish_state: 'superseded',
          graph_status: 'ready',
          attempt: 1,
          chunk_count: 20,
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(4000),
          published_at: isoAt(3990),
        };
        const v2: VersionSummary = {
          id: 'ver-doc-handbook-2',
          document_id: spec.id,
          number: 2,
          filename: '员工差旅与报销制度.pdf',
          format: 'pdf',
          sha256: 'b2c3d4e5f60002b2c3d4e5f60002b2c3d4e5f60002b2c3d4e5f60002b2c3d4e5f6',
          size_bytes: 1_580_000,
          processing_status: 'completed',
          publish_state: 'published',
          graph_status: 'ready',
          attempt: 1,
          chunk_count: chunkCount,
          manual_changes: { edited_chunks: 1, disabled_chunks: 1 },
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(900),
          published_at: isoAt(895),
        };
        const v3: VersionSummary = {
          id: 'ver-doc-handbook-3',
          document_id: spec.id,
          number: 3,
          filename: '员工差旅与报销制度_2026Q4修订.pdf',
          format: 'pdf',
          sha256: 'c3d4e5f60003c3d4e5f60003c3d4e5f60003c3d4e5f60003c3d4e5f60003c3d4',
          size_bytes: 1_620_000,
          processing_status: 'processing',
          publish_state: 'pending',
          graph_status: 'pending',
          attempt: 1,
          current_stage: 'ocr',
          progress: { done: 12, total: 24 },
          chunk_count: null,
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(2),
        };
        versions[spec.id] = [v3, v2, v1];
        chunks[v1.id] = makeChunksForVer(v1.id, 20);
        chunks[v2.id] = makeChunksForVer(v2.id, chunkCount, 1, 2);
        chunks[v3.id] = [];
        irs[v1.id] = createIrForVersion(v1.id, 'pdf', v1.filename);
        irs[v2.id] = createIrForVersion(v2.id, 'pdf', v2.filename);
        attempts[v2.id] = [
          {
            id: 'att-handbook-v2-1',
            version_id: v2.id,
            number: 1,
            status: 'completed',
            trigger: 'new_version',
            queue: 'heavy',
            triggered_by: { id: 'user-editor', display_name: '李编辑' },
            started_at: isoAt(900),
            finished_at: isoAt(896),
            stale: false,
            stages: [
              { name: 'store', status: 'succeeded', started_at: isoAt(900), finished_at: isoAt(900), counts: { bytes: 1_580_000 } },
              { name: 'parse', status: 'succeeded', started_at: isoAt(900), finished_at: isoAt(899), counts: { pages: 24, blocks: 86 } },
              { name: 'ocr', status: 'succeeded', started_at: isoAt(899), finished_at: isoAt(898), counts: { pages: 4 } },
              { name: 'chunk', status: 'succeeded', started_at: isoAt(898), finished_at: isoAt(898), counts: { chunks: chunkCount } },
              { name: 'embed', status: 'succeeded', started_at: isoAt(898), finished_at: isoAt(897), counts: { embedded: 8, reused_vectors: 16 } },
              { name: 'index_bm25', status: 'succeeded', started_at: isoAt(897), finished_at: isoAt(897), counts: { indexed: chunkCount } },
              { name: 'index_vector', status: 'succeeded', started_at: isoAt(897), finished_at: isoAt(897), counts: { indexed: chunkCount } },
              { name: 'publish', status: 'succeeded', started_at: isoAt(897), finished_at: isoAt(896) },
              { name: 'graph_extract', status: 'succeeded', started_at: isoAt(896), finished_at: isoAt(895), counts: { entities: 18, relations: 26 } },
            ],
          },
        ];
        attempts[v3.id] = [
          {
            id: 'att-handbook-v3-1',
            version_id: v3.id,
            number: 1,
            status: 'processing',
            trigger: 'new_version',
            queue: 'heavy',
            triggered_by: { id: 'user-editor', display_name: '李编辑' },
            started_at: isoAt(2),
            stale: false,
            stages: [
              { name: 'store', status: 'succeeded', started_at: isoAt(2), finished_at: isoAt(2), counts: { bytes: 1_620_000 } },
              { name: 'parse', status: 'succeeded', started_at: isoAt(2), finished_at: isoAt(1), counts: { pages: 24 } },
              { name: 'ocr', status: 'running', started_at: isoAt(1), counts: { pages: 12 } },
              { name: 'chunk', status: 'pending' },
              { name: 'embed', status: 'pending' },
              { name: 'index_bm25', status: 'pending' },
              { name: 'index_vector', status: 'pending' },
              { name: 'publish', status: 'pending' },
              { name: 'graph_extract', status: 'pending' },
            ],
          },
        ];

        documents.push({
          id: spec.id,
          kb_id: spec.kbId,
          title: spec.title,
          source_type: spec.sourceType,
          source_url: null,
          tags: ['财务', '差旅', '必读'],
          current_version: v2,
          latest_version: v3,
          searchable: true,
          withdrawn: null,
          metadata_sync: 'synced',
          builtin: { doc_type: '制度', source: '财务部', created_date: '2026-01-10', effective_date: '2026-02-01' },
          metadata: { department: '全员', security_level: 1, review_date: '2026-12-31', mandatory: true },
          metadata_version: 3,
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(4000),
          updated_at: isoAt(2),
        });
        return;
      }

      const ver: VersionSummary = {
        id: vid,
        document_id: spec.id,
        number: 1,
        filename: spec.title,
        format: spec.format,
        sha256: `${spec.id.replace(/[^a-z0-9]/gi, '').padEnd(64, '0').slice(0, 64)}`,
        size_bytes: spec.sourceType === 'text' ? 4200 : 256_000 + idx * 12_000,
        processing_status: processing,
        publish_state: publish,
        graph_status: graph,
        attempt: processing === 'failed' ? 2 : 1,
        error:
          processing === 'failed'
            ? { code: 'processing_failed', message: '文件已加密或部分页面损坏，无法提取正文' }
            : null,
        chunk_count: processing === 'completed' ? chunkCount : null,
        created_by: { id: 'user-editor', display_name: '李编辑' },
        created_at: createdAt,
        published_at: publish === 'published' ? createdAt : null,
      };
      versions[spec.id] = [ver];
      chunks[vid] = processing === 'completed' ? makeChunksForVer(vid, chunkCount) : [];
      irs[vid] = createIrForVersion(vid, spec.format, spec.title);
      attempts[vid] = [
        {
          id: `att-${vid}-1`,
          version_id: vid,
          number: ver.attempt,
          status: processing,
          trigger: 'upload',
          queue: spec.format === 'pdf' || spec.format === 'xls' ? 'heavy' : 'light',
          triggered_by: { id: 'user-editor', display_name: '李编辑' },
          started_at: createdAt,
          finished_at: createdAt,
          stale: false,
          stages: [
            { name: 'store', status: 'succeeded', started_at: createdAt, finished_at: createdAt },
            {
              name: 'parse',
              status: processing === 'failed' ? 'failed' : 'succeeded',
              started_at: createdAt,
              finished_at: createdAt,
              error: ver.error,
            },
            {
              name: 'chunk',
              status: processing === 'failed' ? 'skipped' : 'succeeded',
              counts: processing === 'failed' ? undefined : { chunks: chunkCount },
            },
          ],
        },
      ];

      documents.push({
        id: spec.id,
        kb_id: spec.kbId,
        title: spec.title,
        source_type: spec.sourceType,
        source_url: spec.sourceType === 'url' ? 'https://docs.opensearch.org/latest/vector-search/' : null,
        tags: spec.kbId === 'kb-policy' ? ['制度'] : ['技术'],
        current_version: publish === 'published' ? ver : null,
        latest_version: ver,
        searchable: publish === 'published',
        withdrawn: spec.withdrawn
          ? { at: isoAt(100), by: { id: 'user-owner', display_name: '张研发' }, reason: '新采购办法已替代，旧版存在审批歧义' }
          : null,
        metadata_sync: spec.metaSync ?? 'synced',
        builtin: {
          doc_type: spec.kbId === 'kb-policy' ? '制度' : '文档',
          source: '内部整理',
          created_date: '2026-11-01',
        },
        metadata: spec.kbId === 'kb-policy' ? { department: '研发中心', mandatory: false } : {},
        metadata_version: 1,
        created_by: { id: 'user-editor', display_name: '李编辑' },
        created_at: createdAt,
        updated_at: createdAt,
      });
    });
  }

  // 图谱数据（kb-policy）
  const entitiesList: Entity[] = [];
  const relationsList: Relation[] = [];
  const entityEvidence: Record<string, EntityDetail['evidence']> = {};
  const relationEvidence: Record<string, RelationDetail['evidence']> = {};

  if (!isHybrid) {
    const coreEntities: Array<{ name: string; type: string; aliases: string[]; hub?: boolean; degree?: number }> = [
      { name: '公司', type: '部门', aliases: ['本公司', '集团'], hub: true, degree: 88 },
      { name: '员工', type: '岗位', aliases: ['在职人员'], hub: true, degree: 76 },
      { name: '差旅费', type: '制度', aliases: ['差旅报销', '出差费用'] },
      { name: '3000元阈值', type: '金额阈值', aliases: ['3000元', '三千元'] },
      { name: '部门总监', type: '岗位', aliases: ['总监'] },
      { name: '财务部', type: '部门', aliases: ['财务复核'] },
      { name: '报销审批流程', type: '流程', aliases: ['差旅审批'] },
      { name: '一线城市住宿标准', type: '金额阈值', aliases: ['650元/晚'] },
    ];
    const entityTypes = ['制度', '部门', '岗位', '金额阈值', '流程'];
    for (let i = 0; i < 64; i += 1) {
      const preset = coreEntities[i];
      const id = `ent-${i + 1}`;
      const name = preset?.name ?? `知识实体_${String(i + 1).padStart(2, '0')}`;
      const type = preset?.type ?? entityTypes[i % entityTypes.length] ?? '制度';
      const degree = preset?.degree ?? 2 + Math.floor(rand() * 14);
      entitiesList.push({
        id,
        kb_id: 'kb-policy',
        name,
        type,
        normalized_name: name.toLowerCase(),
        aliases: preset?.aliases ?? [`别名_${i + 1}`],
        degree,
        evidence_count: 2 + (i % 4),
        is_hub: Boolean(preset?.hub),
        updated_at: isoAt(300 - i),
      });
      entityEvidence[id] = [
        {
          chunk_id: 'ver-doc-handbook-2-c-1',
          document_id: 'doc-handbook',
          version_id: 'ver-doc-handbook-2',
          document_title: '员工差旅与报销制度.pdf',
          text: '差旅费报销超过 3000 元需要部门总监与财务部双审批，一线城市住宿标准每晚不超过 650 元。',
          span: [0, 38],
          locator: { kind: 'pdf', page: 1, block_range: [2, 2] },
          extractor: { kind: 'rule', prompt_version: 'v1' },
          valid: true,
        },
        {
          chunk_id: 'ver-doc-handbook-2-c-2',
          document_id: 'doc-handbook',
          version_id: 'ver-doc-handbook-2',
          document_title: '员工差旅与报销制度.pdf',
          text: '历史停用片段中的旧版条款引用。',
          locator: { kind: 'pdf', page: 1 },
          extractor: { kind: 'llm', model_id: 'gpt-4o-mini', prompt_version: 'v1' },
          valid: false,
        },
      ];
    }

    const relTypes = ['需审批', '适用对象', '包含阈值', '归属部门', '前置条件'];
    for (let r = 0; r < 128; r += 1) {
      const src = entitiesList[r % entitiesList.length]!;
      const tgt = entitiesList[(r * 7 + 3) % entitiesList.length]!;
      const rid = `rel-${r + 1}`;
      relationsList.push({
        id: rid,
        source: { id: src.id, name: src.name, type: src.type },
        target: { id: tgt.id, name: tgt.name, type: tgt.type },
        type: relTypes[r % relTypes.length] ?? '关联',
        evidence_count: 1 + (r % 3),
        confidence: Number((0.75 + rand() * 0.24).toFixed(2)),
      });
      relationEvidence[rid] = entityEvidence[src.id] ?? [];
    }
  }

  const graphStats: Record<string, GraphStats> = {};
  for (const kb of kbs) {
    graphStats[kb.id] = {
      entities: kb.id === 'kb-policy' ? entitiesList.length : 0,
      relations: kb.id === 'kb-policy' ? relationsList.length : 0,
      documents: {
        ready: kb.id === 'kb-policy' ? 25 : 0,
        pending: kb.id === 'kb-policy' ? 1 : 0,
        running: 0,
        failed: kb.id === 'kb-policy' ? 1 : 0,
        budget_exceeded: 0,
        disabled: kb.id === 'kb-policy' ? 1 : kb.stats.documents,
      },
      budget: {
        used_tokens_today: kb.id === 'kb-policy' ? 84_200 : 0,
        tokens_per_day: 500_000,
        status: 'ok',
      },
      dictionary: {
        generation: kb.id === 'kb-policy' ? 14 : 0,
        loaded_at: isoAt(12),
      },
    };
  }

  // 4 个批次
  const batches: Batch[] = isHybrid
    ? []
    : [
        {
          id: 'batch-1',
          kb_id: 'kb-policy',
          type: 'upload',
          status: 'completed',
          counts: { total: 10, pending: 0, running: 0, succeeded: 10, failed: 0, skipped: 0 },
          created_by: { id: 'user-owner', display_name: '张研发' },
          created_at: isoAt(1400),
          finished_at: isoAt(1390),
        },
        {
          id: 'batch-2',
          kb_id: 'kb-policy',
          type: 'upload',
          status: 'completed_with_errors',
          counts: { total: 5, pending: 0, running: 0, succeeded: 2, failed: 2, skipped: 1 },
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(600),
          finished_at: isoAt(590),
        },
        {
          id: 'batch-3',
          kb_id: 'kb-policy',
          type: 'reparse',
          status: 'running',
          counts: { total: 4, pending: 1, running: 1, succeeded: 2, failed: 0, skipped: 0 },
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(5),
        },
        {
          id: 'batch-4',
          kb_id: 'kb-policy',
          type: 'retry_failed',
          parent_batch_id: 'batch-2',
          status: 'completed',
          counts: { total: 2, pending: 0, running: 0, succeeded: 2, failed: 0, skipped: 0 },
          created_by: { id: 'user-editor', display_name: '李编辑' },
          created_at: isoAt(500),
          finished_at: isoAt(495),
        },
      ];

  const batchItems: Record<string, BatchItem[]> = isHybrid
    ? {}
    : {
        'batch-2': [
          {
            id: 'bi-2-1',
            batch_id: 'batch-2',
            filename: '员工差旅与报销制度.pdf',
            document_id: 'doc-handbook',
            version_id: 'ver-doc-handbook-2',
            status: 'succeeded',
            updated_at: isoAt(595),
          },
          {
            id: 'bi-2-2',
            batch_id: 'batch-2',
            filename: '损坏扫描件_合同模板.pdf',
            document_id: 'doc-fail-1',
            version_id: 'ver-doc-fail-1-1',
            status: 'failed',
            error: { code: 'processing_failed', message: '文件已加密或部分页面损坏，无法提取正文' },
            updated_at: isoAt(592),
          },
          {
            id: 'bi-2-3',
            batch_id: 'batch-2',
            filename: '加密旧版报表.xls',
            document_id: 'doc-fail-2',
            version_id: 'ver-doc-fail-2-1',
            status: 'failed',
            error: { code: 'processing_failed', message: '旧版 Excel 受密码保护' },
            updated_at: isoAt(591),
          },
          {
            id: 'bi-2-4',
            batch_id: 'batch-2',
            filename: '员工差旅与报销制度_副本.pdf',
            document_id: 'doc-handbook',
            status: 'skipped_duplicate',
            updated_at: isoAt(596),
          },
          {
            id: 'bi-2-5',
            batch_id: 'batch-2',
            filename: '2026 差旅补贴标准表.xlsx',
            document_id: 'doc-excel',
            version_id: 'ver-doc-excel-1',
            status: 'succeeded',
            updated_at: isoAt(594),
          },
        ],
        'batch-3': [
          { id: 'bi-3-1', batch_id: 'batch-3', filename: '样本1.pdf', status: 'succeeded', updated_at: isoAt(3) },
          { id: 'bi-3-2', batch_id: 'batch-3', filename: '样本2.docx', status: 'succeeded', updated_at: isoAt(2) },
          { id: 'bi-3-3', batch_id: 'batch-3', filename: '样本3.xlsx', status: 'processing', updated_at: isoAt(1) },
          { id: 'bi-3-4', batch_id: 'batch-3', filename: '样本4.md', status: 'pending', updated_at: isoAt(1) },
        ],
      };

  // 4 枚个人 MCP Token（归属具体成员 + 空间管理员可治理视图）
  const mcpTokens: McpToken[] = [
    {
      id: 'mcp-1',
      space_id: rdSpaceId,
      name: 'MyAI 主助手只读令牌',
      prefix: 'mk_mcp_a8f2',
      kb_scope: { mode: 'all', kb_ids: [] },
      tools: ['list_knowledge_bases', 'search_knowledge', 'read_source', 'read_chunk_context', 'query_graph'],
      rate_limit_per_minute: 60,
      max_response_tokens: 4000,
      status: 'active',
      expires_at: new Date(baseTs + 180 * 86400_000).toISOString(),
      last_used_at: isoAt(8),
      owner: { id: 'user-owner', display_name: '张研发', email: 'owner@example.com' },
      created_by: { id: 'user-owner', display_name: '张研发' },
      created_at: isoAt(3000),
    },
    {
      id: 'mcp-2',
      space_id: rdSpaceId,
      name: '财务制度专项查询令牌',
      prefix: 'mk_mcp_c41d',
      kb_scope: { mode: 'selected', kb_ids: [policyKbId] },
      tools: ['list_knowledge_bases', 'search_knowledge', 'read_source'],
      rate_limit_per_minute: 30,
      max_response_tokens: 2500,
      status: 'active',
      expires_at: null,
      last_used_at: isoAt(120),
      owner: { id: 'user-admin', display_name: '平台管理员', email: 'admin@example.com' },
      created_by: { id: 'user-admin', display_name: '平台管理员' },
      created_at: isoAt(2500),
    },
    {
      id: 'mcp-3',
      space_id: rdSpaceId,
      name: '已停用测试令牌',
      prefix: 'mk_mcp_0019',
      kb_scope: { mode: 'selected', kb_ids: [policyKbId] },
      tools: ['search_knowledge'],
      rate_limit_per_minute: 10,
      max_response_tokens: 1500,
      status: 'revoked',
      expires_at: null,
      last_used_at: isoAt(5000),
      owner: { id: 'user-owner', display_name: '张研发', email: 'owner@example.com' },
      created_by: { id: 'user-owner', display_name: '张研发' },
      created_at: isoAt(6000),
    },
    {
      id: 'mcp-4',
      space_id: rdSpaceId,
      name: '研发编辑个人检索令牌',
      prefix: 'mk_mcp_e504',
      kb_scope: { mode: 'selected', kb_ids: [policyKbId] },
      tools: ['list_knowledge_bases', 'search_knowledge', 'read_source'],
      rate_limit_per_minute: 30,
      max_response_tokens: 3000,
      status: 'active',
      expires_at: new Date(baseTs + 90 * 86400_000).toISOString(),
      last_used_at: isoAt(45),
      owner: { id: 'user-editor', display_name: '李编辑', email: 'editor@example.com' },
      created_by: { id: 'user-editor', display_name: '李编辑' },
      created_at: isoAt(1200),
    },
  ];

  // >=200 条审计日志
  const auditLogs: AuditLog[] = [];
  for (let i = 0; i < 210; i += 1) {
    const def = AUDIT_ACTIONS[i % AUDIT_ACTIONS.length]!;
    const isDenied = i % 19 === 0;
    const isFailed = !isDenied && i % 23 === 0;
    const isMcp = def.action === 'mcp.tool_call';
    auditLogs.push({
      id: `aud-${i + 1}`,
      at: isoAt(i * 15),
      actor: isMcp
        ? { type: 'mcp_token', id: 'mcp-1', name: 'MyAI 主助手只读令牌' }
        : { type: 'user', id: 'user-owner', name: '张研发' },
      space_id: rdSpaceId,
      kb_id: policyKbId,
      action: def.action,
      resource: isMcp
        ? { type: 'mcp_tool', id: 'mcp-1', name: 'search_knowledge' }
        : { type: 'document', id: 'doc-handbook', name: '员工差旅与报销制度.pdf' },
      result: isDenied ? 'denied' : isFailed ? 'failed' : 'success',
      ip: '10.16.8.' + String((i % 200) + 10),
      user_agent: isMcp ? 'MyAI-MCP-Client/1.0' : 'Mozilla/5.0',
      details: isDenied ? { reason: '超出令牌授权知识库范围' } : { latency_ms: 42 + (i % 120) },
    });
  }

  const health: HealthReport = {
    status: 'ok',
    checked_at: isoAt(0),
    components: [
      { name: 'api', status: 'ok', latency_ms: 4, version: 'v0.1.0' },
      { name: 'worker', status: 'ok', latency_ms: 6, version: 'v0.1.0' },
      { name: 'postgres', status: 'ok', latency_ms: 3, version: '16.6' },
      { name: 'redis', status: 'ok', latency_ms: 2, version: '7.2' },
      { name: 'opensearch', status: 'ok', latency_ms: 14, version: '2.18.0' },
      { name: 'neo4j', status: 'ok', latency_ms: 19, version: '5.26.0' },
      { name: 'object_storage', status: 'ok', latency_ms: 11, version: 'MinIO' },
      { name: 'parser_light', status: 'ok', latency_ms: 16, version: 'py-3.12' },
      { name: 'parser_heavy', status: 'ok', latency_ms: 28, version: 'py-3.12+ocr' },
    ],
    queues: [
      { name: 'ingest:light', pending: 2, active: 1, failed_24h: 0, oldest_pending_age_s: 4 },
      { name: 'ingest:heavy', pending: 1, active: 1, failed_24h: 2, oldest_pending_age_s: 38 },
      { name: 'index:project', pending: 0, active: 0, failed_24h: 0, oldest_pending_age_s: 0 },
      { name: 'graph:extract', pending: 1, active: 0, failed_24h: 1, oldest_pending_age_s: 12 },
    ],
    metrics: {
      ingest_success_rate_24h: 0.964,
      search_p95_ms_1h: 148,
      mcp_calls_1h: 312,
    },
  };

  const parserSettings: ParserSettings = {
    active_mode: 'grpc_v1',
    settings_version: 1,
    updated_at: isoAt(0),
    available_modes: [
      { id: 'grpc_v1', display_name: 'Python gRPC 解析', available: true, status: 'ready' },
      { id: 'opensandbox_v1', display_name: 'OpenSandbox 沙盒解析', available: true, status: 'ready' },
    ],
  };

  const capabilities: Capabilities = {
    upload: {
      max_file_bytes: 16 * 1024 * 1024,
      allowed_extensions: ['pdf', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'md', 'txt', 'html'],
      max_files_per_batch: 20,
      max_concurrent_uploads: 3,
    },
    text_import: { max_chars: 200_000 },
    url_import: { enabled: true, max_bytes: 16 * 1024 * 1024, max_url_length: 2048 },
    metadata: {
      max_fields_per_kb: 20,
      max_attrs_per_doc: 20,
      max_value_length: 256,
      max_tags_per_doc: 10,
    },
    invitation: { expires_in_hours: 72 },
    password_policy: { min_length: 10, require_classes: 3 },
    features: {
      auth: true,
      spaces: true,
      members: true,
      kb_crud: true,
      upload: true,
      text_import: true,
      url_import: true,
      versions: true,
      reparse: true,
      withdraw: true,
      restore: true,
      retry: true,
      cancel: true,
      chunk_edit: true,
      chunk_toggle: true,
      ir_preview: true,
      pdf_preview: true,
      batches: true,
      metadata_schema: true,
      search: true,
      rerank: true,
      graph: true,
      mcp_tokens: true,
      byok: true,
      audit: true,
      platform_admin: true,
      password_reset: true,
      invite_email: false,
    },
    mcp: {
      tools: MCP_TOOL_DEFS,
      endpoint_url: 'https://knowledge.example.internal/mcp',
      max_rate_limit_per_minute: 120,
      max_response_tokens: 8000,
    },
  };

  const runtimeConfig: RuntimeConfig = {
    upload: {
      max_file_bytes: 64 * 1024 * 1024,
      legacy_max_file_bytes: 16 * 1024 * 1024,
      resumable: true,
      part_bytes: 8 * 1024 * 1024,
      parallel_parts: 3,
      session_ttl_hours: 24,
      max_files_per_batch: 20,
      max_concurrent_uploads: 2,
    },
    url_import: {
      enabled: true,
      max_file_bytes: 64 * 1024 * 1024,
      max_html_bytes: 4 * 1024 * 1024,
      max_url_length: 2048,
      fetch_timeout_seconds: 40,
      max_redirects: 3,
      allowed_ports: [80, 443],
      ssrf_protection: true,
    },
    parser: {
      grpc_enabled: true,
      opensandbox_configured: true,
      opensandbox_protocol: 'http',
      opensandbox_image: 'ghcr.io/example/myai-knowledge-parser:main',
      opensandbox_task: '/app/parser_worker/sandbox_task.py',
      opensandbox_timeout_seconds: 60,
      opensandbox_memory_mb: 512,
      opensandbox_cpu_count: 1,
    },
    search: {
      bm25_enabled: true,
      bm25_index: 'bm25_chunks_cjk_v1_g1',
      vector_enabled: false,
      graph_enabled: false,
    },
    object_storage: {
      configured: true,
      tls: true,
      bucket: 'knowledge',
      region: 'us-east-1',
    },
    queue: {
      concurrency: 2,
      names: ['knowledge-ingest', 'knowledge-documents', 'knowledge-publications'],
    },
  };

  return {
    users,
    memberships,
    invitations,
    apiTokens,
    spaces,
    spaceSettings,
    kbs,
    kbAccessGrants,
    kbSettings,
    metadataSchemas,
    documents,
    versions,
    attempts,
    chunks,
    chunkRevisions,
    irs,
    batches,
    batchItems,
    entities: { 'kb-policy': entitiesList },
    relations: { 'kb-policy': relationsList },
    entityEvidence,
    relationEvidence,
    graphStats,
    mcpTokens,
    endpoints,
    egressPolicies,
    credentials,
    auditLogs,
    auditActions: AUDIT_ACTIONS,
    health,
    runtimeConfig,
    parserSettings,
    capabilities,
    simMeta: {},
    // 浏览器初次打开默认未登录；hybrid/test 按需登录或由测例控制
    currentUserId: isHybrid ? 'user-admin' : null,
    passwordResetTokens: {},
  };
}
