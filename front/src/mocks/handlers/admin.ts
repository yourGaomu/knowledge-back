import { http } from 'msw';
import type { ModelEndpointInput, PlatformRole, SpaceRole } from '@/api/types';
import { saveMockDb } from '../db';
import {
  appendAudit,
  errJson,
  genId,
  loadDb,
  okJson,
  paginate,
  readJsonBody,
  requirePlatformAdmin,
  revokeInvitationsByInviter,
} from './helpers';

export const adminHandlers = [
  http.get('/api/v1/admin/spaces', ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    let items = db.spaces.map((s) => {
      const spaceMembers = db.memberships.filter((m) => m.space_id === s.id);
      const owners = spaceMembers
        .filter((m) => m.role === 'owner')
        .map((m) => {
          const u = db.users.find((x) => x.id === m.user_id);
          return u ? { id: u.id, display_name: u.display_name, email: u.email } : null;
        })
        .filter((x): x is NonNullable<typeof x> => x !== null);
      const pendingOwnerInv =
        s.status === 'pending_owner'
          ? db.invitations.find(
              (inv) => inv.space_id === s.id && inv.role === 'owner' && inv.status === 'pending',
            )
          : undefined;
      return {
        ...s,
        member_count: spaceMembers.length,
        kb_count: db.kbs.filter((k) => k.space_id === s.id).length,
        owner: owners[0] ?? null,
        pending_owner_invitation: pendingOwnerInv
          ? {
              id: pendingOwnerInv.id,
              email: pendingOwnerInv.email,
              expires_at: pendingOwnerInv.expires_at,
            }
          : null,
      };
    });
    if (q) items = items.filter((s) => s.name.toLowerCase().includes(q));
    return okJson(paginate(items, url));
  }),

  http.post('/api/v1/admin/spaces', async ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ name: string; description?: string; owner_email: string }>(
      request,
    );
    const now = new Date().toISOString();
    const spaceId = genId('space');
    const space = {
      id: spaceId,
      name: body.name,
      description: body.description ?? '',
      status: 'pending_owner' as const,
      created_at: now,
      updated_at: now,
    };
    db.spaces.unshift(space);
    db.spaceSettings[spaceId] = {
      version: 1,
      graph_budget: { tokens_per_day: 500_000, calls_per_minute: 60, concurrency: 4 },
    };
    const tok = genId('invtok');
    const inv = {
      id: genId('inv'),
      space_id: spaceId,
      token: tok,
      email: body.owner_email.trim().toLowerCase(),
      role: 'owner' as const,
      status: 'pending' as const,
      is_initial_owner: true,
      invited_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: now,
      expires_at: new Date(Date.now() + 72 * 3600_000).toISOString(),
    };
    db.invitations.unshift(inv);
    saveMockDb(db);
    return okJson(
      {
        space: {
          ...space,
          member_count: 0,
          kb_count: 0,
          owner: null,
          pending_owner_invitation: { id: inv.id, email: inv.email, expires_at: inv.expires_at },
        },
        owner_invitation: {
          email: inv.email,
          ok: true,
          invitation: inv,
          invite_url: `http://127.0.0.1:5173/invite/${tok}`,
        },
      },
      201,
    );
  }),

  http.post('/api/v1/admin/spaces/:id/owner-invitation', async ({ params, request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const space = db.spaces.find((s) => s.id === String(params.id));
    if (!space) return errJson(404, 'not_found');
    if (space.status !== 'pending_owner') {
      return errJson(409, 'conflict', '空间已激活或已归档，不可重发首位 Owner 邀请');
    }
    const body = await readJsonBody<{ owner_email?: string }>(request);
    const email = body.owner_email?.trim().toLowerCase() ?? '';
    if (!email || !email.includes('@')) {
      return errJson(422, 'validation_failed');
    }
    // 1. Replace the previous pending link without changing the space lifecycle.
    const now = new Date().toISOString();
    for (const inv of db.invitations) {
      if (inv.space_id === space.id && inv.role === 'owner' && inv.status === 'pending') {
        inv.status = 'revoked';
        inv.revoked_reason = 'superseded';
      }
    }
    const tok = genId('invtok');
    const nextInv = {
      id: genId('inv'),
      space_id: space.id,
      token: tok,
      email,
      role: 'owner' as const,
      status: 'pending' as const,
      is_initial_owner: true,
      invited_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: now,
      expires_at: new Date(Date.now() + 72 * 3600_000).toISOString(),
    };
    db.invitations.unshift(nextInv);
    saveMockDb(db);
    return okJson({
      email: nextInv.email,
      ok: true,
      invitation: nextInv,
      invite_url: `http://127.0.0.1:5173/invite/${tok}`,
    }, 201);
  }),

  http.patch('/api/v1/admin/spaces/:id', async ({ params, request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const space = db.spaces.find((s) => s.id === String(params.id));
    if (!space) return errJson(404, 'not_found');
    const body = await readJsonBody<{ name?: string; description?: string; status?: 'active' | 'archived' }>(
      request,
    );
    if (space.status === 'pending_owner' && body.status === 'active') {
      return errJson(409, 'space_pending_owner', '待激活空间需等待首位 Owner 接受邀请后自动激活');
    }
    if (space.status === 'archived' && body.status === 'active') {
      const hasValidOwner = db.memberships.some((m) => {
        if (m.space_id !== space.id || m.role !== 'owner') return false;
        const ownerUser = db.users.find((u) => u.id === m.user_id);
        return ownerUser?.status === 'active';
      });
      if (!hasValidOwner) {
        return errJson(409, 'owner_transfer_required', '恢复空间前必须先确认存在有效的所有者');
      }
    }
    Object.assign(space, body, { updated_at: new Date().toISOString() });
    saveMockDb(db);
    const members = db.memberships.filter((m) => m.space_id === space.id);
    const owner = db.users.find((u) => u.id === members.find((m) => m.role === 'owner')?.user_id);
    return okJson({
      ...space,
      member_count: members.length,
      kb_count: db.kbs.filter((kb) => kb.space_id === space.id).length,
      owner: owner ? { id: owner.id, display_name: owner.display_name, email: owner.email } : null,
    });
  }),

  http.get('/api/v1/admin/users', ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const status = url.searchParams.get('status');
    let items = db.users.map(({ password: _pw, ...u }) => ({
      ...u,
      spaces: db.memberships
        .filter((m) => m.user_id === u.id)
        .map((m) => ({
          space_id: m.space_id,
          space_name: db.spaces.find((s) => s.id === m.space_id)?.name ?? m.space_id,
          role: m.role,
        })),
    }));
    if (q) {
      items = items.filter(
        (u) =>
          u.email.toLowerCase().includes(q) || u.display_name.toLowerCase().includes(q),
      );
    }
    if (status) items = items.filter((u) => u.status === status);
    return okJson(paginate(items, url));
  }),

  http.post('/api/v1/admin/users/invitations', async ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ email: string; space_id: string; role: SpaceRole }>(request);
    if (body.role === 'owner') {
      return errJson(409, 'conflict', '活跃空间仅允许唯一所有者；请通过空间管理创建新空间或由现 Owner 转让所有权');
    }
    const targetSpace = db.spaces.find((s) => s.id === body.space_id);
    if (!targetSpace) return errJson(404, 'not_found');
    if (targetSpace.status === 'pending_owner') {
      return errJson(409, 'space_pending_owner');
    }
    const tok = genId('invtok');
    const inv = {
      id: genId('inv'),
      space_id: body.space_id,
      token: tok,
      email: body.email.trim().toLowerCase(),
      role: body.role,
      status: 'pending' as const,
      invited_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: new Date().toISOString(),
      expires_at: new Date(Date.now() + 72 * 3600_000).toISOString(),
    };
    db.invitations.unshift(inv);
    saveMockDb(db);
    return okJson({
      email: inv.email,
      ok: true,
      invitation: inv,
      invite_url: `http://127.0.0.1:5173/invite/${tok}`,
    });
  }),

  http.patch('/api/v1/admin/users/:id', async ({ params, request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const user = db.users.find((u) => u.id === String(params.id));
    if (!user) return errJson(404, 'not_found');
    const body = await readJsonBody<{ status?: 'active' | 'disabled'; platform_role?: PlatformRole }>(
      request,
    );
    if (body.platform_role === 'none' && user.platform_role === 'platform_admin') {
      const adminCount = db.users.filter((u) => u.platform_role === 'platform_admin').length;
      if (adminCount <= 1) return errJson(409, 'last_platform_admin');
    }
    if (body.status === 'disabled') {
      const ownedActiveSpaces = db.memberships
        .filter((m) => m.user_id === user.id && m.role === 'owner')
        .map((m) => db.spaces.find((s) => s.id === m.space_id))
        .filter((s): s is NonNullable<typeof s> => Boolean(s && s.status === 'active'));
      if (ownedActiveSpaces.length > 0) {
        return errJson(409, 'owner_transfer_required', undefined, {
          details: {
            spaces: ownedActiveSpaces.map((s) => ({ id: s.id, name: s.name })),
          },
        });
      }
      revokeInvitationsByInviter(db, user.id);
      for (const tok of db.mcpTokens) {
        if (tok.owner.id === user.id && tok.status === 'active') {
          tok.status = 'revoked';
          appendAudit(db, {
            actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
            space_id: tok.space_id,
            action: 'mcp.token_revoke',
            resource: { type: 'mcp_token', id: tok.id, name: tok.name },
            result: 'success',
            details: { reason: 'user_disabled' },
          });
        }
      }
    }
    if (body.status !== undefined) user.status = body.status;
    if (body.platform_role !== undefined) user.platform_role = body.platform_role;
    saveMockDb(db);
    const { password: _pw, ...safe } = user;
    return okJson({ ...safe, spaces: [] });
  }),

  http.get('/api/v1/admin/model-endpoints', () => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    return okJson(db.endpoints);
  }),

  http.post('/api/v1/admin/model-endpoints', async ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<ModelEndpointInput>(request);
    const now = new Date().toISOString();
    let host = body.base_url;
    try {
      host = new URL(body.base_url).host;
    } catch {
      // keep raw
    }
    const ep = {
      id: genId('ep'),
      name: body.name,
      adapter: body.adapter,
      base_url: body.base_url,
      host,
      category: body.category,
      capabilities: body.capabilities,
      version: 1,
      status: body.status,
      allowed_spaces: body.allowed_spaces,
      shared_credential: body.shared_api_key
        ? { id: genId('cred'), masked_key: 'sk-sh-****' + body.shared_api_key.slice(-4) }
        : null,
      created_at: now,
      updated_at: now,
    };
    db.endpoints.unshift(ep);
    saveMockDb(db);
    return okJson(ep, 201);
  }),

  http.patch('/api/v1/admin/model-endpoints/:id', async ({ params, request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const ep = db.endpoints.find((e) => e.id === String(params.id));
    if (!ep) return errJson(404, 'not_found');
    const body = await readJsonBody<Partial<ModelEndpointInput>>(request);
    if (body.base_url && body.base_url !== ep.base_url) {
      ep.version += 1;
      try {
        ep.host = new URL(body.base_url).host;
      } catch {
        // ignore
      }
    }
    const { shared_api_key, ...rest } = body;
    Object.assign(ep, rest, { updated_at: new Date().toISOString() });
    if (shared_api_key) {
      ep.shared_credential = { id: genId('cred'), masked_key: 'sk-sh-****' + shared_api_key.slice(-4) };
    }
    saveMockDb(db);
    return okJson(ep);
  }),

  http.post('/api/v1/admin/model-endpoints/:id/test', ({ params }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const ep = db.endpoints.find((e) => e.id === String(params.id));
    if (!ep) return errJson(404, 'not_found');
    return okJson({
      ok: true,
      latency_ms: ep.category === 'internal' ? 14 : 88,
      message: '合成样例连通正常',
      checked_at: new Date().toISOString(),
    });
  }),

  http.get('/api/v1/admin/health', () => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    return okJson({ ...db.health, checked_at: new Date().toISOString() });
  }),

  http.get('/api/v1/admin/runtime-config', () => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    return okJson(db.runtimeConfig);
  }),

  http.get('/api/v1/admin/parser', () => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    return okJson(db.parserSettings);
  }),

  http.put('/api/v1/admin/parser', async ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ strategy_id: 'grpc_v1' | 'opensandbox_v1'; expected_version: number }>(request);
    if (body.expected_version !== db.parserSettings.settings_version) {
      return errJson(409, 'conflict', '解析策略配置已被其他管理员更新，请刷新后重试');
    }
    const mode = db.parserSettings.available_modes.find((item) => item.id === body.strategy_id);
    if (!mode?.available) return errJson(422, 'validation_failed', '目标解析策略当前未配置');
    db.parserSettings = {
      ...db.parserSettings,
      active_mode: body.strategy_id,
      settings_version: db.parserSettings.settings_version + 1,
      updated_at: new Date().toISOString(),
    };
    saveMockDb(db);
    return okJson(db.parserSettings);
  }),

  http.post('/api/v1/admin/parser/test', async ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ strategy_id: 'grpc_v1' | 'opensandbox_v1' }>(request);
    const mode = db.parserSettings.available_modes.find((item) => item.id === body.strategy_id);
    if (!mode?.available) return errJson(422, 'validation_failed', '目标解析策略当前未配置');
    return okJson({ ok: true, strategy_id: body.strategy_id });
  }),

  http.get('/api/v1/admin/audit-logs', ({ request }) => {
    const db = loadDb();
    const guard = requirePlatformAdmin(db);
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const spaceId = url.searchParams.get('space_id');
    const actions = url.searchParams.getAll('action');
    const results = url.searchParams.getAll('result');
    let items = db.auditLogs;
    if (spaceId) items = items.filter((l) => l.space_id === spaceId);
    if (actions.length > 0) items = items.filter((l) => actions.includes(l.action));
    if (results.length > 0) items = items.filter((l) => results.includes(l.result));
    return okJson(paginate(items, url));
  }),
];
