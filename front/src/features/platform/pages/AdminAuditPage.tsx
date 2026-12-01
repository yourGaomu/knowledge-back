import { useQuery } from '@tanstack/react-query';
import { Card, Select, Space, Typography } from 'antd';
import { useState } from 'react';
import { api, qk } from '@/api';
import { AuditLogTable, PageHeader } from '@/components';

export default function AdminAuditPage() {
  const [selectedSpaceId, setSelectedSpaceId] = useState<string | undefined>();

  const spacesQuery = useQuery({
    queryKey: qk.admin.spaces({ page_size: 100 }),
    queryFn: () => api.adminApi.listSpaces({ page_size: 100 }),
  });

  return (
    <div>
      <PageHeader
        title="全平台审计日志"
        subtitle="跨空间检索全部管理操作、登录/权限变更、模型端点与系统异常审计事件。"
      />

      <Card>
        <Space style={{ marginBottom: 16 }}>
          <Typography.Text type="secondary">按工作空间筛选：</Typography.Text>
          <Select
            allowClear
            placeholder="全部空间（全平台范围）"
            style={{ width: 280 }}
            loading={spacesQuery.isLoading}
            value={selectedSpaceId}
            options={(spacesQuery.data?.items ?? []).map((sp) => ({
              value: sp.id,
              label: `${sp.name} (${sp.id})`,
            }))}
            onChange={setSelectedSpaceId}
          />
        </Space>

        <AuditLogTable spaceId={selectedSpaceId} />
      </Card>
    </div>
  );
}
