import { ArrowLeftOutlined, BookOutlined, LockOutlined } from '@ant-design/icons';
import { Alert, Button, Card, Skeleton, Space, Tabs, Tag, Typography } from 'antd';
import { Outlet, useLocation, useNavigate, useParams } from 'react-router';
import { ApiError } from '@/api';
import { ErrorState } from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb, useCurrentKbManagement } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';

export function KbLayout() {
  const navigate = useNavigate();
  const location = useLocation();
  const { spaceId = '', kbId = '' } = useParams();
  const can = usePermission();
  const features = useCapabilities().data?.features;
  const activeTab = location.pathname.split('/').filter(Boolean)[4] ?? 'overview';
  const accessPage = activeTab === 'access';
  const canManage = can('kb.manage_access');
  // 1. 授权页只请求管理信息；内容路由始终使用普通详情接口做前置确认。
  const content = useCurrentKb(!accessPage);
  const management = useCurrentKbManagement(accessPage && canManage);
  const current = accessPage ? management : content;
  const kb = current.data;
  const tabItems = [];
  if (kb?.access.can_read_content) {
    tabItems.push({ key: 'overview', label: '概览' });
    if (can('doc.view')) tabItems.push({ key: 'documents', label: '文档' });
    if (can('batch.view')) tabItems.push({ key: 'batches', label: '批次' });
    if (can('search.debug')) tabItems.push({ key: 'search', label: '检索调试' });
    if (can('graph.view')) tabItems.push({ key: 'graph', label: '图谱' });
    if (features?.metadata_schema) tabItems.push({ key: 'schema', label: '元数据字段' });
    if (can('kb.update_settings')) tabItems.push({ key: 'settings', label: '设置' });
  }
  if (canManage) tabItems.push({ key: 'access', label: '访问授权' });
  const back = <Button onClick={() => navigate(`/s/${spaceId}/kb`)}>返回知识库列表</Button>;
  if (accessPage && !canManage)
    return (
      <Space direction="vertical">
        <Alert type="error" title="没有管理授权的权限" />
        {back}
      </Space>
    );
  if (current.isError) {
    return (
      <Space direction="vertical">
        <ErrorState error={current.error} onRetry={() => void current.refetch()} />
        <Space>
          {back}
          {!accessPage &&
            canManage &&
            current.error instanceof ApiError &&
            current.error.status === 404 && (
              <Button onClick={() => navigate(`/s/${spaceId}/kb/${kbId}/access`)}>
                查看访问授权
              </Button>
            )}
        </Space>
      </Space>
    );
  }
  if (!kb) return <Skeleton active />;
  const activeEnabled = tabItems.some((tab) => tab.key === activeTab);
  const stats = !accessPage ? content.data?.stats : undefined;

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card className="mk-kb-header-card" styles={{ body: { paddingBottom: 0 } }}>
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            flexWrap: 'wrap',
            gap: 12,
            marginBottom: 8,
          }}
        >
          <Space size={12}>
            <Button
              type="text"
              icon={<ArrowLeftOutlined />}
              onClick={() => navigate(`/s/${spaceId}/kb`)}
            >
              知识库列表
            </Button>
            <span
              style={{
                width: 30,
                height: 30,
                border: '1px solid #1e1e1e',
                display: 'inline-flex',
                alignItems: 'center',
                justifyContent: 'center',
                background: '#f386a1',
                color: '#1e1e1e',
                fontSize: 15,
              }}
            >
              <BookOutlined />
            </span>
            <Typography.Title level={4} style={{ margin: 0, letterSpacing: '-0.01em' }}>
              {kb?.name ?? kbId}
            </Typography.Title>
            {kb?.visibility === 'restricted' ? (
              <Tag color="magenta" icon={<LockOutlined />}>
                受限库
              </Tag>
            ) : kb ? (
              <Tag>空间成员可见</Tag>
            ) : null}
            {kb?.status === 'archived' && <Tag>已归档</Tag>}
          </Space>

          {stats && can('doc.view') && (
            <Space size={8}>
              <Tag
                color="success"
                style={{ cursor: 'pointer' }}
                onClick={() =>
                  navigate(`/s/${spaceId}/kb/${kbId}/documents?publish_state=published`)
                }
              >
                生效 {stats.published_documents} 篇
              </Tag>
              {stats.processing > 0 && (
                <Tag
                  color="processing"
                  style={{ cursor: 'pointer' }}
                  onClick={() =>
                    navigate(`/s/${spaceId}/kb/${kbId}/documents?processing_status=processing`)
                  }
                >
                  处理中 {stats.processing}
                </Tag>
              )}
              {stats.failed > 0 && (
                <Tag
                  color="error"
                  style={{ cursor: 'pointer' }}
                  onClick={() =>
                    navigate(`/s/${spaceId}/kb/${kbId}/documents?processing_status=failed`)
                  }
                >
                  失败 {stats.failed}
                </Tag>
              )}
            </Space>
          )}
        </div>

        <Tabs
          activeKey={activeTab}
          items={tabItems}
          onChange={(key) => navigate(`/s/${spaceId}/kb/${kbId}/${key}`)}
          style={{ marginBottom: 0 }}
        />
      </Card>

      {activeEnabled ? (
        <div key={location.pathname} className="mk-page-enter">
          <Outlet />
        </div>
      ) : (
        <Alert type="info" showIcon title="当前功能暂不可用" />
      )}
    </Space>
  );
}
