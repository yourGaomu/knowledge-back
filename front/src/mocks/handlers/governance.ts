import { http, HttpResponse } from 'msw';
import type {
  EgressPolicyUpdate,
  Invitation,
  McpTokenCreateRequest,
  McpTokenUpdateRequest,
  SpaceRole,
} from '@/api/types';
import { saveMockDb } from '../db';
import type { MockInvitationRecord } from '../seed';
import {
  appendAudit,
  errJson,
  genId,
  loadDb,
  okJson,
  paginate,
  readJsonBody,
  requireSpacePerm,
  resolveKbAccess,
  revokeInvitationsByInviter,
} from './helpers';

/** Projects an invitation for the console, without its secret or internal revocation reason. */
function invitationRecord(inv: MockInvitationRecord): Invitation {
  const { id, email, role, invited_by, created_at, expires_at } = inv;
  const status = inv.status === 'pending' && Date.parse(expires_at) <= Date.now() ? 'expired' : inv.status;
  return { id, email, role, status, invited_by, created_at, expires_at };
}

/** Returns the record and the delivery link for an invitation that has just been issued. */
function issuedInvitation(inv: MockInvitationRecord, sendEmail: boolean) {
  const origin = typeof location !== 'undefined' ? location.origin : 'http://127.0.0.1:5173';
  return {
    email: inv.email,
    ok: true,
    invitation: invitationRecord(inv),
    invite_url: sendEmail ? undefined : `${origin}/invite/${inv.token}`,
  };
}

