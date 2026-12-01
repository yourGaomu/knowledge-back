import { useParams } from 'react-router';
import type { Membership } from '@/api/types';
import { useSessionStore } from '@/stores/session';

export function useCurrentSpace(): {
  spaceId: string;
  membership: Membership | undefined;
} {
  const { spaceId = '' } = useParams();
  const membership = useSessionStore((s) => s.getMembership(spaceId));
  return { spaceId, membership };
}
