import {
  CheckCircleOutlined,
  DatabaseOutlined,
  DeploymentUnitOutlined,
  ExclamationCircleOutlined,
  FileDoneOutlined,
  NumberOutlined,
} from '@ant-design/icons';
import { useQuery } from '@tanstack/react-query';
import {
  Alert,
  Button,
  Card,
  Col,
  Descriptions,
  List,
  Row,
  Skeleton,
  Space,
  Tag,
  Typography,
} from 'antd';
import { Link } from 'react-router';
import { api, qk } from '@/api';
import { EmptyState, ErrorState, StatusTag } from '@/components';
import { MetricCard } from '@/components/dashboard/MetricCard';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';
import { formatBytes } from '@/utils/format';

export default function KbOverviewPage() {
  const { spaceId, kbId, data: kb, isLoading, isError, error, refetch } = useCurrentKb();
  const can = usePermission();
  const { data: caps } = useCapabilities();
  const documentsEnabled = can('doc.view');
  const canSettings = can('kb.update_settings');
  const graphEnabled = Boolean(caps?.features.graph);

  const settingsQuery = useQuery({
    queryKey: qk.kbSettings(spaceId, kbId),
    queryFn: () => api.kbApi.getSettings(spaceId, kbId),
    enabled: Boolean(spaceId && kbId) && documentsEnabled && canSettings,
  });

  const failedDocsQuery = useQuery({
    queryKey: qk.documents(spaceId, kbId, { processing_status: ['failed'], page_size: 5 }),
    queryFn: () =>
      api.documentsApi.list(spaceId, kbId, { processing_status: ['failed'], page_size: 5 }),
    enabled: Boolean(spaceId && kbId) && documentsEnabled,
  });

  if (isLoading) {
    return <Skeleton active paragraph={{ rows: 6 }} />;
  }
  if (isError || !kb) {
    return <ErrorState error={error} onRetry={() => void refetch()} />;
  }

  if (!documentsEnabled || !can('search.debug')) {
    return (
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Alert
          type="info"
          showIcon
          title={documentsEnabled ? '检索尚未接入' : '文档入库与检索尚未接入'}
        />
        <Descriptions>
          <Descriptions.Item label="描述">{kb.description || '无'}</Descriptions.Item>
          <Descriptions.Item label="状态">
            <StatusTag kind="kb" value={kb.status} />
          </Descriptions.Item>
          {documentsEnabled && (
            <Descriptions.Item label="文档">
              <Link to={`/s/${spaceId}/kb/${kbId}/documents`}>
                {kb.stats.documents} 篇 · 查看列表
              </Link>
            </Descriptions.Item>
          )}
          <Descriptions.Item label="可见性">
            {kb.visibility === 'restricted' ? '受限' : '空间成员可见'}
          </Descriptions.Item>
        </Descriptions>
      </Space>
    );
  }

  const settings = settingsQuery.data;
  const checklist: Array<{
    label: string;
    ok: boolean;
    actionTo?: string;
    actionText?: string;
  }> = [
    ...(kb.channels.vector
      ? [
          {
            label: '向量检索 Embedding Profile',
            ok: kb.readiness.embedding_profile_configured,
            ...(canSettings
              ? {
                  actionTo: `/s/${spaceId}/kb/${kbId}/settings`,
                  actionText: '前往配置',
                }
              : {}),
          },
        ]
      : []),
    ...(kb.channels.graph
      ? [
          {
            label: '图谱抽取器（Neo4j）',
            ok: kb.readiness.graph_extractor_configured,
            ...(canSettings
              ? {
                  actionTo: `/s/${spaceId}/kb/${kbId}/settings`,
                  actionText: '前往配置',
                }
              : {}),
          },
        ]
      : []),
    {
      label: '至少拥有 1 篇已发布可检索文档',
      ok: kb.stats.published_documents > 0,
      actionTo: `/s/${spaceId}/kb/${kbId}/documents`,
      actionText: '上传文档',
    },
  ];
  const readyCount = checklist.filter((c) => c.ok).length;

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {kb.readiness.reindexing && (
        <Alert
          type="info"
          showIcon
          title="该知识库正在后台重建索引"
          description={
            canSettings ? (
              <Link to={`/s/${spaceId}/kb/${kbId}/settings`}>前往知识库设置查看进度</Link>
            ) : (
              '后台正在重建索引，请稍后刷新查看进度。'
            )
          }
        />
      )}

      <Row gutter={[16, 16]} className="mk-stagger">
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="已发布 / 总文档"
            value={kb.stats.published_documents}
            suffix={`/ ${kb.stats.documents} 篇`}
            subtitle="查看全部文档版本"
            icon={<FileDoneOutlined />}
            accent="green"
            to={`/s/${spaceId}/kb/${kbId}/documents`}
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="当前发布序号"
            value={kb.published_seq}
            prefix="#"
            subtitle="OpenSearch 生效水位"
            icon={<NumberOutlined />}
            accent="blue"
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          <MetricCard
            title="切片数量与存储"
            value={kb.stats.chunks}
            suffix="条"
            subtitle={`原文占用 ${formatBytes(kb.stats.storage_bytes)}`}
            icon={<DatabaseOutlined />}
            accent="purple"
          />
        </Col>
        <Col xs={24} sm={12} lg={6}>
          {graphEnabled || kb.channels.graph ? (
            <MetricCard
              title="图谱实体 / 关系"
              value={kb.channels.graph ? (kb.stats.graph_entities ?? 0) : '未启用'}
              suffix={kb.channels.graph ? `/ ${kb.stats.graph_relations ?? 0} 关系` : undefined}
              subtitle={
                kb.channels.graph
                  ? 'Neo4j 溯源知识图谱'
                  : canSettings
                    ? '可在知识库设置开启'
                    : '当前版本未启用图谱'
              }
              icon={<DeploymentUnitOutlined />}
              accent="cyan"
              to={
                graphEnabled && kb.channels.graph
                  ? `/s/${spaceId}/kb/${kbId}/graph`
                  : canSettings
                    ? `/s/${spaceId}/kb/${kbId}/settings`
                    : undefined
              }
            />
          ) : (
            <MetricCard
              title="处理中 / 异常文档"
              value={kb.stats.processing}
              suffix={`篇 · 失败 ${kb.stats.failed}`}
              subtitle={`已撤下 ${kb.stats.withdrawn} 篇`}
              icon={<ExclamationCircleOutlined />}
              accent={kb.stats.failed > 0 ? 'red' : 'cyan'}
              to={`/s/${spaceId}/kb/${kbId}/documents`}
            />
          )}
        </Col>
      </Row>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={12}>
          <Card
            title="就绪检查清单"
            extra={
              <Tag color={readyCount === checklist.length ? 'success' : 'warning'}>
                {readyCount}/{checklist.length} 项就绪
              </Tag>
            }
          >
            <List
              size="small"
              dataSource={checklist}
              renderItem={(item) => (
                <List.Item
                  className="mk-list-row"
                  actions={
                    !item.ok && item.actionTo && item.actionText
                      ? [
                          <Link key="act" to={item.actionTo}>
                            <Button size="small" type="link">
                              {item.actionText}
                            </Button>
                          </Link>,
                        ]
                      : undefined
                  }
                >
                  <Space>
                    {item.ok ? (
                      <CheckCircleOutlined style={{ color: '#10b981' }} />
                    ) : (
                      <ExclamationCircleOutlined style={{ color: '#f59e0b' }} />
                    )}
                    <span>{item.label}</span>
                  </Space>
                </List.Item>
              )}
            />
          </Card>
        </Col>

        <Col xs={24} lg={12}>
          <Card
            title="索引与检索策略摘要"
            extra={
              canSettings ? (
                <Link to={`/s/${spaceId}/kb/${kbId}/settings`}>调整配置</Link>
              ) : can('kb.manage_access') ? (
                <Link to={`/s/${spaceId}/kb/${kbId}/access`}>管理访问授权</Link>
              ) : undefined
            }
          >
            {!canSettings ? (
              <Descriptions size="small" column={1} bordered>
                <Descriptions.Item label="可见性策略">
                  {kb.visibility === 'restricted' ? '受限知识库' : '空间成员可见'}
                </Descriptions.Item>
                <Descriptions.Item label="开启检索通道">
                  <Space size={4} wrap>
                    {kb.channels.bm25 && <Tag color="blue">BM25</Tag>}
                    {kb.channels.vector && <Tag color="purple">向量</Tag>}
                    {kb.channels.graph && <Tag color="cyan">图谱</Tag>}
                    {!kb.channels.bm25 && !kb.channels.vector && !kb.channels.graph && '未开启'}
                  </Space>
                </Descriptions.Item>
                <Descriptions.Item label="当前访问权限">
                  <Space size={4} wrap>
                    <Tag color={kb.access.can_read_content ? 'success' : 'default'}>
                      {kb.access.can_read_content ? '可读取内容' : '无内容读权限'}
                    </Tag>
                    <Tag color={kb.access.can_download ? 'blue' : 'default'}>
                      {kb.access.can_download ? '允许下载原件' : '仅在线预览'}
                    </Tag>
                    {kb.access.can_manage && <Tag color="purple">可管理授权</Tag>}
                  </Space>
                </Descriptions.Item>
              </Descriptions>
            ) : settingsQuery.isError ? (
              <ErrorState
                error={settingsQuery.error}
                onRetry={() => void settingsQuery.refetch()}
              />
            ) : settings ? (
              <Descriptions size="small" column={1} bordered>
                <Descriptions.Item label="分词 Profile">
                  {settings.analyzer_profile.label}
                </Descriptions.Item>
                <Descriptions.Item label="Embedding 模型">
                  {settings.embedding
                    ? `${settings.embedding.model_id} (${settings.embedding.dimension}d / ${settings.embedding.distance})`
                    : '未配置'}
                </Descriptions.Item>
                <Descriptions.Item label="分块参数">
                  最大 {settings.chunking.max_chars} 字 / 重叠 {settings.chunking.overlap_chars} 字
                </Descriptions.Item>
                <Descriptions.Item label="Rerank">
                  <Tag color={settings.rerank.enabled ? 'success' : 'default'}>
                    {settings.rerank.enabled ? '已开启' : '未开启'}
                  </Tag>
                </Descriptions.Item>
              </Descriptions>
            ) : (
              <Skeleton active paragraph={{ rows: 3 }} />
            )}
          </Card>
        </Col>
      </Row>

      <Card title="最近处理异常文档">
        {failedDocsQuery.data && failedDocsQuery.data.items.length > 0 ? (
          <List
            size="small"
            dataSource={failedDocsQuery.data.items}
            renderItem={(doc) => (
              <List.Item
                className="mk-list-row"
                extra={
                  <Link to={`/s/${spaceId}/kb/${kbId}/documents/${doc.id}?tab=timeline`}>
                    查看时间线
                  </Link>
                }
              >
                <Space>
                  <StatusTag kind="processing" value={doc.latest_version.processing_status} />
                  <strong>{doc.title}</strong>
                  <Typography.Text type="danger" style={{ fontSize: 12 }}>
                    {doc.latest_version.error?.message}
                  </Typography.Text>
                </Space>
              </List.Item>
            )}
          />
        ) : (
          <EmptyState description="当前知识库无处理失败文档" />
        )}
      </Card>
    </Space>
  );
}
