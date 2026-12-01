import { http } from 'msw';
import type {
  KbAccessGrant,
  KbCreateRequest,
  KbGrantUpdate,
  KbManagementSummary,
  KbSettings,
  KbVisibility,
  KnowledgeBase,
  MetadataFieldInput,
} from '@/api/types';
import { saveMockDb } from '../db';
import {
  appendAudit,
  enrichKb,
  errJson,
  genId,
  loadDb,
  okJson,
  paginate,
  readJsonBody,
  requireKbAccess,
  requireSpacePerm,
} from './helpers';

// kbManagementSummary 只投影管理信息，不返回统计、发布序号或索引状态。
function kbManagementSummary(kb: KnowledgeBase): KbManagementSummary {
  const {
    id,
    space_id,
    name,
    description,
    tags,
    status,
    visibility,
    access,
    created_by,
    created_at,
    updated_at,
  } = kb;
  return {
    id,
    space_id,
    name,
    description,
    tags,
    status,
    visibility,
    access,
    created_by,
    created_at,
    updated_at,
  };
}

export const kbHandlers = [
  http.get('/api/v1/spaces/:spaceId/knowledge-bases', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const url = new URL(request.url);
    const management = url.searchParams.get('view') === 'management';
    const guard = requireSpacePerm(db, spaceId, management ? 'kb.manage_access' : 'kb.view');
    if (guard instanceof Response) return guard;
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const status = url.searchParams.get('status');
    const sort = url.searchParams.get('sort') ?? 'updated_at:desc';
    if (management && sort.startsWith('documents')) return errJson(422, 'validation_failed');

    let items = db.kbs
      .filter((k) => k.space_id === spaceId && k.status !== 'deleting')
      .map((k) => enrichKb(db, guard.userId, spaceId, k))
      .filter((k) => management || k.access.can_read_content);

    if (q) {
      items = items.filter(
        (k) => k.name.toLowerCase().includes(q) || k.description.toLowerCase().includes(q),
      );
    }
    if (status === 'active' || status === 'archived') {
      items = items.filter((k) => k.status === status);
    }
    items = [...items].sort((a, b) => {
      if (sort === 'name:asc') return a.name.localeCompare(b.name);
      if (!management && sort === 'documents:desc') return b.stats.documents - a.stats.documents;
      return b.updated_at.localeCompare(a.updated_at);
    });
    return okJson(
      management ? paginate(items.map(kbManagementSummary), url) : paginate(items, url),
    );
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'kb.create');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<KbCreateRequest>(request);
    if (
      db.kbs.some(
        (k) =>
          k.space_id === spaceId && k.name.trim().toLowerCase() === body.name.trim().toLowerCase(),
      )
    ) {
      return errJson(409, 'name_taken', '该空间下已存在同名知识库', {
        field_errors: { name: '知识库名称重复' },
      });
    }
    const now = new Date().toISOString();
    const kbId = genId('kb');
    const visibility: KbVisibility = body.visibility ?? 'space_members';
    const channels = {
      bm25: body.channels?.bm25 ?? true,
      vector: body.channels?.vector ?? true,
      graph: body.channels?.graph ?? false,
    };
    const kb: KnowledgeBase = {
      id: kbId,
      space_id: spaceId,
      name: body.name.trim(),
      description: body.description ?? '',
      tags: body.tags ?? [],
      status: 'active',
      visibility,
      access: {
        can_read_content: true,
        can_download: true,
        can_manage: true,
        granted_explicitly: visibility === 'restricted',
      },
      channels,
      readiness: {
        embedding_profile_configured: false,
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
      created_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: now,
      updated_at: now,
    };
    db.kbs.unshift(kb);
    if (visibility === 'restricted') {
      db.kbAccessGrants[kbId] = [
        {
          user_id: guard.userId,
          can_read: true,
          can_download: false,
          granted_by: { id: guard.userId, display_name: guard.me.user.display_name },
          granted_at: now,
        },
      ];
    }
    db.kbSettings[kbId] = {
      version: 1,
      channels,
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
      embedding: null,
      rerank: {
        enabled: false,
        binding: null,
        candidate_limit: 30,
        max_chars_per_candidate: 1000,
        timeout_ms: 2500,
      },
      graph: {
        enabled: channels.graph,
        extractor: 'rule',
        binding: null,
        entity_types: ['制度', '部门', '岗位'],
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
    db.metadataSchemas[kbId] = {
      version: 1,
      builtin: [
        { key: 'doc_type', label: '文档类型', type: 'keyword' },
        { key: 'source', label: '来源', type: 'keyword' },
        { key: 'created_date', label: '创建日期', type: 'date' },
        { key: 'effective_date', label: '生效日期', type: 'date' },
      ],
      fields: [],
    };
    saveMockDb(db);
    return okJson(enrichKb(db, guard.userId, spaceId, kb), 201);
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const management = new URL(request.url).searchParams.get('view') === 'management';
    const guard = requireSpacePerm(db, spaceId, management ? 'kb.manage_access' : 'kb.view');
    if (guard instanceof Response) return guard;
    const kb = db.kbs.find((k) => k.space_id === spaceId && k.id === String(params.kbId));
    if (!kb || kb.status === 'deleting') return errJson(404, 'not_found');
    const item = enrichKb(db, guard.userId, spaceId, kb);
    if (!management && !item.access.can_read_content) return errJson(404, 'not_found');
    return okJson(management ? kbManagementSummary(item) : item);
  }),

  http.patch('/api/v1/spaces/:spaceId/knowledge-bases/:kbId', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'kb.manage_access');
    if (guard instanceof Response) return guard;
    const kb = db.kbs.find((k) => k.space_id === spaceId && k.id === String(params.kbId));
    if (!kb || kb.status === 'deleting') return errJson(404, 'not_found');
    const body = await readJsonBody<{
      name?: string;
      description?: string;
      tags?: string[];
      visibility?: KbVisibility;
    }>(request);
    if (body.name !== undefined) {
      const name = body.name.trim();
      if (!name) return errJson(422, 'validation_failed');
      if (
        db.kbs.some(
          (entry) =>
            entry.space_id === spaceId &&
            entry.id !== kb.id &&
            entry.name.toLowerCase() === name.toLowerCase(),
        )
      )
        return errJson(409, 'name_taken');
      kb.name = name;
    }
    if (body.description !== undefined) kb.description = body.description;
    if (body.tags !== undefined) kb.tags = body.tags;
    if (body.visibility !== undefined && body.visibility !== kb.visibility) {
      const prevVis = kb.visibility;
      kb.visibility = body.visibility;
      appendAudit(db, {
        actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
        space_id: spaceId,
        kb_id: kb.id,
        action: 'kb.visibility.update',
        resource: { type: 'knowledge_base', id: kb.id, name: kb.name },
        result: 'success',
        details: { from: prevVis, to: body.visibility },
      });
    }
    kb.updated_at = new Date().toISOString();
    saveMockDb(db);
    return okJson(kbManagementSummary(enrichKb(db, guard.userId, spaceId, kb)));
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/archive', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireKbAccess(db, spaceId, String(params.kbId), 'kb.archive');
    if (guard instanceof Response) return guard;
    guard.kb.status = 'archived';
    guard.kb.updated_at = new Date().toISOString();
    saveMockDb(db);
    return okJson(enrichKb(db, guard.userId, spaceId, guard.kb));
  }),

  http.post('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/unarchive', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireKbAccess(db, spaceId, String(params.kbId), 'kb.archive');
    if (guard instanceof Response) return guard;
    guard.kb.status = 'active';
    guard.kb.updated_at = new Date().toISOString();
    saveMockDb(db);
    return okJson(enrichKb(db, guard.userId, spaceId, guard.kb));
  }),

  http.delete('/api/v1/spaces/:spaceId/knowledge-bases/:kbId', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'kb.delete');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ confirm_name?: string }>(request);
    if (body.confirm_name !== guard.kb.name) {
      return errJson(422, 'validation_failed', '请输入正确的知识库名称确认删除');
    }
    db.kbs = db.kbs.filter((k) => k.id !== kbId);
    saveMockDb(db);
    return okJson({ ...enrichKb(db, guard.userId, spaceId, guard.kb), status: 'deleting' }, 202);
  }),

  // 1. 名单只返回显式记录；可选目标从成员分页接口查询。
  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/access-grants', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireSpacePerm(db, spaceId, 'kb.manage_access');
    if (guard instanceof Response) return guard;
    const kb = db.kbs.find(
      (k) => k.space_id === spaceId && k.id === kbId && k.status !== 'deleting',
    );
    if (!kb) return errJson(404, 'not_found');
    const grants: KbAccessGrant[] = [];
    for (const rec of db.kbAccessGrants[kbId] ?? []) {
      const user = db.users.find((u) => u.id === rec.user_id && u.status === 'active');
      const member = db.memberships.find(
        (m) => m.space_id === spaceId && m.user_id === rec.user_id,
      );
      if (!user || !member || (!rec.can_read && !rec.can_download)) continue;
      grants.push({
        user: { id: user.id, display_name: user.display_name, email: user.email },
        role: member.role,
        content_access: rec.can_read,
        download_original: rec.can_download,
        granted_by: rec.granted_by,
        granted_at: rec.granted_at,
      });
    }
    return okJson(grants);
  }),

  http.put(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/access-grants/:userId',
    async ({ params, request }) => {
      const db = loadDb();
      const spaceId = String(params.spaceId);
      const kbId = String(params.kbId);
      const target = String(params.userId);
      const guard = requireSpacePerm(db, spaceId, 'kb.manage_access');
      if (guard instanceof Response) return guard;
      const kb = db.kbs.find(
        (k) => k.space_id === spaceId && k.id === kbId && k.status !== 'deleting',
      );
      const member = db.memberships.find((m) => m.space_id === spaceId && m.user_id === target);
      const user = db.users.find((u) => u.id === target && u.status === 'active');
      if (!kb || !member || !user) return errJson(404, 'not_found');

      // 2. 两项授权一起替换。完全撤销时删除记录，重复提交不新增审计。
      const body = await readJsonBody<KbGrantUpdate>(request);
      const { content_access: content, download_original: download } = body;
      if (typeof content !== 'boolean' || typeof download !== 'boolean')
        return errJson(422, 'validation_failed');
      const list = db.kbAccessGrants[kbId] ?? [];
      const existing = list.find((g) => g.user_id === target);
      const previousContent = existing?.can_read ?? false;
      const previousDownload = existing?.can_download ?? false;
      const self = target === guard.userId && content && !previousContent;
      if (self && body.confirm_self_grant !== true)
        return errJson(409, 'self_grant_confirmation_required');
      const changed = content !== previousContent || download !== previousDownload;
      if (
        changed &&
        download &&
        (member.role !== 'viewer' || (kb.visibility === 'restricted' && !content))
      )
        return errJson(422, 'validation_failed');
      const actor = { id: guard.userId, display_name: guard.me.user.display_name };
      const next = changed
        ? content || download
          ? {
              user_id: target,
              can_read: content,
              can_download: download,
              granted_by: actor,
              granted_at: new Date().toISOString(),
            }
          : undefined
        : existing;
      if (changed) {
        const others = list.filter((g) => g.user_id !== target);
        db.kbAccessGrants[kbId] = next ? [...others, next] : others;
        appendAudit(db, {
          actor: { type: 'user', id: actor.id, name: actor.display_name },
          space_id: spaceId,
          kb_id: kbId,
          action: self ? 'kb.access.self_grant' : 'kb.access.update',
          resource: { type: 'member', id: user.id, name: user.display_name },
          result: 'success',
          details: {
            content_access_before: previousContent,
            content_access_after: content,
            download_original_before: previousDownload,
            download_original_after: download,
          },
        });
        saveMockDb(db);
      }
      return okJson({
        user: { id: user.id, display_name: user.display_name, email: user.email },
        role: member.role,
        content_access: content,
        download_original: download,
        ...(next && { granted_by: next.granted_by, granted_at: next.granted_at }),
      } satisfies KbAccessGrant);
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/settings', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'kb.view');
    if (guard instanceof Response) return guard;
    const settings = db.kbSettings[String(params.kbId)];
    return settings ? okJson(settings) : errJson(404, 'not_found');
  }),

  http.put(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/settings',
    async ({ params, request }) => {
      const db = loadDb();
      const spaceId = String(params.spaceId);
      const guard = requireKbAccess(db, spaceId, String(params.kbId), 'kb.update_settings');
      if (guard instanceof Response) return guard;
      const kbId = String(params.kbId);
      const kb = db.kbs.find((k) => k.space_id === spaceId && k.id === kbId);
      const current = db.kbSettings[kbId];
      if (!kb || !current) return errJson(404, 'not_found');

      const body = await readJsonBody<KbSettings & { expected_settings_version: number }>(request);
      if (body.expected_settings_version !== current.version) {
        return errJson(409, 'stale_settings_version');
      }

      const embedChanged = JSON.stringify(current.embedding) !== JSON.stringify(body.embedding);

      const next: KbSettings = {
        ...body,
        version: current.version + 1,
        chunking: { ...body.chunking, keep_table_rows: true },
      };
      db.kbSettings[kbId] = next;
      kb.channels = { ...next.channels };
      kb.readiness.embedding_profile_configured = Boolean(next.embedding);
      kb.readiness.graph_extractor_configured = next.graph.enabled;
      kb.updated_at = new Date().toISOString();
      saveMockDb(db);

      const reindexJob = embedChanged
        ? {
            id: genId('reindex'),
            kb_id: kbId,
            status: 'running' as const,
            reason: 'embedding_profile_changed' as const,
            progress: { total_chunks: kb.stats.chunks || 20, done_chunks: 0 },
            started_at: new Date().toISOString(),
          }
        : null;

      return okJson({ settings: next, reindex_job: reindexJob, warnings: [] });
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/reindex-jobs/:jobId', ({ params }) => {
    const db = loadDb();
    const guard = requireKbAccess(db, String(params.spaceId), String(params.kbId), 'kb.view');
    if (guard instanceof Response) return guard;
    return okJson({
      id: String(params.jobId),
      kb_id: String(params.kbId),
      status: 'completed',
      reason: 'embedding_profile_changed',
      progress: { total_chunks: 100, done_chunks: 100 },
      started_at: new Date(Date.now() - 5000).toISOString(),
      finished_at: new Date().toISOString(),
    });
  }),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/metadata-fields', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, spaceId, kbId, 'kb.view');
    if (guard instanceof Response) return guard;
    const schema = db.metadataSchemas[kbId];
    return schema ? okJson(schema) : errJson(404, 'not_found');
  }),

  http.put(
    '/api/v1/spaces/:spaceId/knowledge-bases/:kbId/metadata-fields',
    async ({ params, request }) => {
      const db = loadDb();
      const kbId = String(params.kbId);
      const guard = requireKbAccess(db, String(params.spaceId), kbId, 'schema.manage');
      if (guard instanceof Response) return guard;
      const schema = db.metadataSchemas[kbId];
      if (!schema) return errJson(404, 'not_found');
      const body = await readJsonBody<{
        fields: MetadataFieldInput[];
        expected_schema_version: number;
      }>(request);
      if (body.expected_schema_version !== schema.version) {
        return errJson(409, 'stale_schema_version');
      }
      if (body.fields.length > db.capabilities.metadata.max_fields_per_kb) {
        return errJson(422, 'metadata_limit_exceeded');
      }
      const existingCreated = new Map(schema.fields.map((f) => [f.key, f.created_at]));
      const now = new Date().toISOString();
      schema.version += 1;
      schema.fields = body.fields.map((f) => ({
        ...f,
        created_at: existingCreated.get(f.key) ?? now,
      }));
      saveMockDb(db);
      return okJson(schema);
    },
  ),

  http.get('/api/v1/spaces/:spaceId/knowledge-bases/:kbId/tags', ({ params, request }) => {
    const db = loadDb();
    const kbId = String(params.kbId);
    const guard = requireKbAccess(db, String(params.spaceId), kbId, 'kb.view');
    if (guard instanceof Response) return guard;
    const q = new URL(request.url).searchParams.get('q')?.trim().toLowerCase() ?? '';
    const counts = new Map<string, number>();
    for (const d of db.documents) {
      if (d.kb_id !== kbId) continue;
      for (const tag of d.tags) {
        counts.set(tag, (counts.get(tag) ?? 0) + 1);
      }
    }
    const tags = Array.from(counts.entries())
      .map(([name, count]) => ({ name, count }))
      .filter((t) => !q || t.name.toLowerCase().includes(q))
      .sort((a, b) => b.count - a.count);
    return okJson({ tags });
  }),
];
