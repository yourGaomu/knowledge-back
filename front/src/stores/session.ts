import { create } from 'zustand';
import type { Me, Membership, User } from '@/api/types';

interface SessionState {
  user: User | null;
  memberships: Membership[];
  csrfToken?: string;
  hydrated: boolean;
  setSession: (me: Me) => void;
  clearSession: () => void;
  setHydrated: (value: boolean) => void;
  getMembership: (spaceId: string | undefined) => Membership | undefined;
}

export const useSessionStore = create<SessionState>((set, get) => ({
  user: null,
  memberships: [],
  csrfToken: undefined,
  hydrated: false,
  setSession: (me) =>
    set({
      user: me.user,
      memberships: me.memberships,
      csrfToken: me.csrf_token,
      hydrated: true,
    }),
  clearSession: () =>
    set({
      user: null,
      memberships: [],
      csrfToken: undefined,
      hydrated: true,
    }),
  setHydrated: (hydrated) => set({ hydrated }),
  getMembership: (spaceId) => {
    if (!spaceId) return undefined;
    return get().memberships.find((m) => m.space.id === spaceId);
  },
}));
