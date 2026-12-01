import { describe, expect, it } from 'vitest';
import { ApiError } from '@/api/errors';
import {
  adminApi,
  auditApi,
  authApi,
  batchesApi,
  documentsApi,
  kbApi,
  mcpApi,
  membersApi,
  searchApi,
} from '@/api/services';
import { getMockDb, resetMockDb } from './db';
import { MOCK_DEFAULT_PASSWORD } from './seed';

describe('MSW mock handlers', () => {
  it('supports login and session reset', async () => {
    const me = await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    expect(me.user.email).toBe('admin@example.com');
    expect(me.memberships.length).toBeGreaterThanOrEqual(1);

    resetMockDb();
    await expect(documentsApi.list('space-rd', 'kb-policy')).rejects.toBeInstanceOf(ApiError);
  });

  it('supports search diagnostics and degradation trigger', async () => {
    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });

    const searchRes = await searchApi.debug('space-rd', {
      kb_ids: ['kb-policy'],
      query: '差旅费降级',
      top_k: 5,
      channels: { bm25: true, vector: true, graph: true },
      rerank: 'auto',
      debug: true,
    });
    expect(searchRes.diagnostics?.degraded.length).toBeGreaterThan(0);
    expect(searchRes.hits.length).toBeGreaterThan(0);
  });

  it('supports duplicate file detection on upload', async () => {
    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });

    const boundary = '----mktestboundary';
    const buildBody = (content: string) =>
      `--${boundary}\r\n` +
      `Content-Disposition: form-data; name="file"; filename="dedup.txt"\r\n` +
      `Content-Type: text/plain\r\n\r\n` +
      `${content}\r\n` +
      `--${boundary}--\r\n`;

    const first = await fetch('/api/v1/spaces/space-rd/knowledge-bases/kb-policy/documents', {
      method: 'POST',
      headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` },
      body: buildBody('hello-dedup-content'),
    });
    expect(first.status).toBe(202);
    const firstJson = (await first.json()) as { version: { processing_status: string } };
    expect(firstJson.version.processing_status).toBe('queued');

    const second = await fetch('/api/v1/spaces/space-rd/knowledge-bases/kb-policy/documents', {
      method: 'POST',
      headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` },
      body: buildBody('hello-dedup-content'),
    });
    expect(second.status).toBe(409);
    const secondJson = (await second.json()) as { error: { code: string } };
    expect(secondJson.error.code).toBe('duplicate_document');
  });

  it('maps URL imports to queued versions and keeps query parameters out of source links', async () => {
    resetMockDb();
    await authApi.login({ email: 'admin@example.com', password: MOCK_DEFAULT_PASSWORD });
    const scope = ['space-rd', 'kb-policy'] as const;
    const webpage = await documentsApi.importUrl(...scope, { url: 'https://docs.example.org/read?fixture=1#section' });
    expect(webpage.document).toMatchObject({ source_type: 'url', source_url: 'https://docs.example.org/read' });
    expect(webpage.version).toMatchObject({ filename: 'webpage.md', processing_status: 'queued' });
    const direct = await documentsApi.importUrl(...scope, { url: 'https://docs.example.org/guide.pdf' });
    expect(direct.version).toMatchObject({ filename: 'guide.pdf', format: 'pdf' });
    await expect(documentsApi.importUrl(...scope, { url: 'http://localhost/example' })).rejects.toMatchObject({ code: 'url_blocked' });
  });

  it('only retries the latest failed batch attempt and preserves the parent item', async () => {
    resetMockDb();
    await authApi.login({ email: 'admin@example.com', password: MOCK_DEFAULT_PASSWORD });
    const s = 'space-rd';
    const k = 'kb-policy';
    const batch = await batchesApi.create(s, k, { type: 'upload', total: 2 });
    const boundary = '----mkbatchboundary';
    const uploaded = await fetch(`/api/v1/spaces/${s}/knowledge-bases/${k}/documents`, {
      method: 'POST',
      headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` },
      body: `--${boundary}\r\nContent-Disposition: form-data; name="batch_id"\r\n\r\n${batch.id}\r\n` +
        `--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="fail-fixture.txt"\r\nContent-Type: text/plain\r\n\r\nsynthetic retry fixture\r\n--${boundary}--\r\n`,
    });
    expect(uploaded.status).toBe(202);
    const { version } = await uploaded.json() as { version: { id: string } };
    const db = getMockDb();
    db.simMeta[`ver:${version.id}`]!.sim_started_at -= 3500;

    const closed = await batchesApi.close(s, k, batch.id);
    expect(closed.counts).toMatchObject({ failed: 1, retryable: 1, unsubmitted: 1 });
    const child = await batchesApi.retryFailed(s, k, batch.id);
    expect(child).toMatchObject({ parent_batch_id: batch.id, counts: { total: 1, pending: 1 } });
    expect((await batchesApi.retryFailed(s, k, batch.id)).id).toBe(child.id);
    expect((await batchesApi.items(s, k, batch.id)).items[0]?.status).toBe('failed');
    expect((await batchesApi.get(s, k, batch.id)).counts.retryable).toBe(0);
  });

  it('enforces pending_owner space lifecycle, single-owner transfer, and user disable guard', async () => {
    resetMockDb();
    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });

    const created = await adminApi.createSpace({
      name: '审计试点空间',
      owner_email: 'new-owner@example.com',
    });
    expect(created.space.status).toBe('pending_owner');

    const resent = await adminApi.resendOwnerInvitation(created.space.id, 'new-owner@example.com');
    expect(resent.ok).toBe(true);
    const token = resent.invitation!.id;
    const rawToken = getMockDb().invitations.find((i) => i.id === token)!.token;

    await expect(adminApi.updateUser('user-admin', { status: 'disabled' })).rejects.toMatchObject({
      code: 'owner_transfer_required',
    });

    const transfer = await membersApi.transferOwnership('space-rd', 'user-owner');
    expect(transfer.previous_owner.role).toBe('admin');
    expect(transfer.owner.role).toBe('owner');

    await authApi.logout();
    const newOwnerMe = await authApi.acceptInvitation(rawToken, {
      display_name: '新空间负责人',
      password: MOCK_DEFAULT_PASSWORD,
    });
    expect(
      newOwnerMe.memberships.some((m) => m.space.id === created.space.id && m.role === 'owner'),
    ).toBe(true);
    expect(getMockDb().spaces.find((s) => s.id === created.space.id)?.status).toBe('active');
  });

  it('enforces admin invitation boundary and revokes pending invites when demoted', async () => {
    resetMockDb();
    await authApi.login({
      email: 'owner@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });

    await expect(
      membersApi.createInvitations('space-rd', {
        emails: ['another-admin@example.com'],
        role: 'admin',
      }),
    ).rejects.toMatchObject({ status: 403 });

    const invRes = await membersApi.createInvitations('space-rd', {
      emails: ['invitee-editor@example.com'],
      role: 'editor',
    });
    expect(invRes.results[0]?.ok).toBe(true);
    const invId = invRes.results[0]!.invitation!.id;
    const rawTok = getMockDb().invitations.find((i) => i.id === invId)!.token;

    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    await membersApi.updateRole('space-rd', 'user-owner', 'editor');

    await expect(authApi.getInvitation(rawTok)).rejects.toMatchObject({
      code: 'invitation_reissue_required',
    });
  });

  it('replaces invitation links without exposing stored secrets', async () => {
    resetMockDb();
    await authApi.login({ email: 'admin@example.com', password: MOCK_DEFAULT_PASSWORD });
    const {
      results: [issued, duplicate, alreadyMember],
    } = await membersApi.createInvitations('space-rd', {
      emails: ['new-viewer@example.com', 'NEW-VIEWER@example.com', 'editor@example.com'],
      role: 'viewer',
    });
    expect(issued?.invitation).not.toHaveProperty('token');
    expect(duplicate?.error?.code).toBe('invitation_pending');
    expect(alreadyMember?.error?.code).toBe('already_member');
    const id = issued!.invitation!.id;
    const oldToken = getMockDb().invitations.find((i) => i.id === id)!.token;
    const renewed = await membersApi.resendInvitation('space-rd', id);
    expect(renewed.invitation?.id).not.toBe(id);
    expect(renewed.invitation).not.toHaveProperty('token');
    await expect(authApi.getInvitation(oldToken)).rejects.toMatchObject({
      code: 'invitation_invalid',
    });
    const pending = await membersApi.listInvitations('space-rd', 'pending');
    expect(pending).toContainEqual(renewed.invitation);
    const history = await membersApi.listInvitations('space-rd', 'revoked');
    expect(history.find((i) => i.id === id)).toMatchObject({ status: 'revoked' });
    expect(history.find((i) => i.id === id)).not.toHaveProperty('revoked_reason');
    const nextID = renewed.invitation!.id;
    const newToken = getMockDb().invitations.find((i) => i.id === nextID)!.token;
    await membersApi.revokeInvitation('space-rd', nextID);
    await membersApi.revokeInvitation('space-rd', nextID);
    await expect(authApi.getInvitation(newToken)).rejects.toMatchObject({
      code: 'invitation_invalid',
    });
  });

  it('enforces restricted KB visibility and high-sensitivity self-grant audit', async () => {
    resetMockDb();
    await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const viewerKbs = await kbApi.list('space-rd');
    expect(viewerKbs.items.some((k) => k.id === 'kb-exec')).toBe(false);
    await expect(documentsApi.list('space-rd', 'kb-exec')).rejects.toMatchObject({
      code: 'kb_access_required',
    });

    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const ownerKbs = await kbApi.list('space-rd');
    expect(ownerKbs.items.some((k) => k.id === 'kb-exec')).toBe(false);
    await expect(kbApi.get('space-rd', 'kb-exec')).rejects.toMatchObject({ status: 404 });
    const management = await kbApi.listManagement('space-rd');
    const execKb = management.items.find((k) => k.id === 'kb-exec');
    expect(execKb?.visibility).toBe('restricted');
    expect(execKb?.access.can_read_content).toBe(false);
    expect(execKb).not.toHaveProperty('stats');
    expect(await kbApi.getManagement('space-rd', 'kb-exec')).not.toHaveProperty('readiness');
    await expect(documentsApi.list('space-rd', 'kb-exec')).rejects.toMatchObject({
      code: 'kb_access_required',
    });

    await expect(
      kbApi.upsertAccess('space-rd', 'kb-exec', 'user-admin', {
        content_access: true,
        download_original: false,
      }),
    ).rejects.toMatchObject({ code: 'self_grant_confirmation_required' });

    await kbApi.upsertAccess('space-rd', 'kb-exec', 'user-admin', {
      content_access: true,
      download_original: false,
      confirm_self_grant: true,
    });
    const execDocs = await documentsApi.list('space-rd', 'kb-exec');
    expect(execDocs.items.length).toBeGreaterThan(0);

    const audits = await auditApi.listSpaceLogs('space-rd', {
      kb_id: 'kb-exec',
      action: ['kb.access.self_grant'],
    });
    expect(audits.items.length).toBeGreaterThan(0);
    expect(await kbApi.listAccess('space-rd', 'kb-exec')).toContainEqual(
      expect.objectContaining({
        user: expect.objectContaining({ id: 'user-admin' }),
        content_access: true,
        download_original: false,
      }),
    );
    await kbApi.upsertAccess('space-rd', 'kb-exec', 'user-admin', {
      content_access: false,
      download_original: false,
    });
    await expect(kbApi.get('space-rd', 'kb-exec')).rejects.toMatchObject({ status: 404 });
  });

  it('does not grant access implicitly when changing a public KB to restricted', async () => {
    resetMockDb();
    await authApi.login({ email: 'admin@example.com', password: MOCK_DEFAULT_PASSWORD });
    const kb = await kbApi.create('space-rd', { name: '权限切换测试' });
    const restricted = await kbApi.update('space-rd', kb.id, { visibility: 'restricted' });
    expect(restricted.access.can_read_content).toBe(false);
    expect(restricted).not.toHaveProperty('stats');
    await expect(kbApi.listAccess('space-rd', kb.id)).resolves.toEqual([]);
    await expect(kbApi.get('space-rd', kb.id)).rejects.toMatchObject({ status: 404 });
  });

  it('separates derived page preview from per-KB original download for viewers', async () => {
    resetMockDb();
    await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const previewRes = await fetch(
      '/api/v1/spaces/space-rd/knowledge-bases/kb-policy/versions/ver-doc-handbook-2/preview-pages/1',
    );
    expect(previewRes.status).toBe(200);
    expect(previewRes.headers.get('content-type')).toContain('image/svg+xml');

    const deniedOriginal = await fetch(
      '/api/v1/spaces/space-rd/knowledge-bases/kb-policy/versions/ver-doc-handbook-2/original',
    );
    expect(deniedOriginal.status).toBe(403);

    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    await kbApi.upsertAccess('space-rd', 'kb-policy', 'user-viewer', {
      content_access: false,
      download_original: true,
    });

    await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const allowedOriginal = await fetch(
      '/api/v1/spaces/space-rd/knowledge-bases/kb-policy/versions/ver-doc-handbook-2/original',
    );
    expect(allowedOriginal.status).toBe(200);
  });

  it('allows personal MCP tokens for readers, restricts edits to owner, and cascades on member removal', async () => {
    resetMockDb();
    await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const created = await mcpApi.createToken('space-rd', {
      name: 'Viewer 个人只读令牌',
      expires_in_days: 30,
      kb_scope: { mode: 'selected', kb_ids: ['kb-policy'] },
      tools: ['list_knowledge_bases', 'search_knowledge'],
      rate_limit_per_minute: 20,
      max_response_tokens: 2000,
    });
    expect(created.token.owner.id).toBe('user-viewer');

    await authApi.login({
      email: 'admin@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    const allTokens = await mcpApi.listTokens('space-rd', 'all');
    expect(allTokens.some((t) => t.id === created.token.id)).toBe(true);

    await expect(
      mcpApi.updateToken('space-rd', created.token.id, { name: '越权篡改' }),
    ).rejects.toMatchObject({ status: 403 });
    await expect(mcpApi.rotateToken('space-rd', created.token.id)).rejects.toMatchObject({
      status: 403,
    });

    await membersApi.remove('space-rd', 'user-viewer');
    const afterRemove = getMockDb().mcpTokens.find((t) => t.id === created.token.id);
    expect(afterRemove?.status).toBe('revoked');
  });
});
