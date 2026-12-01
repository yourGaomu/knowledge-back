import { http } from '../http';
import { API_PREFIX, seg } from '../paths';
import type { ApiToken, ApiTokenSecret, InvitationPublic, Me, User } from '../types';

export const authApi = {
  login: (body: { email: string; password: string }) =>
    http.post<Me>(`${API_PREFIX}/auth/login`, { body, skipAuthRedirect: true }),
  logout: () => http.post<void>(`${API_PREFIX}/auth/logout`),
  me: () => http.get<Me>(`${API_PREFIX}/auth/me`, { skipAuthRedirect: true }),
  getInvitation: (token: string) =>
    http.get<InvitationPublic>(`${API_PREFIX}/invitations/${seg(token)}`, {
      skipAuthRedirect: true,
    }),
  acceptInvitation: (
    token: string,
    body: { display_name?: string; password?: string },
  ) =>
    http.post<Me>(`${API_PREFIX}/invitations/${seg(token)}/accept`, {
      body,
      skipAuthRedirect: true,
    }),
  forgotPassword: (body: { email: string }) =>
    http.post<void>(`${API_PREFIX}/auth/password/forgot`, {
      body,
      skipAuthRedirect: true,
    }),
  resetPassword: (body: { token: string; password: string }) =>
    http.post<void>(`${API_PREFIX}/auth/password/reset`, {
      body,
      skipAuthRedirect: true,
    }),
  updateProfile: (body: { display_name: string }) =>
    http.patch<User>(`${API_PREFIX}/me`, { body }),
  changePassword: (body: { current_password: string; new_password: string }) =>
    http.post<void>(`${API_PREFIX}/me/password`, { body }),
  listApiTokens: () => http.get<ApiToken[]>(`${API_PREFIX}/me/api-tokens`),
  createApiToken: (body: { name: string; expires_in_days: number | null }) =>
    http.post<ApiTokenSecret>(`${API_PREFIX}/me/api-tokens`, { body }),
  revokeApiToken: (id: string) =>
    http.del<void>(`${API_PREFIX}/me/api-tokens/${seg(id)}`),
};
