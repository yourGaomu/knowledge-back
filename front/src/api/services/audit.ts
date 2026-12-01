import { http } from '../http';
import { API_PREFIX, spaceBase } from '../paths';
import type { AuditActionDef, AuditLog, AuditQuery, Page } from '../types';

export const auditApi = {
  listSpaceLogs: (spaceId: string, params?: AuditQuery) =>
    http.get<Page<AuditLog>>(`${spaceBase(spaceId)}/audit-logs`, {
      query: params ? { ...params } : undefined,
    }),

  listAdminLogs: (params?: AuditQuery & { space_id?: string }) =>
    http.get<Page<AuditLog>>(`${API_PREFIX}/admin/audit-logs`, {
      query: params ? { ...params } : undefined,
    }),

  listActions: () => http.get<AuditActionDef[]>(`${API_PREFIX}/audit-actions`),
};
