import { http, HttpResponse } from 'msw';
import { saveMockDb } from '../db';
import { ROLE_PERMISSIONS } from '../permissions';
import type { MockDatabase } from '../seed';
import {
  buildMe,
  errJson,
  genId,
  loadDb,
  okJson,
  readJsonBody,
  requireAuth,
} from './helpers';

/** Resolves a synthetic link, rechecking both the space state and the issuer's current role. */
function resolveInvitation(db: MockDatabase, token: string) {
  // 1. Reject expired or consumed links without exposing their records.
  const invite = db.invitations.find((i) => i.token === token);
  if (!invite || Date.parse(invite.expires_at) <= Date.now()) return errJson(410, 'invitation_invalid');
  if (invite.status === 'revoked' && invite.revoked_reason === 'inviter_permission_revoked') {
    return errJson(410, 'invitation_reissue_required');
  }
  if (invite.status !== 'pending') return errJson(410, 'invitation_invalid');
  const space = db.spaces.find((s) => s.id === invite.space_id);
  if (!space || space.status !== (invite.role === 'owner' ? 'pending_owner' : 'active')) {
    return errJson(410, 'invitation_invalid');
  }
  // 2. A platform role authorizes the initial Owner link, not ordinary membership invitations.
  const issuer = db.users.find((u) => u.id === invite.invited_by.id);
  const role = db.memberships.find((m) => m.space_id === space.id && m.user_id === issuer?.id)?.role;
  const allowed = invite.role === 'owner'
    ? issuer?.platform_role === 'platform_admin'
    : role === 'owner' || (role === 'admin' && (invite.role === 'editor' || invite.role === 'viewer'));
  if (issuer?.status !== 'active' || !allowed) return errJson(410, 'invitation_reissue_required');
  return { invite, space };
}

