import { useQuery } from '@tanstack/react-query';
import { Card } from 'antd';
import { api, qk } from '@/api';
import { AuditLogTable, PageHeader } from '@/components';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';

export default function SpaceAuditPage() {
  const { spaceId } = useCurrentSpace();

  const kbsQuery = useQuery({
    queryKey: qk.kbs(spaceId, { page_size: 100 }),
    queryFn: () => api.kbApi.list(spaceId, { page_size: 100 }),
    enabled: Boolean(spaceId),
  });

  return (
    <div>
      <PageHeader
        title="空间审计日志"
        subtitle="记录当前空间内的文档操作、检索调试、MCP 调用与安全策略变更，支持按时间与动作组合过滤。"
      />
      <Card>
        <AuditLogTable spaceId={spaceId} kbs={kbsQuery.data?.items} />
      </Card>
    </div>
  );
}
