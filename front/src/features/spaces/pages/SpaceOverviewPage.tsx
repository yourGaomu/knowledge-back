import {
  ApiOutlined,
  ArrowRightOutlined,
  BookOutlined,
  DatabaseOutlined,
  FileDoneOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  SyncOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import { useQuery } from '@tanstack/react-query';
import { Button, Card, Col, List, Progress, Row, Skeleton, Space, Tag, Typography } from 'antd';
import { Link } from 'react-router';
import { api, apiMode, qk } from '@/api';
import { EmptyState, ErrorState, StatusTag, TimeText } from '@/components';
import { MetricCard } from '@/components/dashboard/MetricCard';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { usePermission } from '@/hooks/usePermission';
import { formatBytes } from '@/utils/format';

export default function SpaceOverviewPage() {
  const { spaceId, membership } = useCurrentSpace();
  const can = usePermission();
  const { data: caps } = useCapabilities();
  const isReal = apiMode === 'real';

  const overviewQuery = useQuery({
    queryKey: qk.spaceOverview(spaceId),
    queryFn: () => api.spacesApi.overview(spaceId),
    enabled: Boolean(spaceId),
  });

  if (overviewQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 8 }} />;
  }
  if (overviewQuery.isError) {
    return <ErrorState error={overviewQuery.error} onRetry={() => void overviewQuery.refetch()} />;
  }

  const data = overviewQuery.data!;
  const showGovernanceRow =
    !isReal || Boolean(caps?.features.byok || caps?.features.mcp_tokens);
  const showRecentRow =
    !isReal || data.recent_failures.length > 0 || data.recent_batches.length > 0;

  return (
    <Space direction="vertical" size={20} style={{ width: '100%' }}>
      <div className="mk-hero-workspace mk-brackets">
        <span className="mk-bracket tl" />
        <span className="mk-bracket tr" />
        <span className="mk-bracket bl" />
        <span className="mk-bracket br" />
        <Row gutter={[24, 18]} align="middle" style={{ position: 'relative', zIndex: 1 }}>
          <Col xs={24} lg={15}>
            <Space direction="vertical" size={8} style={{ width: '100%' }}>
              <Space size={10} wrap align="center">
                <span className="mk-inv-tag">WORKSPACE ACTIVE</span>
                {membership && <StatusTag kind="role" value={membership.role} />}
              </Space>
              <Typography.Title
                level={3}
                style={{ margin: 0, color: '#1e1e1e', letterSpacing: '-0.025em', fontSize: 28, fontWeight: 600 }}
              >
                {membership?.space.name ?? '空间概览'}
              </Typography.Title>
              <Typography.Paragraph
                style={{
                  margin: 0,
                  color: 'rgba(30, 30, 30, 0.85)',
                  fontSize: 14,
                  maxWidth: 640,
                }}
              >
                {membership?.space.description ||
                  '集中管理多格式企业文档入库、OpenSearch 双索引融合与只读 MCP 访问治理。'}
              </Typography.Paragraph>
            </Space>
          </Col>

          <Col xs={24} lg={9} style={{ display: 'flex', justifyContent: 'flex-end', flexWrap: 'wrap', gap: 10 }}>
            <Link to={`/s/${spaceId}/kb`}>
              <Button
                type="primary"
                icon={<BookOutlined />}
                style={{ height: 38, fontWeight: 600 }}
              >
                管理知识库
              </Button>
            </Link>
            {can('search.debug') && (
              <Link to={`/s/${spaceId}/search`}>
                <Button className="mk-hero-glass-btn" icon={<SearchOutlined />} style={{ height: 38 }}>
                  检索调试
                </Button>
              </Link>
            )}
            {can('mcp.view') && (
              <Link to={`/s/${spaceId}/mcp-tokens`}>
                <Button className="mk-hero-glass-btn" icon={<ApiOutlined />} style={{ height: 38 }}>
                  MCP 令牌
                </Button>
              </Link>
            )}
          </Col>
        </Row>
      </div>

      <Row gutter={[16, 16]} className="mk-stagger">
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="知识库数量"
            value={data.kb_count}
            suffix="个"
            subtitle="独立向量与元数据配置"
            icon={<BookOutlined />}
            accent="blue"
            to={`/s/${spaceId}/kb`}
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="生效发布文档"
            value={data.published_document_count}
            suffix={`/ ${data.document_count} 篇`}
            subtitle={`已撤下 ${data.withdrawn_count} 篇`}
            icon={<FileDoneOutlined />}
            accent="green"
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="队列处理 / 异常"
            value={data.processing_count}
            suffix={`处理中 · 失败 ${data.failed_count}`}
            subtitle={
              data.failed_count > 0
                ? data.recent_failures.length > 0
                  ? '下方可查看失败文档详情'
                  : '请进入知识库文档页排查异常文档'
                : '全部文档解析队列正常'
            }
            icon={data.failed_count > 0 ? <WarningOutlined /> : <SyncOutlined />}
            accent={data.failed_count > 0 ? 'red' : 'amber'}
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="知识切片总量"
            value={data.chunk_count}
            suffix="条"
            subtitle={`原始存储占用 ${formatBytes(data.storage_bytes)}`}
            icon={<DatabaseOutlined />}
            accent="purple"
          />
        </Col>
      </Row>

      {showGovernanceRow && (
        <Row gutter={[16, 16]}>
          <Col xs={24} lg={12}>
            <Card
              title={
                <Space size={8}>
                  <SafetyCertificateOutlined style={{ color: '#1e1e1e' }} />
                  <span>模型外部外发状态</span>
                </Space>
              }
              extra={
                can('model.view') && (
                  <Link to={`/s/${spaceId}/models`}>
                    策略管理 <ArrowRightOutlined />
                  </Link>
                )
              }
            >
              <Space align="center" size={12} wrap>
                <span
                  className={`mk-status-pulse ${data.egress.external_enabled ? 'is-amber' : 'is-green'}`}
                />
                <Tag color={data.egress.external_enabled ? 'orange' : 'green'} style={{ marginInlineEnd: 0 }}>
                  {data.egress.external_enabled
                    ? '已授权部分外部云端端点'
                    : '外部外发已关闭（仅内网 / 本地解析）'}
                </Tag>
              </Space>
              <Typography.Paragraph
                type="secondary"
                style={{ marginTop: 10, marginBottom: 0, fontSize: 13 }}
              >
                V1 默认严格隔离云端外发链路，启用任意外网端点均需空间管理员确认发送数据类别。
              </Typography.Paragraph>
            </Card>
          </Col>

          <Col xs={24} lg={12}>
            <Card
              title={
                <Space size={8}>
                  <ApiOutlined style={{ color: '#1e1e1e' }} />
                  <span>MCP 只读访问概览（24h）</span>
                </Space>
              }
              extra={
                can('mcp.view') && (
                  <Link to={`/s/${spaceId}/mcp-tokens`}>
                    令牌管理 <ArrowRightOutlined />
                  </Link>
                )
              }
            >
              <Row gutter={12}>
                <Col span={8}>
                  <div style={{ padding: '8px 12px', background: '#f5f5f5', border: '1px solid #1e1e1e' }}>
                    <div style={{ fontSize: 12, color: '#5a5a5a' }}>活跃令牌</div>
                    <div className="mk-tabular" style={{ fontSize: 20, fontWeight: 700, color: '#1e1e1e' }}>
                      {data.mcp.active_tokens}
                    </div>
                  </div>
                </Col>
                <Col span={8}>
                  <div style={{ padding: '8px 12px', background: '#f5f5f5', border: '1px solid #1e1e1e' }}>
                    <div style={{ fontSize: 12, color: '#5a5a5a' }}>24h 调用</div>
                    <div className="mk-tabular" style={{ fontSize: 20, fontWeight: 700, color: '#03aa5c' }}>
                      {data.mcp.calls_24h}
                    </div>
                  </div>
                </Col>
                <Col span={8}>
                  <div style={{ padding: '8px 12px', background: '#f5f5f5', border: '1px solid #1e1e1e' }}>
                    <div style={{ fontSize: 12, color: '#5a5a5a' }}>越权拒绝</div>
                    <div
                      className="mk-tabular"
                      style={{
                        fontSize: 20,
                        fontWeight: 700,
                        color: data.mcp.denied_24h > 0 ? '#d97706' : '#1e1e1e',
                      }}
                    >
                      {data.mcp.denied_24h}
                    </div>
                  </div>
                </Col>
              </Row>
            </Card>
          </Col>
        </Row>
      )}

      {showRecentRow ? (
        <Row gutter={[16, 16]}>
          <Col xs={24} lg={12}>
            <Card title="最近处理失败文档（最多 10 条）">
              {data.recent_failures.length === 0 ? (
                <EmptyState description="暂无处理失败文档" />
              ) : (
                <List
                  size="small"
                  dataSource={data.recent_failures}
                  renderItem={(item) => (
                    <List.Item className="mk-list-row">
                      <div style={{ width: '100%' }}>
                        <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                          <Link to={`/s/${spaceId}/kb/${item.kb_id}/documents/${item.document_id}?tab=timeline`}>
                            <strong>{item.title}</strong>
                          </Link>
                          <TimeText value={item.at} />
                        </div>
                        <Space size={6} style={{ marginTop: 4 }}>
                          <Tag>{item.kb_name}</Tag>
                          <Typography.Text type="danger" style={{ fontSize: 12 }}>
                            {item.error.message}
                          </Typography.Text>
                        </Space>
                      </div>
                    </List.Item>
                  )}
                />
              )}
            </Card>
          </Col>

          <Col xs={24} lg={12}>
            <Card title="最近操作批次（最多 5 条）">
              {data.recent_batches.length === 0 ? (
                <EmptyState description="暂无操作批次" />
              ) : (
                <List
                  size="small"
                  dataSource={data.recent_batches}
                  renderItem={(batch) => {
                    const pct =
                      batch.counts.total > 0
                        ? Math.round((batch.counts.succeeded / batch.counts.total) * 100)
                        : 0;
                    return (
                      <List.Item className="mk-list-row">
                        <div style={{ width: '100%' }}>
                          <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                            <Space size={6}>
                              <Link to={`/s/${spaceId}/kb/${batch.kb_id}/batches/${batch.id}`}>
                                <StatusTag kind="batch" value={batch.status} />
                              </Link>
                              <span>{batch.type}</span>
                            </Space>
                            <TimeText value={batch.created_at} />
                          </div>
                          <Progress
                            percent={pct}
                            size="small"
                            strokeColor="#1e1e1e"
                            format={() => `${batch.counts.succeeded}/${batch.counts.total}`}
                          />
                        </div>
                      </List.Item>
                    );
                  }}
                />
              )}
            </Card>
          </Col>
        </Row>
      ) : (
        <Card title="快捷入口">
          <Space wrap size={12}>
            <Link to={`/s/${spaceId}/kb`}>
              <Button type="primary" icon={<BookOutlined />}>
                进入知识库列表
              </Button>
            </Link>
            {can('search.debug') && (
              <Link to={`/s/${spaceId}/search`}>
                <Button icon={<SearchOutlined />}>前往检索调试</Button>
              </Link>
            )}
            {can('member.view') && (
              <Link to={`/s/${spaceId}/members`}>
                <Button>查看空间成员</Button>
              </Link>
            )}
          </Space>
        </Card>
      )}
    </Space>
  );
}
