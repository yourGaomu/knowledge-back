import { http } from '../http';
import { API_PREFIX, seg } from '../paths';
import type {
  AdminSpace,
  AdminUser,
  CredentialVerifyResult,
  CursorParams,
  HealthReport,
  InvitationCreateResult,
  ModelEndpoint,
  ModelEndpointInput,
  ParserSettings,
  Page,
  PlatformRole,
  RuntimeConfig,
  SpaceRole,
} from '../types';

export const adminApi = {
  listSpaces: (params?: CursorParams & { q?: string }) =>
    http.get<Page<AdminSpace>>(`${API_PREFIX}/admin/spaces`, {
      query: params ? { ...params } : undefined,
    }),

  createSpace: (body: {
    name: string;
    description?: string;
    owner_email: string;
  }) =>
    http.post<{ space: AdminSpace; owner_invitation: InvitationCreateResult }>(
      `${API_PREFIX}/admin/spaces`,
      { body },
    ),

  /** Replaces the first Owner invite for a pending space and returns one new link for ownerEmail. */
  resendOwnerInvitation: (spaceId: string, ownerEmail: string) =>
    http.post<InvitationCreateResult>(
      `${API_PREFIX}/admin/spaces/${seg(spaceId)}/owner-invitation`,
      { body: { owner_email: ownerEmail } },
    ),

  updateSpace: (
    id: string,
    body: { name?: string; description?: string; status?: 'active' | 'archived' },
  ) => http.patch<AdminSpace>(`${API_PREFIX}/admin/spaces/${seg(id)}`, { body }),

  listUsers: (params?: CursorParams & { q?: string; status?: AdminUser['status'] }) =>
    http.get<Page<AdminUser>>(`${API_PREFIX}/admin/users`, {
      query: params ? { ...params } : undefined,
    }),

  inviteUserToSpace: (body: { email: string; space_id: string; role: SpaceRole }) =>
    http.post<InvitationCreateResult>(`${API_PREFIX}/admin/users/invitations`, { body }),

  updateUser: (
    id: string,
    body: { status?: 'active' | 'disabled'; platform_role?: PlatformRole },
  ) => http.patch<AdminUser>(`${API_PREFIX}/admin/users/${seg(id)}`, { body }),

  listEndpoints: () =>
    http.get<ModelEndpoint[]>(`${API_PREFIX}/admin/model-endpoints`),

  createEndpoint: (body: ModelEndpointInput) =>
    http.post<ModelEndpoint>(`${API_PREFIX}/admin/model-endpoints`, { body }),

  updateEndpoint: (id: string, body: Partial<ModelEndpointInput>) =>
    http.patch<ModelEndpoint>(`${API_PREFIX}/admin/model-endpoints/${seg(id)}`, {
      body,
    }),

  testEndpoint: (id: string, credentialId?: string) =>
    http.post<CredentialVerifyResult>(
      `${API_PREFIX}/admin/model-endpoints/${seg(id)}/test`,
      { body: credentialId ? { credential_id: credentialId } : {} },
    ),

  health: () => http.get<HealthReport>(`${API_PREFIX}/admin/health`),

  /** 读取平台管理员可见的脱敏实例运行配置。 */
  runtimeConfig: () => http.get<RuntimeConfig>(`${API_PREFIX}/admin/runtime-config`),

  parser: () => http.get<ParserSettings>(`${API_PREFIX}/admin/parser`),

  switchParser: (body: { strategy_id: ParserSettings['active_mode']; expected_version: number }) =>
    http.put<ParserSettings>(`${API_PREFIX}/admin/parser`, { body }),

  testParser: (strategyId: ParserSettings['active_mode']) =>
    http.post<{ ok: boolean; strategy_id: string }>(`${API_PREFIX}/admin/parser/test`, {
      body: { strategy_id: strategyId },
    }),
};
