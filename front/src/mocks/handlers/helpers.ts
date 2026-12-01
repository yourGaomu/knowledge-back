import { HttpResponse } from 'msw';
import type {
  AuditLog,
  ErrorCode,
  KbAccess,
  KnowledgeBase,
  Me,
  Membership,
  Page,
  Permission,
} from '@/api/types';
import { DEFAULT_ERROR_MESSAGES } from '@/api/errors';
import { getMockDb, saveMockDb, type MockDatabase } from '../db';
import { ROLE_PERMISSIONS } from '../permissions';
import { advanceSimulations } from '../simulate';

export function genId(prefix: string): string {
  return `${prefix}-${Math.random().toString(36).slice(2, 10)}`;
}

export function reqId(): string {
  return `req-${Math.random().toString(36).slice(2, 10)}`;
}

export function okJson(data: unknown, status = 200): Response {
  return HttpResponse.json(data as Record<string, unknown>, {
    status,
    headers: { 'X-Request-Id': reqId() },
  });
}

export function errJson(
  status: number,
  code: ErrorCode,
  message?: string,
  extra?: { field_errors?: Record<string, string>; details?: Record<string, unknown> },
  headers?: Record<string, string>,
): Response {
  const id = reqId();
  return HttpResponse.json(
    {
      error: {
        code,
        message: message ?? DEFAULT_ERROR_MESSAGES[code],
        ...(extra?.field_errors ? { field_errors: extra.field_errors } : {}),
        ...(extra?.details ? { details: extra.details } : {}),
        request_id: id,
      },
    },
    {
      status,
      headers: { 'X-Request-Id': id, ...headers },
    },
  );
}

export function paginate<T>(items: T[], url: URL): Page<T> {
  const cursor = Number(url.searchParams.get('cursor') ?? '0') || 0;
  const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('page_size') ?? '20') || 20));
  const slice = items.slice(cursor, cursor + pageSize);
  const nextCursor = cursor + pageSize < items.length ? String(cursor + pageSize) : null;
  return { items: slice, next_cursor: nextCursor, total: items.length };
}

export function loadDb(): MockDatabase {
  const db = getMockDb();
  advanceSimulations(db);
  return db;
}

export function buildMe(db: MockDatabase, userId: string): Me | null {
  const user = db.users.find((u) => u.id === userId);
  if (!user) return null;
  const { password: _pw, ...safeUser } = user;
  const memberships = db.memberships
    .filter((m) => m.user_id === userId)
    .map((m) => {
      const space = db.spaces.find((s) => s.id === m.space_id);
      if (!space || space.status === 'pending_owner') return null;
      return {
        space: {
          id: space.id,
          name: space.name,
          description: space.description,
          status: space.status,
        },
        role: m.role,
        permissions: ROLE_PERMISSIONS[m.role],
      };
    })
    .filter((item): item is NonNullable<typeof item> => item !== null);

  return {
    user: safeUser,
    memberships,
    csrf_token: `mock-csrf-${user.id}`,
  };
}

export function requireAuth(
  db: MockDatabase,
): { userId: string; me: Me } | Response {
  if (!db.currentUserId) {
    return errJson(401, 'unauthenticated');
  }
  const me = buildMe(db, db.currentUserId);
  if (!me || me.user.status === 'disabled') {
    db.currentUserId = null;
    saveMockDb(db);
    return errJson(401, 'unauthenticated');
  }
  return { userId: me.user.id, me };
}

export interface SpaceGuardResult {
  userId: string;
  me: Me;
  membership: Membership;
}

export function requireSpacePerm(
  db: MockDatabase,
  spaceId: string,
  perm?: Permission,
): SpaceGuardResult | Response {
  const auth = requireAuth(db);
  if (auth instanceof Response) return auth;
  const space = db.spaces.find((s) => s.id === spaceId);
  if (!space) {
    return errJson(404, 'not_found');
  }
  if (space.status === 'pending_owner') {
    return errJson(409, 'space_pending_owner');
  }
  const membership = auth.me.memberships.find((m) => m.space.id === spaceId);
  if (!membership) {
    return errJson(403, 'forbidden', '没有该空间的访问权限');
  }
  if (perm && !membership.permissions.includes(perm)) {
    return errJson(403, 'forbidden');
  }
  return { ...auth, membership };
}

export function resolveKbAccess(
  db: MockDatabase,
  userId: string,
  spaceId: string,
  kb: KnowledgeBase,
): KbAccess {
  const membership = db.memberships.find(
    (m) => m.space_id === spaceId && m.user_id === userId,
  );
  if (!membership) {
    return {
      can_read_content: false,
      can_download: false,
      can_manage: false,
      granted_explicitly: false,
    };
  }
  const isManager = membership.role === 'owner' || membership.role === 'admin';
  const grant = (db.kbAccessGrants[kb.id] ?? []).find((g) => g.user_id === userId);
  const grantedExplicitly = Boolean(grant?.can_read);

  const canReadContent =
    kb.visibility === 'space_members' ? true : grantedExplicitly;

  let canDownload = false;
  if (canReadContent) {
    if (membership.role === 'viewer') {
      canDownload = Boolean(grant?.can_download);
    } else {
      canDownload = true;
    }
  }

  return {
    can_read_content: canReadContent,
    can_download: canDownload,
    can_manage: isManager,
    granted_explicitly: grantedExplicitly,
  };
}

export function enrichKb(
  db: MockDatabase,
  userId: string,
  spaceId: string,
  kb: KnowledgeBase,
): KnowledgeBase {
  return {
    ...kb,
    access: resolveKbAccess(db, userId, spaceId, kb),
  };
}