export const governanceHandlers = [
  // Members & Invitations
  http.get('/api/v1/spaces/:spaceId/members', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const q = url.searchParams.get('q')?.trim().toLowerCase() ?? '';
    const role = url.searchParams.get('role');

    let items = db.memberships
      .filter((m) => m.space_id === spaceId)
      .map((m) => {
        const user = db.users.find((u) => u.id === m.user_id);
        if (!user) return null;
        return {
          user: { id: user.id, display_name: user.display_name, email: user.email },
          role: m.role,
          joined_at: m.joined_at,
          last_active_at: m.last_active_at,
        };
      })
      .filter((m): m is NonNullable<typeof m> => m !== null);

    if (q) {
      items = items.filter(
        (m) =>
          m.user.display_name.toLowerCase().includes(q) ||
          m.user.email.toLowerCase().includes(q),
      );
    }
    if (role) items = items.filter((m) => m.role === role);
    return okJson(paginate(items, url));
  }),

  http.patch('/api/v1/spaces/:spaceId/members/:userId', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const targetUserId = String(params.userId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ role: SpaceRole }>(request);
    const membership = db.memberships.find(
      (m) => m.space_id === spaceId && m.user_id === targetUserId,
    );
    if (!membership) return errJson(404, 'not_found');
    if (membership.role === 'owner' || body.role === 'owner') {
      return errJson(409, 'owner_transfer_required', '活跃空间仅允许唯一所有者，请通过「转让所有权」操作变更 Owner');
    }
    if (guard.membership.role === 'admin' && (membership.role === 'admin' || body.role === 'admin')) {
      return errJson(403, 'forbidden', '空间管理员仅可管理编辑者（Editor）与查看者（Viewer）');
    }
    const prevRole = membership.role;
    membership.role = body.role;
    if (prevRole === 'admin' && body.role !== 'admin') {
      revokeInvitationsByInviter(db, targetUserId, spaceId);
    }
    saveMockDb(db);
    const user = db.users.find((u) => u.id === targetUserId)!;
    return okJson({
      user: { id: user.id, display_name: user.display_name, email: user.email },
      role: membership.role,
      joined_at: membership.joined_at,
      last_active_at: membership.last_active_at,
    });
  }),

  http.delete('/api/v1/spaces/:spaceId/members/:userId', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const targetUserId = String(params.userId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const membership = db.memberships.find(
      (m) => m.space_id === spaceId && m.user_id === targetUserId,
    );
    if (!membership) return errJson(404, 'not_found');
    if (membership.role === 'owner') {
      return errJson(409, 'owner_transfer_required', '无法移除空间所有者，请先转让空间所有权');
    }
    if (guard.membership.role === 'admin' && membership.role === 'admin') {
      return errJson(403, 'forbidden', '空间管理员不可移除其他管理员');
    }
    db.memberships = db.memberships.filter(
      (m) => !(m.space_id === spaceId && m.user_id === targetUserId),
    );
    for (const kb of db.kbs.filter((k) => k.space_id === spaceId)) {
      if (db.kbAccessGrants[kb.id]) {
        db.kbAccessGrants[kb.id] = db.kbAccessGrants[kb.id]!.filter(
          (g) => g.user_id !== targetUserId,
        );
      }
    }
    for (const tok of db.mcpTokens) {
      if (tok.space_id === spaceId && tok.owner.id === targetUserId && tok.status === 'active') {
        tok.status = 'revoked';
      }
    }
    revokeInvitationsByInviter(db, targetUserId, spaceId);
    const targetUser = db.users.find((u) => u.id === targetUserId);
    appendAudit(db, {
      actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
      space_id: spaceId,
      action: 'member.remove',
      resource: {
        type: 'member',
        id: targetUserId,
        name: targetUser?.display_name ?? targetUserId,
      },
      result: 'success',
    });
    saveMockDb(db);
    return new HttpResponse(null, { status: 204 });
  }),

  http.post('/api/v1/spaces/:spaceId/ownership-transfer', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    if (guard.membership.role !== 'owner') {
      return errJson(403, 'forbidden', '仅当前空间所有者可执行所有权转让');
    }
    const body = await readJsonBody<{ target_user_id: string }>(request);
    if (!body.target_user_id || body.target_user_id === guard.userId) {
      return errJson(422, 'validation_failed', '请选择空间内其他有效成员作为新所有者');
    }
    const actorMembership = db.memberships.find(
      (m) => m.space_id === spaceId && m.user_id === guard.userId,
    );
    const targetMembership = db.memberships.find(
      (m) => m.space_id === spaceId && m.user_id === body.target_user_id,
    );
    const targetUser = db.users.find((u) => u.id === body.target_user_id);
    if (!actorMembership || !targetMembership || !targetUser || targetUser.status !== 'active') {
      return errJson(404, 'not_found', '目标成员不存在或状态不可用');
    }
    actorMembership.role = 'admin';
    targetMembership.role = 'owner';
    // 1. The former Owner may still invite Editors and Viewers, but cannot invite Admins.
    revokeInvitationsByInviter(db, guard.userId, spaceId, (role) => role === 'admin');
    appendAudit(db, {
      actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
      space_id: spaceId,
      action: 'space.ownership_transfer',
      resource: { type: 'space', id: spaceId, name: guard.membership.space.name },
      result: 'success',
      details: {
        previous_owner_id: guard.userId,
        new_owner_id: targetUser.id,
        new_owner_email: targetUser.email,
      },
    });
    saveMockDb(db);
    return okJson({
      previous_owner: {
        user: { id: guard.userId, display_name: guard.me.user.display_name, email: guard.me.user.email },
        role: 'admin',
        joined_at: actorMembership.joined_at,
        last_active_at: actorMembership.last_active_at,
      },
      owner: {
        user: { id: targetUser.id, display_name: targetUser.display_name, email: targetUser.email },
        role: 'owner',
        joined_at: targetMembership.joined_at,
        last_active_at: targetMembership.last_active_at,
      },
    });
  }),

  http.get('/api/v1/spaces/:spaceId/invitations', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const status = new URL(request.url).searchParams.get('status');
    const list = db.invitations
      .filter((i) => i.space_id === spaceId && i.role !== 'owner' && (guard.membership.role === 'owner' || i.role !== 'admin'))
      .map(invitationRecord)
      .filter((i) => !status || i.status === status);
    return okJson(list);
  }),

  http.post('/api/v1/spaces/:spaceId/invitations', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{ emails: string[]; role: SpaceRole }>(request);
    if (body.role === 'owner') {
      return errJson(409, 'owner_transfer_required', '活跃空间仅允许唯一所有者，不可通过成员邀请授予 Owner 角色');
    }
    if (!['admin', 'editor', 'viewer'].includes(body.role) || !Array.isArray(body.emails) || body.emails.length < 1 || body.emails.length > 50) {
      return errJson(422, 'validation_failed');
    }
    if (guard.membership.role === 'admin' && body.role === 'admin') {
      return errJson(403, 'forbidden', '空间管理员仅可邀请编辑者与查看者');
    }
    const now = new Date().toISOString();
    const expiresAt = new Date(
      Date.now() + db.capabilities.invitation.expires_in_hours * 3600_000,
    ).toISOString();
    // 1. Bind each invitation to a normalized mailbox and reject existing members or live invitations.
    const results = body.emails.map((email) => {
      const normalized = email.trim().toLowerCase();
      if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(normalized)) {
        return { email, ok: false, error: { code: 'validation_failed', message: '邮箱格式无效' } };
      }
      const existingUser = db.users.find((u) => u.email.toLowerCase() === normalized);
      if (
        existingUser &&
        db.memberships.some((m) => m.space_id === spaceId && m.user_id === existingUser.id)
      ) {
        return {
          email: normalized,
          ok: false,
          error: { code: 'already_member', message: '该用户已是当前空间成员' },
        };
      }
      const pending = db.invitations.find((i) => i.space_id === spaceId && i.email === normalized && i.role !== 'owner' && i.status === 'pending');
      if (pending && invitationRecord(pending).status === 'pending') {
        return { email: normalized, ok: false, error: { code: 'invitation_pending', message: '该邮箱已有待接受邀请' } };
      }
      if (pending) {
        pending.status = 'revoked';
        pending.revoked_reason = 'superseded';
      }
      // 2. Store the invitation internally and return the link separately only on issue.
      const rec: MockInvitationRecord = {
        id: genId('inv'),
        space_id: spaceId,
        token: genId('invtok'),
        email: normalized,
        role: body.role,
        status: 'pending' as const,
        invited_by: { id: guard.userId, display_name: guard.me.user.display_name },
        created_at: now,
        expires_at: expiresAt,
      };
      db.invitations.unshift(rec);
      return issuedInvitation(rec, db.capabilities.features.invite_email);
    });
    saveMockDb(db);
    return okJson({ results }, 201);
  }),

  http.post('/api/v1/spaces/:spaceId/invitations/:id/resend', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const inv = db.invitations.find(
      (i) => i.space_id === spaceId && i.id === String(params.id) && i.role !== 'owner',
    );
    if (!inv) return errJson(404, 'not_found');
    if (guard.membership.role === 'admin' && inv.role === 'admin') {
      return errJson(403, 'forbidden', '空间管理员不可重发管理员级别邀请');
    }
    // 1. Replace only a pending record (which may have expired); do not reuse its ID or secret.
    if (inv.status !== 'pending') return errJson(409, 'conflict');
    const user = db.users.find((u) => u.email.toLowerCase() === inv.email);
    if (user && db.memberships.some((m) => m.user_id === user.id && m.space_id === spaceId)) {
      return errJson(409, 'already_member');
    }
    const replacement: MockInvitationRecord = {
      id: genId('inv'),
      space_id: spaceId,
      token: genId('invtok'),
      email: inv.email,
      role: inv.role,
      status: 'pending',
      invited_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: new Date().toISOString(),
      expires_at: new Date(Date.now() + db.capabilities.invitation.expires_in_hours * 3600_000).toISOString(),
    };
    // 2. Preserve the old record in history while retiring its link.
    inv.status = 'revoked';
    inv.revoked_reason = 'superseded';
    db.invitations.unshift(replacement);
    saveMockDb(db);
    return okJson(issuedInvitation(replacement, db.capabilities.features.invite_email));
  }),

  http.delete('/api/v1/spaces/:spaceId/invitations/:id', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'member.manage');
    if (guard instanceof Response) return guard;
    const inv = db.invitations.find(
      (i) => i.space_id === spaceId && i.id === String(params.id) && i.role !== 'owner',
    );
    if (!inv) return errJson(404, 'not_found');
    if (guard.membership.role === 'admin' && inv.role === 'admin') {
      return errJson(403, 'forbidden', '无权吊销该级别的邀请');
    }
    // 1. Make repeated manual revocation idempotent without modifying other historical records.
    if (inv.status === 'revoked' && inv.revoked_reason === 'manual') return new HttpResponse(null, { status: 204 });
    if (inv.status !== 'pending') return errJson(409, 'conflict');
    inv.status = 'revoked';
    inv.revoked_reason = 'manual';
    saveMockDb(db);
    return new HttpResponse(null, { status: 204 });
  }),

  // Personal MCP Tokens & Governance View
  http.get('/api/v1/spaces/:spaceId/mcp-tokens', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const scope = new URL(request.url).searchParams.get('scope');
    const canViewAll = guard.membership.permissions.includes('mcp.manage');
    const items = db.mcpTokens.filter((t) => {
      if (t.space_id !== spaceId) return false;
      if (scope === 'mine' || !canViewAll) return t.owner.id === guard.userId;
      return true;
    });
    return okJson(items);
  }),

  http.post('/api/v1/spaces/:spaceId/mcp-tokens', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<McpTokenCreateRequest>(request);
    const accessibleKbs = db.kbs.filter(
      (k) =>
        k.space_id === spaceId &&
        k.status !== 'deleting' &&
        resolveKbAccess(db, guard.userId, spaceId, k).can_read_content,
    );
    if (accessibleKbs.length === 0) {
      return errJson(403, 'kb_access_required', '当前空间暂无可读取的知识库，无法创建个人 MCP 令牌');
    }
    if (body.kb_scope.mode === 'selected') {
      const readableIds = new Set(accessibleKbs.map((k) => k.id));
      if (body.kb_scope.kb_ids.length === 0 || body.kb_scope.kb_ids.some((id) => !readableIds.has(id))) {
        return errJson(403, 'kb_access_required', '所选知识库包含未授权或不属于当前空间的知识库');
      }
    }
    const rawSecret = `mk_mcp_${Math.random().toString(36).slice(2, 20)}`;
    const ownerRef = {
      id: guard.userId,
      display_name: guard.me.user.display_name,
      email: guard.me.user.email,
    };
    const token = {
      id: genId('mcp'),
      space_id: spaceId,
      name: body.name,
      prefix: rawSecret.slice(0, 11),
      kb_scope: body.kb_scope,
      tools: body.tools,
      rate_limit_per_minute: body.rate_limit_per_minute,
      max_response_tokens: body.max_response_tokens,
      status: 'active' as const,
      expires_at: body.expires_in_days
        ? new Date(Date.now() + body.expires_in_days * 86400_000).toISOString()
        : null,
      last_used_at: null,
      owner: ownerRef,
      created_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: new Date().toISOString(),
    };
    db.mcpTokens.unshift(token);
    appendAudit(db, {
      actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
      space_id: spaceId,
      action: 'mcp.token_create',
      resource: { type: 'mcp_token', id: token.id, name: token.name },
      result: 'success',
    });
    saveMockDb(db);
    return okJson(
      { token, secret: rawSecret, endpoint_url: db.capabilities.mcp.endpoint_url },
      201,
    );
  }),

  http.patch('/api/v1/spaces/:spaceId/mcp-tokens/:id', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const tok = db.mcpTokens.find((t) => t.space_id === spaceId && t.id === String(params.id));
    if (!tok) return errJson(404, 'not_found');
    if (tok.owner.id !== guard.userId) {
      return errJson(403, 'forbidden', '仅令牌归属人可修改个人令牌配置；空间管理员可查看与吊销');
    }
    const body = await readJsonBody<McpTokenUpdateRequest>(request);
    if (body.kb_scope?.mode === 'selected') {
      const readableIds = new Set(
        db.kbs
          .filter(
            (k) =>
              k.space_id === spaceId &&
              resolveKbAccess(db, guard.userId, spaceId, k).can_read_content,
          )
          .map((k) => k.id),
      );
      if (body.kb_scope.kb_ids.some((id) => !readableIds.has(id))) {
        return errJson(403, 'kb_access_required', '所选知识库不属于当前空间或未获得访问授权');
      }
    }
    Object.assign(tok, body);
    saveMockDb(db);
    return okJson(tok);
  }),

  http.post('/api/v1/spaces/:spaceId/mcp-tokens/:id/rotate', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const tok = db.mcpTokens.find((t) => t.space_id === spaceId && t.id === String(params.id));
    if (!tok) return errJson(404, 'not_found');
    if (tok.owner.id !== guard.userId) {
      return errJson(403, 'forbidden', '仅令牌归属人可轮换自己的令牌密钥');
    }
    const rawSecret = `mk_mcp_${Math.random().toString(36).slice(2, 20)}`;
    tok.prefix = rawSecret.slice(0, 11);
    saveMockDb(db);
    return okJson({
      token: tok,
      secret: rawSecret,
      endpoint_url: db.capabilities.mcp.endpoint_url,
    });
  }),

  http.post('/api/v1/spaces/:spaceId/mcp-tokens/:id/revoke', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const tok = db.mcpTokens.find((t) => t.space_id === spaceId && t.id === String(params.id));
    if (!tok) return errJson(404, 'not_found');
    const canRevoke =
      tok.owner.id === guard.userId || guard.membership.permissions.includes('mcp.manage');
    if (!canRevoke) {
      return errJson(403, 'forbidden', '无权吊销他人令牌');
    }
    tok.status = 'revoked';
    appendAudit(db, {
      actor: { type: 'user', id: guard.userId, name: guard.me.user.display_name },
      space_id: spaceId,
      action: 'mcp.token_revoke',
      resource: { type: 'mcp_token', id: tok.id, name: tok.name },
      result: 'success',
    });
    saveMockDb(db);
    return okJson(tok);
  }),

  http.get('/api/v1/spaces/:spaceId/mcp-tokens/:id/usage', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'mcp.self_manage');
    if (guard instanceof Response) return guard;
    const tok = db.mcpTokens.find((t) => t.space_id === spaceId && t.id === String(params.id));
    if (!tok) return errJson(404, 'not_found');
    const canViewUsage =
      tok.owner.id === guard.userId || guard.membership.permissions.includes('mcp.manage');
    if (!canViewUsage) {
      return errJson(403, 'forbidden');
    }
    const window = new URL(request.url).searchParams.get('window') === '7d' ? '7d' : '24h';
    const mult = window === '7d' ? 6 : 1;
    const recent = db.auditLogs
      .filter((a) => a.space_id === spaceId && a.action === 'mcp.tool_call')
      .slice(0, 20);
    return okJson({
      window,
      calls: 142 * mult,
      errors: 2 * mult,
      denied: 3 * mult,
      rate_limited: 1 * mult,
      by_tool: {
        list_knowledge_bases: 18 * mult,
        search_knowledge: 84 * mult,
        read_source: 26 * mult,
        read_chunk_context: 9 * mult,
        query_graph: 5 * mult,
      },
      recent,
    });
  }),

  // Models & BYOK
  http.get('/api/v1/spaces/:spaceId/model-endpoints', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.view');
    if (guard instanceof Response) return guard;
    const list = db.endpoints
      .filter(
        (e) =>
          e.allowed_spaces.mode === 'all' || e.allowed_spaces.space_ids.includes(spaceId),
      )
      .map((e) => ({
        id: e.id,
        name: e.name,
        adapter: e.adapter,
        host: e.host,
        category: e.category,
        capabilities: e.capabilities,
        version: e.version,
        status: e.status,
        shared_credential_available: Boolean(e.shared_credential),
      }));
    return okJson(list);
  }),

  http.get('/api/v1/spaces/:spaceId/egress-policy', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.view');
    if (guard instanceof Response) return guard;
    return okJson(
      db.egressPolicies[spaceId] ?? {
        external_enabled: false,
        grants: [],
      },
    );
  }),

  http.put('/api/v1/spaces/:spaceId/egress-policy', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<EgressPolicyUpdate>(request);
    const next = {
      ...body,
      updated_by: { id: guard.userId, display_name: guard.me.user.display_name },
      updated_at: new Date().toISOString(),
    };
    db.egressPolicies[spaceId] = next;
    saveMockDb(db);
    return okJson(next);
  }),

  http.get('/api/v1/spaces/:spaceId/credentials', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.view');
    if (guard instanceof Response) return guard;
    const list = (db.credentials[spaceId] ?? []).map(({ secret: _s, ...c }) => c);
    return okJson(list);
  }),

  http.post('/api/v1/spaces/:spaceId/credentials', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.manage');
    if (guard instanceof Response) return guard;
    const body = await readJsonBody<{
      endpoint_id: string;
      name: string;
      api_key: string;
      verify: boolean;
    }>(request);
    const ep = db.endpoints.find((e) => e.id === body.endpoint_id);
    if (!ep) return errJson(404, 'not_found');
    const now = new Date().toISOString();
    const masked =
      body.api_key.length > 8
        ? `${body.api_key.slice(0, 4)}****${body.api_key.slice(-4)}`
        : '****';
    const rec = {
      id: genId('cred'),
      owner: 'space' as const,
      endpoint_id: ep.id,
      endpoint_name: ep.name,
      name: body.name,
      masked_key: masked,
      secret: body.api_key,
      status: 'active' as const,
      last_verified_at: body.verify ? now : null,
      last_verify: body.verify
        ? { ok: true, latency_ms: 68, message: '合成样例测试通过', checked_at: now }
        : null,
      bindings_count: 0,
      created_by: { id: guard.userId, display_name: guard.me.user.display_name },
      created_at: now,
    };
    db.credentials[spaceId] = [rec, ...(db.credentials[spaceId] ?? [])];
    saveMockDb(db);
    const { secret: _s, ...safe } = rec;
    return okJson(safe, 201);
  }),

  http.post('/api/v1/spaces/:spaceId/credentials/:id/verify', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.manage');
    if (guard instanceof Response) return guard;
    const cred = (db.credentials[spaceId] ?? []).find((c) => c.id === String(params.id));
    if (!cred) return errJson(404, 'not_found');
    const now = new Date().toISOString();
    const ok = cred.status !== 'invalid';
    const res = ok
      ? { ok: true, latency_ms: 52, message: '合成样例连通成功', checked_at: now }
      : { ok: false, code: 'credential_invalid', message: '鉴权失败（HTTP 401）', checked_at: now };
    cred.last_verified_at = now;
    cred.last_verify = res;
    saveMockDb(db);
    return okJson(res);
  }),

  http.post('/api/v1/spaces/:spaceId/credentials/:id/rotate', async ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.manage');
    if (guard instanceof Response) return guard;
    const cred = (db.credentials[spaceId] ?? []).find((c) => c.id === String(params.id));
    if (!cred) return errJson(404, 'not_found');
    const body = await readJsonBody<{ api_key: string; verify: boolean }>(request);
    const now = new Date().toISOString();
    cred.secret = body.api_key;
    cred.masked_key =
      body.api_key.length > 8
        ? `${body.api_key.slice(0, 4)}****${body.api_key.slice(-4)}`
        : '****';
    cred.status = 'active';
    cred.rotated_at = now;
    if (body.verify) {
      cred.last_verified_at = now;
      cred.last_verify = { ok: true, latency_ms: 61, message: '轮换后验证通过', checked_at: now };
    }
    saveMockDb(db);
    const { secret: _s, ...safe } = cred;
    return okJson(safe);
  }),

  http.delete('/api/v1/spaces/:spaceId/credentials/:id', ({ params }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'model.manage');
    if (guard instanceof Response) return guard;
    const cred = (db.credentials[spaceId] ?? []).find((c) => c.id === String(params.id));
    if (!cred) return errJson(404, 'not_found');
    if (cred.bindings_count > 0) {
      return errJson(409, 'credential_in_use', undefined, {
        details: { bindings: ['员工制度库'] },
      });
    }
    cred.status = 'revoked';
    saveMockDb(db);
    const { secret: _s, ...safe } = cred;
    return okJson(safe);
  }),

  // Audit
  http.get('/api/v1/spaces/:spaceId/audit-logs', ({ params, request }) => {
    const db = loadDb();
    const spaceId = String(params.spaceId);
    const guard = requireSpacePerm(db, spaceId, 'audit.view');
    if (guard instanceof Response) return guard;
    const url = new URL(request.url);
    const actions = url.searchParams.getAll('action');
    const results = url.searchParams.getAll('result');
    const actorType = url.searchParams.get('actor_type');
    const kbId = url.searchParams.get('kb_id');

    let items = db.auditLogs.filter((l) => l.space_id === spaceId);
    if (actions.length > 0) items = items.filter((l) => actions.includes(l.action));
    if (results.length > 0) items = items.filter((l) => results.includes(l.result));
    if (actorType) items = items.filter((l) => l.actor.type === actorType);
    if (kbId) items = items.filter((l) => l.kb_id === kbId);
    return okJson(paginate(items, url));
  }),

  http.get('/api/v1/audit-actions', () => {
    const db = loadDb();
    return okJson(db.auditActions);
  }),
];
