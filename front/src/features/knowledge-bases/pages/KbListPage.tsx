import {
  AppstoreOutlined,
  ArrowRightOutlined,
  BookOutlined,
  LockOutlined,
  MoreOutlined,
  PlusOutlined,
  SearchOutlined,
  SettingOutlined,
  UnorderedListOutlined,
  WarningOutlined,
} from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  App as AntdApp,
  Button,
  Card,
  Checkbox,
  Col,
  Dropdown,
  Form,
  Input,
  Modal,
  Progress,
  Radio,
  Row,
  Segmented,
  Select,
  Skeleton,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import { api, ApiError, apiMode, qk } from '@/api';
import type {
  KbCreateRequest,
  KbManagementSummary,
  KbVisibility,
  KnowledgeBase,
} from '@/api/types';
import {
  Can,
  ConfirmDangerModal,
  CursorPagination,
  EmptyState,
  ErrorState,
  PageHeader,
  StatusTag,
  TimeText,
} from '@/components';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { usePermission } from '@/hooks/usePermission';
import { formatBytes } from '@/utils/format';

export default function KbListPage() {
  const { spaceId } = useCurrentSpace();
  const can = usePermission();
  const isReal = apiMode === 'real';
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();

  const [viewMode, setViewMode] = useState<'grid' | 'table'>('grid');
  const [listScope, setListScope] = useState<'content' | 'management'>('content');
  const management = can('kb.manage_access') && listScope === 'management';
  const entry = can('doc.view') ? 'documents' : 'overview';
  const [qInput, setQInput] = useState('');
  const [q, setQ] = useState('');
  const [status, setStatus] = useState<'active' | 'archived' | undefined>();
  const [sort, setSort] = useState('updated_at:desc');
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const [createOpen, setCreateOpen] = useState(false);
  const [editingKb, setEditingKb] = useState<KbManagementSummary | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<KbManagementSummary | null>(null);
  const [createForm] = Form.useForm();
  const [editForm] = Form.useForm();

  useEffect(() => {
    const timer = setTimeout(() => {
      setQ(qInput.trim());
      setCursorStack([]);
    }, 300);
    return () => clearTimeout(timer);
  }, [qInput]);

  const currentCursor = cursorStack[cursorStack.length - 1];
  const params = {
    q: q || undefined,
    status,
    sort: management && sort === 'documents:desc' ? 'updated_at:desc' : sort,
    cursor: currentCursor,
    page_size: pageSize,
  };

  const kbsQuery = useQuery({
    queryKey: qk.kbs(spaceId, { ...params, scope: 'content' }),
    queryFn: () => api.kbApi.list(spaceId, params),
    enabled: Boolean(spaceId) && !management,
  });
  const managementQuery = useQuery({
    queryKey: qk.kbs(spaceId, { ...params, scope: 'management' }),
    queryFn: () => api.kbApi.listManagement(spaceId, params),
    enabled: Boolean(spaceId) && management,
  });

  const createMutation = useMutation({
    mutationFn: (body: KbCreateRequest) => api.kbApi.create(spaceId, body),
    onSuccess: (kb) => {
      setCreateOpen(false);
      createForm.resetFields();
      message.success('知识库已创建');
      void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kbs'] });
      void queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) });
      navigate(`/s/${spaceId}/kb/${kb.id}/overview`);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'name_taken') {
        createForm.setFields([{ name: 'name', errors: [err.message] }]);
      } else {
        message.error(err instanceof Error ? err.message : '创建失败');
      }
    },
  });

  const editMutation = useMutation({
    mutationFn: ({
      id,
      body,
    }: {
      id: string;
      body: { name: string; description: string; tags: string[]; visibility?: KbVisibility };
    }) => api.kbApi.update(spaceId, id, body),
    onSuccess: (_, { id }) => {
      setEditingKb(null);
      message.success('已保存');
      void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kbs'] });
      void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, id) });
      void queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '保存失败'),
  });

  const archiveMutation = useMutation({
    mutationFn: ({ id, archived }: { id: string; archived: boolean }) =>
      archived ? api.kbApi.unarchive(spaceId, id) : api.kbApi.archive(spaceId, id),
    onSuccess: (_, vars) => {
      message.success(vars.archived ? '已恢复为正常状态' : '知识库已归档（只读）');
      void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kbs'] });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: ({ id, confirmName }: { id: string; confirmName: string }) =>
      api.kbApi.remove(spaceId, id, confirmName),
    onSuccess: () => {
      setDeleteTarget(null);
      message.success('已提交删除任务');
      void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kbs'] });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '删除失败'),
  });

  const buildMoreMenu = (kb: KbManagementSummary) => ({
    items: [
      ...(kb.access.can_manage && can('kb.manage_access')
        ? [
            {
              key: 'access',
              label: '访问与下载授权',
              onClick: () => navigate(`/s/${spaceId}/kb/${kb.id}/access`),
            },
            {
              key: 'edit',
              label: '编辑基础信息',
              onClick: () => {
                setEditingKb(kb);
                editForm.setFieldsValue({
                  name: kb.name,
                  description: kb.description,
                  tags: kb.tags,
                  visibility: kb.visibility,
                });
              },
            },
          ]
        : []),
      ...(can('kb.archive') && kb.access.can_read_content
        ? [
            {
              key: 'archive',
              label: kb.status === 'archived' ? '恢复知识库' : '归档（只读）',
              onClick: () =>
                archiveMutation.mutate({ id: kb.id, archived: kb.status === 'archived' }),
            },
          ]
        : []),
      ...(can('kb.delete') && kb.access.can_read_content
        ? [
            {
              key: 'delete',
              label: '删除知识库',
              danger: true,
              onClick: () => setDeleteTarget(kb),
            },
          ]
        : []),
    ],
  });

  const columns: ColumnsType<KnowledgeBase> = [
    {
      title: '知识库',
      render: (_, kb) => (
        <Space direction="vertical" size={2}>
          <Space size={8} wrap>
            <Link
              to={
                kb.access.can_read_content
                  ? `/s/${spaceId}/kb/${kb.id}/${entry}`
                  : `/s/${spaceId}/kb/${kb.id}/access`
              }
            >
              <strong>{kb.name}</strong>
            </Link>
            <StatusTag kind="kb" value={kb.status} />
            {kb.visibility === 'restricted' && (
              <Tag color="magenta" icon={<LockOutlined />}>
                受限
              </Tag>
            )}
            {!kb.access.can_read_content && <Tag color="warning">仅管理信息 · 未获内容访问</Tag>}
            {kb.channels.vector && !kb.readiness.embedding_profile_configured && (
              <Tooltip title="已开启向量检索，但尚未配置 Embedding Profile">
                <Tag color="warning" icon={<WarningOutlined />}>
                  未配置向量模型
                </Tag>
              </Tooltip>
            )}
            {kb.readiness.reindexing && <Tag color="processing">索引重建中</Tag>}
          </Space>
          <span style={{ color: '#64748b', fontSize: 12 }}>{kb.description || '暂无描述'}</span>
          {kb.tags.length > 0 && (
            <Space size={4} wrap>
              {kb.tags.map((tag) => (
                <Tag key={tag} style={{ fontSize: 11 }}>
                  {tag}
                </Tag>
              ))}
            </Space>
          )}
        </Space>
      ),
    },
    {
      title: '开启通道',
      width: 190,
      render: (_, kb) => (
        <Space size={4} wrap>
          {kb.channels.bm25 && <Tag color="blue">BM25</Tag>}
          {kb.channels.vector && <Tag color="purple">向量</Tag>}
          {kb.channels.graph && <Tag color="cyan">图谱</Tag>}
        </Space>
      ),
    },
    {
      title: '文档（生效/总数）',
      width: 150,
      render: (_, kb) => (
        <span className="mk-tabular">
          {kb.stats.published_documents} / {kb.stats.documents}
        </span>
      ),
    },
    {
      title: '切片与占用',
      width: 160,
      render: (_, kb) => (
        <span className="mk-tabular">
          {kb.stats.chunks} 条 · {formatBytes(kb.stats.storage_bytes)}
        </span>
      ),
    },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      width: 130,
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '操作',
      width: 170,
      render: (_, kb) => (
        <Space size={4}>
          {kb.access.can_read_content ? (
            <Button size="small" onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/${entry}`)}>
              {entry === 'documents' ? '文档' : '概览'}
            </Button>
          ) : (
            <Button size="small" onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/access`)}>
              访问授权
            </Button>
          )}
          {can('kb.update_settings') && (
            <Button
              size="small"
              icon={<SettingOutlined />}
              aria-label="设置"
              onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/settings`)}
            />
          )}
          {kb.access.can_manage && (
            <Dropdown menu={buildMoreMenu(kb)}>
              <Button size="small" icon={<MoreOutlined />} aria-label="更多操作" />
            </Dropdown>
          )}
        </Space>
      ),
    },
  ];

  const kbs = kbsQuery.data?.items ?? [];
  const activeQuery = management ? managementQuery : kbsQuery;
  const managementColumns: ColumnsType<KbManagementSummary> = [
    {
      title: '知识库',
      render: (_, kb) => (
        <Space direction="vertical" size={2}>
          <Link to={`/s/${spaceId}/kb/${kb.id}/access`}>
            <strong>{kb.name}</strong>
          </Link>
          {kb.description && <Typography.Text type="secondary">{kb.description}</Typography.Text>}
        </Space>
      ),
    },
    {
      title: '可见性',
      render: (_, kb) => (
        <Tag color={kb.visibility === 'restricted' ? 'magenta' : undefined}>
          {kb.visibility === 'restricted' ? '受限' : '空间成员可见'}
        </Tag>
      ),
    },
    {
      title: '我的内容访问',
      render: (_, kb) => (
        <Tag color={kb.access.can_read_content ? 'success' : 'warning'}>
          {kb.access.can_read_content ? '已授权' : '未授权'}
        </Tag>
      ),
    },
    { title: '状态', render: (_, kb) => <StatusTag kind="kb" value={kb.status} /> },
    { title: '更新时间', render: (_, kb) => <TimeText value={kb.updated_at} /> },
    {
      title: '操作',
      render: (_, kb) => (
        <Space>
          <Button size="small" onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/access`)}>
            访问授权
          </Button>
          <Dropdown menu={buildMoreMenu(kb)}>
            <Button size="small" icon={<MoreOutlined />} aria-label="更多操作" />
          </Dropdown>
        </Space>
      ),
    },
  ];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <PageHeader
        title="知识库管理"
        subtitle="管理本空间下的知识库、检索通道开启状态与索引配置"
        extra={
          <Can perm="kb.create" feature="kb_crud">
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>
              新建知识库
            </Button>
          </Can>
        }
      />

      <Card styles={{ body: { padding: '16px 20px' } }}>
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 12,
          }}
        >
          <Space wrap>
            <Input.Search
              allowClear
              placeholder="搜索名称或描述"
              style={{ width: 240 }}
              value={qInput}
              onChange={(e) => setQInput(e.target.value)}
            />
            <Select
              allowClear
              placeholder="状态筛选"
              style={{ width: 130 }}
              value={status}
              onChange={(v) => {
                setStatus(v);
                setCursorStack([]);
              }}
              options={[
                { value: 'active', label: '正常' },
                { value: 'archived', label: '已归档' },
              ]}
            />
            <Select
              value={params.sort}
              style={{ width: 160 }}
              onChange={(value) => {
                setSort(value);
                setCursorStack([]);
              }}
              options={[
                { value: 'updated_at:desc', label: '按更新时间' },
                { value: 'name:asc', label: '按名称排序' },
                ...(!management && can('doc.view')
                  ? [{ value: 'documents:desc', label: '按文档数量' }]
                  : []),
              ]}
            />
          </Space>

          {can('kb.manage_access') && (
            <Segmented<'content' | 'management'>
              value={listScope}
              onChange={(value) => {
                setListScope(value);
                setCursorStack([]);
              }}
              options={[
                { value: 'content', label: '可读知识库' },
                { value: 'management', label: '管理视图' },
              ]}
            />
          )}
          {!management && (
            <Segmented<'grid' | 'table'>
              value={viewMode}
              onChange={setViewMode}
              options={[
                { value: 'grid', icon: <AppstoreOutlined />, label: '卡片' },
                { value: 'table', icon: <UnorderedListOutlined />, label: '列表' },
              ]}
            />
          )}
        </div>
      </Card>

      {activeQuery.isError ? (
        <ErrorState error={activeQuery.error} onRetry={() => void activeQuery.refetch()} />
      ) : management ? (
        <Card>
          <Table<KbManagementSummary>
            rowKey="id"
            dataSource={managementQuery.data?.items ?? []}
            columns={managementColumns}
            pagination={false}
            loading={managementQuery.isLoading}
            scroll={{ x: 760 }}
          />
          <CursorPagination
            hasPrev={cursorStack.length > 0}
            hasNext={Boolean(managementQuery.data?.next_cursor)}
            pageSize={pageSize}
            loading={managementQuery.isFetching}
            onPrev={() => setCursorStack((s) => s.slice(0, -1))}
            onNext={() => {
              const next = managementQuery.data?.next_cursor;
              if (next) setCursorStack((s) => [...s, next]);
            }}
            onPageSizeChange={(size) => {
              setPageSize(size);
              setCursorStack([]);
            }}
          />
        </Card>
      ) : viewMode === 'grid' ? (
        <div>
          {kbsQuery.isLoading ? (
            <Card>
              <Skeleton active paragraph={{ rows: 5 }} />
            </Card>
          ) : kbs.length === 0 ? (
            <Card>
              <EmptyState
                variant={q || status ? 'filtered' : 'empty'}
                onResetFilters={() => {
                  setQInput('');
                  setQ('');
                  setStatus(undefined);
                }}
              />
            </Card>
          ) : (
            <Row gutter={[16, 16]} className="mk-stagger">
              {kbs.map((kb) => {
                const pubPct =
                  kb.stats.documents > 0
                    ? Math.round((kb.stats.published_documents / kb.stats.documents) * 100)
                    : 0;
                return (
                  <Col xs={24} md={12} xl={8} key={kb.id}>
                    <div className="mk-kb-card">
                      <div>
                        <div
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'flex-start',
                            gap: 10,
                            marginBottom: 8,
                          }}
                        >
                          <Space size={10} align="center">
                            <span
                              style={{
                                width: 32,
                                height: 32,
                                border: '1px solid #1e1e1e',
                                display: 'inline-flex',
                                alignItems: 'center',
                                justifyContent: 'center',
                                background: '#1e1e1e',
                                color: '#f386a1',
                                fontSize: 15,
                                flexShrink: 0,
                              }}
                            >
                              <BookOutlined />
                            </span>
                            <Link
                              to={
                                kb.access.can_read_content
                                  ? `/s/${spaceId}/kb/${kb.id}/${entry}`
                                  : `/s/${spaceId}/kb/${kb.id}/access`
                              }
                              style={{ color: '#1e1e1e', fontWeight: 700, fontSize: 15.5 }}
                            >
                              {kb.name}
                            </Link>
                          </Space>
                          <StatusTag kind="kb" value={kb.status} />
                        </div>

                        <Typography.Paragraph
                          type="secondary"
                          ellipsis={{ rows: 2 }}
                          style={{ fontSize: 13, minHeight: 40, marginBottom: 10 }}
                        >
                          {kb.description || '暂无描述，点击进入管理文档与切片解析流程'}
                        </Typography.Paragraph>

                        <Space size={6} wrap style={{ marginBottom: 12 }}>
                          {kb.visibility === 'restricted' && (
                            <Tag color="magenta" icon={<LockOutlined />}>
                              受限库
                            </Tag>
                          )}
                          {!kb.access.can_read_content && <Tag color="warning">未获内容访问</Tag>}
                          {kb.channels.bm25 && <Tag color="blue">BM25</Tag>}
                          {kb.channels.vector && <Tag color="purple">向量</Tag>}
                          {kb.channels.graph && <Tag color="cyan">图谱</Tag>}
                          {kb.channels.vector && !kb.readiness.embedding_profile_configured && (
                            <Tag color="warning" icon={<WarningOutlined />}>
                              待配 Embedding
                            </Tag>
                          )}
                          {kb.readiness.reindexing && <Tag color="processing">重建中</Tag>}
                          {kb.tags.slice(0, 3).map((tag) => (
                            <Tag key={tag}>{tag}</Tag>
                          ))}
                        </Space>
                      </div>

                      <div>
                        <div style={{ marginBottom: 10 }}>
                          <div
                            style={{
                              display: 'flex',
                              justifyContent: 'space-between',
                              fontSize: 12,
                              color: '#64748b',
                              marginBottom: 4,
                            }}
                          >
                            <span>已发布文档</span>
                            <span className="mk-tabular">
                              {kb.stats.published_documents} / {kb.stats.documents} 篇
                            </span>
                          </div>
                          <Progress
                            percent={pubPct}
                            size="small"
                            showInfo={false}
                            strokeColor="#1e1e1e"
                          />
                        </div>

                        <div
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            paddingTop: 10,
                            borderTop: '1px solid #e4e4e4',
                            fontSize: 12,
                            color: '#5a5a5a',
                            marginBottom: 12,
                          }}
                        >
                          <span className="mk-tabular">
                            {kb.stats.chunks} 切片 · {formatBytes(kb.stats.storage_bytes)}
                          </span>
                          <span>
                            更新于 <TimeText value={kb.updated_at} />
                          </span>
                        </div>

                        <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                          {kb.access.can_read_content ? (
                            <Button
                              type="primary"
                              ghost
                              size="small"
                              icon={<ArrowRightOutlined />}
                              iconPlacement="end"
                              onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/${entry}`)}
                            >
                              {entry === 'documents' ? '进入文档' : '查看概览'}
                            </Button>
                          ) : (
                            <Button
                              size="small"
                              icon={<LockOutlined />}
                              onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/access`)}
                            >
                              管理授权
                            </Button>
                          )}
                          <Space size={4}>
                            {can('search.debug') && kb.access.can_read_content && (
                              <Tooltip title="检索调试">
                                <Button
                                  size="small"
                                  icon={<SearchOutlined />}
                                  aria-label="检索调试"
                                  onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/search`)}
                                />
                              </Tooltip>
                            )}
                            {can('kb.update_settings') && (
                              <Tooltip title="知识库设置">
                                <Button
                                  size="small"
                                  icon={<SettingOutlined />}
                                  aria-label="设置"
                                  onClick={() => navigate(`/s/${spaceId}/kb/${kb.id}/settings`)}
                                />
                              </Tooltip>
                            )}
                            {kb.access.can_manage && (
                              <Dropdown menu={buildMoreMenu(kb)}>
                                <Button
                                  size="small"
                                  icon={<MoreOutlined />}
                                  aria-label="更多操作"
                                />
                              </Dropdown>
                            )}
                          </Space>
                        </div>
                      </div>
                    </div>
                  </Col>
                );
              })}
            </Row>
          )}

          {kbs.length > 0 && (
            <Card style={{ marginTop: 16 }} styles={{ body: { padding: '8px 18px' } }}>
              <CursorPagination
                hasPrev={cursorStack.length > 0}
                hasNext={Boolean(kbsQuery.data?.next_cursor)}
                pageSize={pageSize}
                total={kbsQuery.data?.total}
                loading={kbsQuery.isFetching}
                onPrev={() => setCursorStack((s) => s.slice(0, -1))}
                onNext={() => {
                  const next = kbsQuery.data?.next_cursor;
                  if (next) setCursorStack((s) => [...s, next]);
                }}
                onPageSizeChange={(size) => {
                  setPageSize(size);
                  setCursorStack([]);
                }}
              />
            </Card>
          )}
        </div>
      ) : (
        <Card>
          <Table<KnowledgeBase>
            rowKey="id"
            size="middle"
            loading={kbsQuery.isLoading}
            dataSource={kbs}
            columns={columns}
            pagination={false}
            locale={{
              emptyText: (
                <EmptyState
                  variant={q || status ? 'filtered' : 'empty'}
                  onResetFilters={() => {
                    setQInput('');
                    setQ('');
                    setStatus(undefined);
                  }}
                />
              ),
            }}
          />

          <CursorPagination
            hasPrev={cursorStack.length > 0}
            hasNext={Boolean(kbsQuery.data?.next_cursor)}
            pageSize={pageSize}
            total={kbsQuery.data?.total}
            loading={kbsQuery.isFetching}
            onPrev={() => setCursorStack((s) => s.slice(0, -1))}
            onNext={() => {
              const next = kbsQuery.data?.next_cursor;
              if (next) setCursorStack((s) => [...s, next]);
            }}
            onPageSizeChange={(size) => {
              setPageSize(size);
              setCursorStack([]);
            }}
          />
        </Card>
      )}

      <Modal
        open={createOpen}
        title="新建知识库"
        onCancel={() => setCreateOpen(false)}
        footer={null}
        destroyOnHidden
      >
        <Form
          form={createForm}
          layout="vertical"
          initialValues={{ channelList: isReal ? ['bm25'] : ['bm25', 'vector'], visibility: 'space_members' }}
          onFinish={(vals: {
            name: string;
            description?: string;
            tags?: string[];
            visibility: KbVisibility;
            channelList: string[];
          }) => {
            createMutation.mutate({
              name: vals.name,
              description: vals.description,
              tags: vals.tags,
              visibility: vals.visibility,
              channels: {
                bm25: vals.channelList.includes('bm25'),
                vector: vals.channelList.includes('vector'),
                graph: vals.channelList.includes('graph'),
              },
            });
          }}
        >
          <Form.Item
            name="name"
            label="名称"
            rules={[
              { required: true, message: '请输入知识库名称' },
              { min: 2, max: 60, message: '长度 2–60 个字符' },
            ]}
          >
            <Input placeholder="例如：员工制度库" />
          </Form.Item>
          <Form.Item name="description" label="描述">
            <Input.TextArea rows={3} maxLength={500} placeholder="说明知识库用途与覆盖范围" />
          </Form.Item>
          <Form.Item name="tags" label="标签">
            <Select mode="tags" placeholder="回车添加标签" />
          </Form.Item>
          <Form.Item
            name="visibility"
            label="可见性范围"
            extra="选择「受限知识库」时，创建者将自动进入显式授权清单，其余成员需单独授权"
          >
            <Radio.Group>
              <Radio value="space_members">空间成员可见</Radio>
              <Radio value="restricted">受限知识库（仅指定成员）</Radio>
            </Radio.Group>
          </Form.Item>
          <Form.Item
            name="channelList"
            label="初始检索通道"
            extra={
              isReal
                ? '当前版本仅开放 BM25 关键词发布与检索；开启向量或图谱将跳过 BM25 发布'
                : '创建后可前往知识库设置绑定 Embedding 模型与图谱抽取配置'
            }
          >
            <Checkbox.Group
              options={[
                { label: 'BM25 关键词', value: 'bm25' },
                { label: isReal ? '向量检索（暂未开放）' : '向量检索', value: 'vector', disabled: isReal },
                {
                  label: isReal ? '基础知识图谱（暂未开放）' : '基础知识图谱（Neo4j）',
                  value: 'graph',
                  disabled: isReal,
                },
              ]}
            />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={createMutation.isPending}>
            创建
          </Button>
        </Form>
      </Modal>

      <Modal
        open={Boolean(editingKb)}
        title="编辑知识库信息"
        onCancel={() => setEditingKb(null)}
        footer={null}
        destroyOnHidden
      >
        <Form
          form={editForm}
          layout="vertical"
          onFinish={(vals: {
            name: string;
            description: string;
            tags: string[];
            visibility?: KbVisibility;
          }) => {
            if (editingKb) editMutation.mutate({ id: editingKb.id, body: vals });
          }}
        >
          <Form.Item name="name" label="名称" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="description" label="描述">
            <Input.TextArea rows={3} maxLength={500} />
          </Form.Item>
          <Form.Item name="tags" label="标签">
            <Select mode="tags" />
          </Form.Item>
          <Form.Item name="visibility" label="可见性范围">
            <Radio.Group>
              <Radio value="space_members">空间成员可见</Radio>
              <Radio value="restricted">受限知识库（仅指定成员）</Radio>
            </Radio.Group>
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={editMutation.isPending}>
            保存
          </Button>
        </Form>
      </Modal>

      <ConfirmDangerModal
        open={Boolean(deleteTarget)}
        title="删除知识库"
        description="将永久删除该知识库下全部文档、切片、OpenSearch 搜索投影与 Neo4j 图谱事实，操作不可逆。"
        requireText={deleteTarget?.name}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) {
            deleteMutation.mutate({ id: deleteTarget.id, confirmName: deleteTarget.name });
          }
        }}
        onCancel={() => setDeleteTarget(null)}
      />
    </Space>
  );
}
