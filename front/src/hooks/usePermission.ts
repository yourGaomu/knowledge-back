import { useCallback } from 'react';
import type { Permission } from '@/api/types';
import { useCurrentSpace } from './useCurrentSpace';

export function usePermission(): (perm: Permission) => boolean {
  const { membership } = useCurrentSpace();
  return useCallback(
    (perm: Permission) => Boolean(membership?.permissions.includes(perm)),
    [membership],
  );
}
