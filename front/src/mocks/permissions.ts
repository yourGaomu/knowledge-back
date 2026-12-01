import type { Permission, SpaceRole } from '@/api/types';

const VIEWER_PERMS: Permission[] = [
  'space.view',
  'kb.view',
  'doc.view',
  'batch.view',
  'graph.view',
  'search.debug',
  'member.view',
  'mcp.view',
  'mcp.self_manage',
];

const EDITOR_PERMS: Permission[] = [
  ...VIEWER_PERMS,
  'doc.download',
  'doc.create',
  'doc.new_version',
  'doc.reparse',
  'doc.retry',
  'doc.cancel',
  'doc.edit_metadata',
  'chunk.edit',
  'chunk.toggle',
  'batch.manage',
  'graph.retry',
];

const ADMIN_PERMS: Permission[] = [
  ...EDITOR_PERMS,
  'kb.create',
  'kb.manage_access',
  'kb.update_settings',
  'kb.archive',
  'kb.delete',
  'doc.withdraw',
  'doc.restore',
  'doc.delete',
  'schema.manage',
  'member.manage',
  'mcp.manage',
  'model.view',
  'model.manage',
  'audit.view',
  'space.update',
];

export const ROLE_PERMISSIONS: Record<SpaceRole, Permission[]> = {
  owner: ADMIN_PERMS,
  admin: ADMIN_PERMS,
  editor: EDITOR_PERMS,
  viewer: VIEWER_PERMS,
};
