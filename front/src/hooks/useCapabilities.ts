import { useQuery } from '@tanstack/react-query';
import { api, qk } from '@/api';
import { useSessionStore } from '@/stores/session';

export function useCapabilities() {
  const user = useSessionStore((s) => s.user);
  return useQuery({
    queryKey: qk.capabilities,
    queryFn: () => api.systemApi.capabilities(),
    staleTime: 10 * 60_000,
    enabled: Boolean(user),
  });
}