export function requireKbAccess(
  db: MockDatabase,
  spaceId: string,
  kbId: string,
  perm?: Permission,
  opts?: { requireDownload?: boolean },
): (SpaceGuardResult & { kb: KnowledgeBase; access: KbAccess }) | Response {
  const guard = requireSpacePerm(db, spaceId, perm);
  if (guard instanceof Response) return guard;
  const kb = db.kbs.find((k) => k.space_id === spaceId && k.id === kbId);
  if (!kb) return errJson(404, 'not_found');
  const access = resolveKbAccess(db, guard.userId, spaceId, kb);
  if (!access.can_read_content) {
    return errJson(403, 'kb_access_required');
  }
  if (opts?.requireDownload && !access.can_download) {
    return errJson(403, 'download_forbidden');
  }
  return { ...guard, kb, access };
}

export function appendAudit(
  db: MockDatabase,
  entry: Omit<AuditLog, 'id' | 'at'> & { at?: string },
): void {
  db.auditLogs.unshift({
    id: genId('aud'),
    at: entry.at ?? new Date().toISOString(),
    actor: entry.actor,
    space_id: entry.space_id,
    kb_id: entry.kb_id,
    action: entry.action,
    resource: entry.resource,
    result: entry.result,
    ip: entry.ip ?? '10.16.8.42',
    user_agent: entry.user_agent ?? 'MyAI-Console/1.0',
    details: entry.details,
  });
}

export function revokeInvitationsByInviter(
  db: MockDatabase,
  inviterUserId: string,
  spaceId?: string,
  predicate?: (role: string) => boolean,
): number {
  let count = 0;
  for (const inv of db.invitations) {
    if (inv.status !== 'pending' || Date.parse(inv.expires_at) <= Date.now()) continue;
    if (inv.is_initial_owner) continue;
    if (inv.invited_by.id !== inviterUserId) continue;
    if (spaceId && inv.space_id !== spaceId) continue;
    if (predicate && !predicate(inv.role)) continue;
    inv.status = 'revoked';
    inv.revoked_reason = 'inviter_permission_revoked';
    count += 1;
  }
  return count;
}

export function requirePlatformAdmin(
  db: MockDatabase,
): { userId: string; me: Me } | Response {
  const auth = requireAuth(db);
  if (auth instanceof Response) return auth;
  if (auth.me.user.platform_role !== 'platform_admin') {
    return errJson(403, 'forbidden', '需要平台管理员权限');
  }
  return auth;
}

export async function readJsonBody<T>(request: Request): Promise<T> {
  return (await request.json()) as T;
}

export interface ParsedMultipartUpload {
  filename: string;
  size: number;
  bytes: Uint8Array;
  metaRaw?: string;
  batchId?: string;
  acknowledgeManualChanges: boolean;
}

export async function parseUploadMultipart(
  request: Request,
): Promise<ParsedMultipartUpload | null> {
  if (import.meta.env.MODE !== 'test') {
    try {
      const formData = await request.formData();
      const rawFile = formData.get('file');
      if (
        rawFile &&
        typeof rawFile === 'object' &&
        'name' in rawFile &&
        'size' in rawFile &&
        'arrayBuffer' in rawFile
      ) {
        const file = rawFile as File;
        const bytes = new Uint8Array(await file.arrayBuffer());
        const metaVal = formData.get('meta');
        const batchVal = formData.get('batch_id');
        return {
          filename: file.name,
          size: file.size,
          bytes,
          metaRaw: typeof metaVal === 'string' && metaVal ? metaVal : undefined,
          batchId: typeof batchVal === 'string' && batchVal ? batchVal : undefined,
          acknowledgeManualChanges: formData.get('acknowledge_manual_changes') === 'true',
        };
      }
    } catch {
      // fall back to boundary text parser
    }
  }

  const contentType = request.headers.get('content-type') ?? '';
  const boundaryMatch = /boundary=([^;\s"]+|"[^"]+")/i.exec(contentType);
  if (!boundaryMatch || !boundaryMatch[1]) {
    return null;
  }
  const boundary = boundaryMatch[1].replace(/^"|"$/g, '');
  const rawText = await request.text();
  const segments = rawText.split(`--${boundary}`);

  let filename = '';
  let fileBytes: Uint8Array | null = null;
  let metaRaw: string | undefined;
  let batchId: string | undefined;
  let acknowledgeManualChanges = false;

  for (const seg of segments) {
    const trimmed = seg.replace(/^\r?\n/, '');
    if (!trimmed || trimmed.startsWith('--')) continue;
    const headerEnd = trimmed.indexOf('\r\n\r\n');
    const sepLen = headerEnd >= 0 ? 4 : 2;
    const splitAt = headerEnd >= 0 ? headerEnd : trimmed.indexOf('\n\n');
    if (splitAt < 0) continue;

    const headerPart = trimmed.slice(0, splitAt);
    const bodyPart = trimmed.slice(splitAt + sepLen).replace(/\r?\n$/, '');
    const nameMatch = /name="([^"]+)"/i.exec(headerPart);
    const fieldName = nameMatch?.[1];
    if (!fieldName) continue;

    if (fieldName === 'file') {
      const fnMatch = /filename="([^"]*)"/i.exec(headerPart);
      filename = fnMatch?.[1] || 'upload.bin';
      fileBytes = new TextEncoder().encode(bodyPart);
    } else if (fieldName === 'meta' && bodyPart) {
      metaRaw = bodyPart;
    } else if (fieldName === 'batch_id' && bodyPart) {
      batchId = bodyPart;
    } else if (fieldName === 'acknowledge_manual_changes') {
      acknowledgeManualChanges = bodyPart === 'true';
    }
  }

  if (!fileBytes) {
    return null;
  }

  return {
    filename,
    size: fileBytes.byteLength,
    bytes: fileBytes,
    metaRaw,
    batchId,
    acknowledgeManualChanges,
  };
}