export const authHandlers = [
  http.post('/api/v1/auth/login', async ({ request }) => {
    const db = loadDb();
    const body = await readJsonBody<{ email: string; password: string }>(request);
    const user = db.users.find(
      (u) => u.email.toLowerCase() === body.email?.trim().toLowerCase(),
    );
    if (!user || user.password !== body.password || user.status === 'disabled') {
      return errJson(401, 'invalid_credentials');
    }
    db.currentUserId = user.id;
    user.last_login_at = new Date().toISOString();
    saveMockDb(db);
    return okJson(buildMe(db, user.id));
  }),

  http.post('/api/v1/auth/logout', () => {
    const db = loadDb();
    db.currentUserId = null;
    saveMockDb(db);
    return new HttpResponse(null, { status: 204 });
  }),

  http.get('/api/v1/auth/me', () => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    return okJson(auth.me);
  }),

  http.get('/api/v1/invitations/:token', ({ params }) => {
    const db = loadDb();
    const resolved = resolveInvitation(db, String(params.token));
    if (resolved instanceof Response) return resolved;
    const { invite: inv, space } = resolved;
    const accountExists = db.users.some(
      (u) => u.email.toLowerCase() === inv.email.toLowerCase(),
    );
    return okJson({
      email: inv.email,
      space_name: space.name,
      role: inv.role,
      inviter_name: inv.invited_by.display_name,
      expires_at: inv.expires_at,
      account_exists: accountExists,
    });
  }),

  http.post('/api/v1/invitations/:token/accept', async ({ params, request }) => {
    const body = await readJsonBody<{ display_name?: string; password?: string }>(request);
    const db = loadDb();
    // 1. Resolve the link after parsing and require a matching active session for an existing account.
    const resolved = resolveInvitation(db, String(params.token));
    if (resolved instanceof Response) return resolved;
    const { invite: inv, space } = resolved;
    let user = db.users.find((u) => u.email.toLowerCase() === inv.email.toLowerCase());

    if (user) {
      if (db.currentUserId !== user.id || user.status !== 'active') {
        return errJson(409, 'invitation_email_mismatch');
      }
    } else {
      if (!body.display_name || !body.password || body.password.length < 10) {
        return errJson(422, 'password_policy', '密码长度至少 10 位', {
          field_errors: { password: '密码不符合安全策略' },
        });
      }
      user = {
        id: genId('user'),
        email: inv.email,
        display_name: body.display_name,
        password: body.password,
        status: 'active',
        platform_role: 'none',
        created_at: new Date().toISOString(),
        last_login_at: new Date().toISOString(),
      };
      db.users.push(user);
      db.currentUserId = user.id;
    }

    // 2. Establish a new membership only; consuming a link cannot modify an existing role.
    if (db.memberships.some((m) => m.user_id === user.id && m.space_id === inv.space_id)) {
      return errJson(409, 'already_member');
    }
    db.memberships.push({
      user_id: user.id,
      space_id: inv.space_id,
      role: inv.role,
      joined_at: new Date().toISOString(),
      last_active_at: new Date().toISOString(),
    });
    if (inv.role === 'owner' && space.status === 'pending_owner') {
      space.status = 'active';
      space.updated_at = new Date().toISOString();
    }
    inv.status = 'accepted';
    saveMockDb(db);
    return okJson(buildMe(db, user.id));
  }),

  http.post('/api/v1/auth/password/forgot', async ({ request }) => {
    const db = loadDb();
    const body = await readJsonBody<{ email: string }>(request);
    const user = db.users.find((u) => u.email.toLowerCase() === body.email?.toLowerCase());
    if (user) {
      db.passwordResetTokens['mock-reset-token'] = user.id;
      saveMockDb(db);
    }
    return new HttpResponse(null, { status: 202 });
  }),

  http.post('/api/v1/auth/password/reset', async ({ request }) => {
    const db = loadDb();
    const body = await readJsonBody<{ token: string; password: string }>(request);
    const userId = db.passwordResetTokens[body.token];
    if (!userId) {
      return errJson(410, 'invitation_invalid', '重置链接无效或已过期');
    }
    if (!body.password || body.password.length < 10) {
      return errJson(422, 'password_policy');
    }
    const user = db.users.find((u) => u.id === userId);
    if (user) {
      user.password = body.password;
      delete db.passwordResetTokens[body.token];
      saveMockDb(db);
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.patch('/api/v1/me', async ({ request }) => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    const body = await readJsonBody<{ display_name: string }>(request);
    const user = db.users.find((u) => u.id === auth.userId)!;
    user.display_name = body.display_name;
    saveMockDb(db);
    const { password: _pw, ...safe } = user;
    return okJson(safe);
  }),

  http.post('/api/v1/me/password', async ({ request }) => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    const body = await readJsonBody<{ current_password: string; new_password: string }>(request);
    const user = db.users.find((u) => u.id === auth.userId)!;
    if (user.password !== body.current_password) {
      return errJson(403, 'invalid_credentials', '当前密码不正确');
    }
    user.password = body.new_password;
    saveMockDb(db);
    return new HttpResponse(null, { status: 204 });
  }),

  http.get('/api/v1/me/api-tokens', () => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    return okJson(db.apiTokens.filter((r) => r.user_id === auth.userId).map((r) => r.token));
  }),

  http.post('/api/v1/me/api-tokens', async ({ request }) => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    const body = await readJsonBody<{ name: string; expires_in_days: number | null }>(request);
    const rawSecret = `mk_api_${Math.random().toString(36).slice(2, 18)}`;
    const token = {
      id: genId('pat'),
      name: body.name,
      prefix: rawSecret.slice(0, 11),
      created_at: new Date().toISOString(),
      expires_at: body.expires_in_days
        ? new Date(Date.now() + body.expires_in_days * 86400_000).toISOString()
        : null,
      last_used_at: null,
      status: 'active' as const,
    };
    db.apiTokens.unshift({ user_id: auth.userId, token });
    saveMockDb(db);
    return okJson({ token, secret: rawSecret }, 201);
  }),

  http.delete('/api/v1/me/api-tokens/:id', ({ params }) => {
    const db = loadDb();
    const auth = requireAuth(db);
    if (auth instanceof Response) return auth;
    const rec = db.apiTokens.find(
      (r) => r.user_id === auth.userId && r.token.id === String(params.id),
    );
    if (!rec) return errJson(404, 'not_found');
    rec.token.status = 'revoked';
    saveMockDb(db);
    return new HttpResponse(null, { status: 204 });
  }),

  http.get('/api/v1/system/capabilities', () => {
    const db = loadDb();
    return okJson(db.capabilities);
  }),
];

export { ROLE_PERMISSIONS };
