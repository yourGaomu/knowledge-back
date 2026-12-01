import { useQuery } from '@tanstack/react-query';
import { useParams } from 'react-router';
import { api, qk } from '@/api';

export function useCurrentKb(enabled = true) {
  const { spaceId = '', kbId = '' } = useParams();
  const query = useQuery({
    queryKey: qk.kb(spaceId, kbId),
    queryFn: () => api.kbApi.get(spaceId, kbId),
    enabled: enabled && Boolean(spaceId && kbId),
  });
  return { spaceId, kbId, ...query };
}

// useCurrentKbManagement 只请求当前路由对应的管理摘要，不混用普通详情缓存。
export function useCurrentKbManagement(enabled = true) {
  const { spaceId = '', kbId = '' } = useParams();
  const query = useQuery({
    queryKey: qk.kbManagement(spaceId, kbId),
    queryFn: () => api.kbApi.getManagement(spaceId, kbId),
    enabled: enabled && Boolean(spaceId && kbId),
  });
  return { spaceId, kbId, ...query };
}
