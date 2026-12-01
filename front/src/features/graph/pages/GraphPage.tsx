import {
  AimOutlined,
  ApartmentOutlined,
  CheckCircleOutlined,
  DeploymentUnitOutlined,
  ForkOutlined,
  ShareAltOutlined,
} from '@ant-design/icons';
import { useQuery } from '@tanstack/react-query';
import {
  Button,
  Card,
  Checkbox,
  Col,
  Drawer,
  Input,
  List,
  Progress,
  Result,
  Row,
  Select,
  Skeleton,
  Space,
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link } from 'react-router';
import { api, qk } from '@/api';
import type { Entity, Locator, Relation } from '@/api/types';
import {
  CursorPagination,
  EmptyState,
  ErrorState,
  LocatorBadge,
  TimeText,
} from '@/components';
import { MetricCard } from '@/components/dashboard/MetricCard';
import { PreviewDrawer } from '@/features/preview/components/PreviewDrawer';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';
import { KnowledgeGraphCanvas } from '../components/KnowledgeGraphCanvas';

export default function GraphPage() {
  const { spaceId, kbId, data: kb } = useCurrentKb();
  const { data: caps } = useCapabilities();
  const can = usePermission();

  const [tab, setTab] = useState<'canvas' | 'entities' | 'relations'>('canvas');
  const [focusEntityId, setFocusEntityId] = useState<string | null>(null);

  const [entityQ, setEntityQ] = useState('');
  const [entityType, setEntityType] = useState<string | undefined>();
  const [onlyHub, setOnlyHub] = useState(false);
  const [entityCursorStack, setEntityCursorStack] = useState<string[]>([]);
  const [entityPageSize, setEntityPageSize] = useState(20);

  const [relQ, setRelQ] = useState('');
  const [relCursorStack, setRelCursorStack] = useState<string[]>([]);
  const [relPageSize, setRelPageSize] = useState(20);
  const [selectedRelationId, setSelectedRelationId] = useState<string | null>(null);
  const [previewState, setPreviewState] = useState<{
    open: boolean;
    versionId: string;
    title: string;
    locator: Locator;
  } | null>(null);

  const graphEnabled = Boolean(kb?.channels.graph && caps?.features.graph);

  const statsQuery = useQuery({
    queryKey: qk.graphStats(spaceId, kbId),
    queryFn: () => api.graphApi.stats(spaceId, kbId),
    enabled: graphEnabled,
  });

  const typesQuery = useQuery({
    queryKey: qk.entityTypes(spaceId, kbId),
    queryFn: () => api.graphApi.entityTypes(spaceId, kbId),
    enabled: graphEnabled,
  });

  // Canvas full topology dataset (bounded 100 nodes / 100 relations)
  const canvasEntitiesQuery = useQuery({
    queryKey: qk.entities(spaceId, kbId, { page_size: 100, sort: 'degree:desc', mode: 'canvas' }),
    queryFn: () => api.graphApi.entities(spaceId, kbId, { page_size: 100, sort: 'degree:desc' }),
    enabled: graphEnabled && tab === 'canvas',
  });

  const canvasRelationsQuery = useQuery({
    queryKey: qk.relations(spaceId, kbId, { page_size: 100, mode: 'canvas' }),
    queryFn: () => api.graphApi.relations(spaceId, kbId, { page_size: 100 }),
    enabled: graphEnabled && tab === 'canvas',
  });

  const entCursor = entityCursorStack[entityCursorStack.length - 1];
  const entParams = {
    q: entityQ.trim() || undefined,
    type: entityType,
    hub: onlyHub ? true : undefined,
    cursor: entCursor,
    page_size: entityPageSize,
    sort: 'degree:desc',
  };

  const entitiesQuery = useQuery({
    queryKey: qk.entities(spaceId, kbId, entParams),
    queryFn: () => api.graphApi.entities(spaceId, kbId, entParams),
    enabled: graphEnabled && tab === 'entities',
  });

  const relCursor = relCursorStack[relCursorStack.length - 1];
  const relParams = {
    q: relQ.trim() || undefined,
    cursor: relCursor,
    page_size: relPageSize,
  };

  const relationsQuery = useQuery({
    queryKey: qk.relations(spaceId, kbId, relParams),
    queryFn: () => api.graphApi.relations(spaceId, kbId, relParams),
    enabled: graphEnabled && tab === 'relations',
  });

  const relDetailQuery = useQuery({
    queryKey: qk.relation(spaceId, kbId, selectedRelationId ?? ''),
    queryFn: () => api.graphApi.relation(spaceId, kbId, selectedRelationId!),
    enabled: Boolean(selectedRelationId),
  });

  if (kb && !kb.channels.graph) {
    return (
      <Card>
        <Result
          status="info"
          title="当前知识库未启用基础知识图谱"
          subTitle="启用后系统将在入库时抽取实体、关系及原文切片证据，并提供可视化拓扑画布与溯源浏览。"
          extra={
            can('kb.update_settings') && (
              <Link to={`/s/${spaceId}/kb/${kbId}/settings`}>
                <Button type="primary">前往知识库设置开启</Button>
              </Link>
            )
          }
        />
      </Card>
    );
  }

  if (caps && !caps.features.graph) {
    return (
      <Card>
        <EmptyState description="当前后端模式未开启知识图谱接口" />
      </Card>
    );
  }

  const stats = statsQuery.data;
  const budgetPct =
    stats && stats.budget.tokens_per_day > 0
      ? Math.min(100, Math.round((stats.budget.used_tokens_today / stats.budget.tokens_per_day) * 100))
      : 0;

  const entityCols: ColumnsType<Entity> = [
    {
      title: '实体名称',
      render: (_, e) => (
        <Space>
          <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${e.id}`}>
            <strong>{e.name}</strong>
          </Link>
          {e.is_hub && <Tag color="error">Hub 高连接度</Tag>}
        </Space>
      ),
    },
    {
      title: '类型',
      dataIndex: 'type',
      width: 120,
      render: (typeStr: string) => <Tag>{typeStr}</Tag>,
    },
    {
      title: '规范名',
      dataIndex: 'normalized_name',
      render: (n: string) => <span className="mk-mono">{n}</span>,
    },
    {
      title: '别名',
      dataIndex: 'aliases',
      render: (aliases: string[]) =>
        aliases.length > 0 ? aliases.map((a) => <Tag key={a}>{a}</Tag>) : '-',
    },
    { title: '关系度数', dataIndex: 'degree', width: 95 },
    { title: '有效证据数', dataIndex: 'evidence_count', width: 105 },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      width: 115,
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '操作',
      width: 110,
      render: (_, e) => (
        <Button
          size="small"
          icon={<AimOutlined />}
          onClick={() => {
            setFocusEntityId(e.id);
            setTab('canvas');
          }}
        >
          定位画布
        </Button>
      ),
    },
  ];

  const relCols: ColumnsType<Relation> = [
    {
      title: '源实体',
      render: (_, r) => (
        <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${r.source.id}`}>
          <strong>{r.source.name}</strong>
        </Link>
      ),
    },
    {
      title: '关系类型',
      dataIndex: 'type',
      render: (typeStr: string) => <Tag color="blue">{typeStr}</Tag>,
    },
    {
      title: '目标实体',
      render: (_, r) => (
        <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${r.target.id}`}>
          <strong>{r.target.name}</strong>
        </Link>
      ),
    },
    { title: '有效证据数', dataIndex: 'evidence_count', width: 110 },
    {
      title: '置信度',
      dataIndex: 'confidence',
      width: 100,
      render: (c?: number | null) => (c !== null && c !== undefined ? c.toFixed(2) : '-'),
    },
    {
      title: '操作',
      width: 120,
      render: (_, r) => (
        <Button size="small" onClick={() => setSelectedRelationId(r.id)}>
          查看证据
        </Button>
      ),
    },
  ];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {statsQuery.isLoading ? (
        <Skeleton active paragraph={{ rows: 2 }} />
      ) : stats ? (
        <Row gutter={[16, 16]} className="mk-stagger">
          <Col xs={24} sm={8} lg={5}>
            <MetricCard
              title="实体总数"
              value={stats.entities}
              subtitle="词典规范化实体"
              icon={<DeploymentUnitOutlined />}
              accent="amber"
            />
          </Col>
          <Col xs={24} sm={8} lg={5}>
            <MetricCard
              title="关系总数"
              value={stats.relations}
              subtitle="绑定原文切片证据"
              icon={<ForkOutlined />}
              accent="purple"
            />
          </Col>
          <Col xs={24} sm={8} lg={5}>
            <MetricCard
              title="文档图谱就绪"
              value={stats.documents.ready}
              suffix={`/ 失败 ${stats.documents.failed}`}
              subtitle="按文档追踪抽取状态"
              icon={<CheckCircleOutlined />}
              accent="green"
            />
          </Col>
          <Col xs={24} lg={9}>
            <div className="mk-metric-card accent-blue">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12 }}>
                <Space size={8}>
                  <span className="mk-inv-tag">词典代次 #{stats.dictionary.generation}</span>
                  <Typography.Text strong style={{ fontSize: 13 }}>
                    今日图谱抽取 Token 预算
                  </Typography.Text>
                </Space>
                <Tag
                  color={
                    stats.budget.status === 'exceeded'
                      ? 'error'
                      : stats.budget.status === 'throttled'
                        ? 'warning'
                        : 'success'
                  }
                >
                  {stats.budget.status}
                </Tag>
              </div>
              <Progress
                percent={budgetPct}
                strokeColor={stats.budget.status === 'exceeded' ? '#ef4444' : '#1e1e1e'}
                status={stats.budget.status === 'exceeded' ? 'exception' : undefined}
              />
              <div className="mk-mono mk-tabular" style={{ fontSize: 12, color: '#5a5a5a', marginTop: 6 }}>
                {stats.budget.used_tokens_today.toLocaleString()} /{' '}
                {stats.budget.tokens_per_day.toLocaleString()} TOKENS
              </div>
            </div>
          </Col>
        </Row>
      ) : null}

      <Tabs
        activeKey={tab}
        onChange={(k) => setTab(k as 'canvas' | 'entities' | 'relations')}
        items={[
          {
            key: 'canvas',
            label: (
              <Space size={6}>
                <ShareAltOutlined />
                <span>可视化图谱</span>
              </Space>
            ),
            children:
              canvasEntitiesQuery.isError || canvasRelationsQuery.isError ? (
                <ErrorState
                  error={canvasEntitiesQuery.error || canvasRelationsQuery.error}
                  onRetry={() => {
                    void canvasEntitiesQuery.refetch();
                    void canvasRelationsQuery.refetch();
                  }}
                />
              ) : (
                <KnowledgeGraphCanvas
                  spaceId={spaceId}
                  kbId={kbId}
                  entities={canvasEntitiesQuery.data?.items ?? []}
                  relations={canvasRelationsQuery.data?.items ?? []}
                  loading={canvasEntitiesQuery.isLoading || canvasRelationsQuery.isLoading}
                  initialFocusEntityId={focusEntityId}
                  onOpenPreview={(payload) => setPreviewState({ open: true, ...payload })}
                />
              ),
          },
          {
            key: 'entities',
            label: (
              <Space size={6}>
                <ApartmentOutlined />
                <span>实体列表</span>
              </Space>
            ),
            children: (
              <Card>
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  <Space wrap>
                    <Input.Search
                      allowClear
                      placeholder="搜索实体名称或别名"
                      style={{ width: 220 }}
                      value={entityQ}
                      onChange={(e) => {
                        setEntityQ(e.target.value);
                        setEntityCursorStack([]);
                      }}
                    />
                    <Select
                      allowClear
                      placeholder="实体类型"
                      style={{ width: 150 }}
                      value={entityType}
                      onChange={(v) => {
                        setEntityType(v);
                        setEntityCursorStack([]);
                      }}
                      options={(typesQuery.data?.types ?? []).map((typeItem) => ({
                        value: typeItem.name,
                        label: `${typeItem.name} (${typeItem.count})`,
                      }))}
                    />
                    <Checkbox
                      checked={onlyHub}
                      onChange={(e) => {
                        setOnlyHub(e.target.checked);
                        setEntityCursorStack([]);
                      }}
                    >
                      仅看 Hub 高连接度实体
                    </Checkbox>
                  </Space>

                  {entitiesQuery.isError ? (
                    <ErrorState error={entitiesQuery.error} onRetry={() => void entitiesQuery.refetch()} />
                  ) : (
                    <>
                      <Table<Entity>
                        rowKey="id"
                        size="middle"
                        loading={entitiesQuery.isLoading}
                        dataSource={entitiesQuery.data?.items ?? []}
                        columns={entityCols}
                        pagination={false}
                      />
                      <CursorPagination
                        hasPrev={entityCursorStack.length > 0}
                        hasNext={Boolean(entitiesQuery.data?.next_cursor)}
                        pageSize={entityPageSize}
                        total={entitiesQuery.data?.total}
                        loading={entitiesQuery.isFetching}
                        onPrev={() => setEntityCursorStack((s) => s.slice(0, -1))}
                        onNext={() => {
                          const next = entitiesQuery.data?.next_cursor;
                          if (next) setEntityCursorStack((s) => [...s, next]);
                        }}
                        onPageSizeChange={(size) => {
                          setEntityPageSize(size);
                          setEntityCursorStack([]);
                        }}
                      />
                    </>
                  )}
                </Space>
              </Card>
            ),
          },
          {
            key: 'relations',
            label: '关系列表',
            children: (
              <Card>
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  <Input.Search
                    allowClear
                    placeholder="搜索实体名或关系类型"
                    style={{ width: 260 }}
                    value={relQ}
                    onChange={(e) => {
                      setRelQ(e.target.value);
                      setRelCursorStack([]);
                    }}
                  />
                  <Table<Relation>
                    rowKey="id"
                    size="middle"
                    loading={relationsQuery.isLoading}
                    dataSource={relationsQuery.data?.items ?? []}
                    columns={relCols}
                    pagination={false}
                  />
                  <CursorPagination
                    hasPrev={relCursorStack.length > 0}
                    hasNext={Boolean(relationsQuery.data?.next_cursor)}
                    pageSize={relPageSize}
                    total={relationsQuery.data?.total}
                    loading={relationsQuery.isFetching}
                    onPrev={() => setRelCursorStack((s) => s.slice(0, -1))}
                    onNext={() => {
                      const next = relationsQuery.data?.next_cursor;
                      if (next) setRelCursorStack((s) => [...s, next]);
                    }}
                    onPageSizeChange={(size) => {
                      setRelPageSize(size);
                      setRelCursorStack([]);
                    }}
                  />
                </Space>
              </Card>
            ),
          },
        ]}
      />

      <Drawer
        open={Boolean(selectedRelationId)}
        title={
          relDetailQuery.data
            ? `${relDetailQuery.data.source.name} —[${relDetailQuery.data.type}]→ ${relDetailQuery.data.target.name}`
            : '关系来源证据'
        }
        width={620}
        onClose={() => setSelectedRelationId(null)}
      >
        {relDetailQuery.isLoading ? (
          <Skeleton active />
        ) : (
          <List
            dataSource={relDetailQuery.data?.evidence ?? []}
            renderItem={(ev) => (
              <List.Item className="mk-list-row">
                <Space direction="vertical" size={6} style={{ width: '100%' }}>
                  <Space wrap>
                    <Link to={`/s/${spaceId}/kb/${kbId}/documents/${ev.document_id}`}>
                      <strong>{ev.document_title}</strong>
                    </Link>
                    <LocatorBadge
                      locator={ev.locator}
                      onClick={() =>
                        setPreviewState({
                          open: true,
                          versionId: ev.version_id,
                          title: ev.document_title,
                          locator: ev.locator,
                        })
                      }
                    />
                    {!ev.valid && <Tag color="default">已失效证据</Tag>}
                  </Space>
                  <Typography.Paragraph style={{ marginBottom: 0 }}>{ev.text}</Typography.Paragraph>
                </Space>
              </List.Item>
            )}
          />
        )}
      </Drawer>

      {previewState && (
        <PreviewDrawer
          open={previewState.open}
          spaceId={spaceId}
          kbId={kbId}
          versionId={previewState.versionId}
          documentTitle={previewState.title}
          locator={previewState.locator}
          onClose={() => setPreviewState(null)}
        />
      )}
    </Space>
  );
}
