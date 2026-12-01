import {
  DownOutlined,
  FilterOutlined,
  LinkOutlined,
  MoreOutlined,
  PlusOutlined,
  ReloadOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Badge,
  Button,
  Card,
  Collapse,
  Dropdown,
  Input,
  Modal,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { api, ApiError, apiMode, qk } from '@/api';
import type {
  DocumentSummary,
  FileFormat,
  GraphStatus,
  MetadataFilter,
  ProcessingStatus,
  PublishState,
  SourceType,
} from '@/api/types';
import {
  Can,
  ConfirmDangerModal,
  CursorPagination,
  EmptyState,
  ErrorState,
  MetadataFilterBuilder,
  StatusTag,
  TimeText,
} from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';
import { t } from '@/locales/zh-CN';
import { formatBytes } from '@/utils/format';
import { documentNeedsPolling, versionUploadInFlight } from '@/utils/status';
import { ImportDrawer } from '../components/ImportDrawer';

export default function DocumentListPage() {
  const { spaceId, kbId, data: kb } = useCurrentKb();
  const can = usePermission();
  const { data: caps } = useCapabilities();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const [searchParams, setSearchParams] = useSearchParams();

  const [qInput, setQInput] = useState(searchParams.get('q') ?? '');
  const [q, setQ] = useState(searchParams.get('q') ?? '');
  const [procStatuses, setProcStatuses] = useState<ProcessingStatus[]>(
    searchParams.getAll('processing_status') as ProcessingStatus[],
  );
  const [pubStates, setPubStates] = useState<PublishState[]>(
    searchParams.getAll('publish_state') as PublishState[],
  );
  const [graphStatuses, setGraphStatuses] = useState<GraphStatus[]>(
    searchParams.getAll('graph_status') as GraphStatus[],
  );
  const [sourceTypes, setSourceTypes] = useState<SourceType[]>(
    searchParams.getAll('source_type') as SourceType[],
  );
  const [formats, setFormats] = useState<FileFormat[]>(
    searchParams.getAll('format') as FileFormat[],
  );
  const [tags, setTags] = useState<string[]>(searchParams.getAll('tags'));
  const [onlyWithdrawn, setOnlyWithdrawn] = useState(searchParams.get('withdrawn') === 'true');
  const [metaFilters, setMetaFilters] = useState<MetadataFilter[]>([]);
  const [sort, setSort] = useState('updated_at:desc');
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [importOpen, setImportOpen] = useState(false);
  const [importTab, setImportTab] = useState<'upload' | 'text' | 'url'>('upload');
  const [withdrawTarget, setWithdrawTarget] = useState<DocumentSummary | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<DocumentSummary | null>(null);
  const [batchAckDocs, setBatchAckDocs] = useState<Array<{ id: string; title: string }> | null>(
    null,
  );

  useEffect(() => {
    const timer = setTimeout(() => {
      setQ(qInput.trim());
      setCursorStack([]);
    }, 300);
    return () => clearTimeout(timer);
  }, [qInput]);

  useEffect(() => {
    const next = new URLSearchParams();
    if (q) next.set('q', q);
    procStatuses.forEach((s) => next.append('processing_status', s));
    pubStates.forEach((s) => next.append('publish_state', s));
    graphStatuses.forEach((s) => next.append('graph_status', s));
    sourceTypes.forEach((s) => next.append('source_type', s));
    formats.forEach((s) => next.append('format', s));
    tags.forEach((t) => next.append('tags', t));
    if (onlyWithdrawn) next.set('withdrawn', 'true');
    setSearchParams(next, { replace: true });
  }, [
    formats,
    graphStatuses,
    onlyWithdrawn,
    procStatuses,
    pubStates,
    q,
    setSearchParams,
    sourceTypes,
    tags,
  ]);

  const currentCursor = cursorStack[cursorStack.length - 1];
  const listParams = useMemo(
    () => ({
      q: q || undefined,
      processing_status: procStatuses.length ? procStatuses : undefined,
      publish_state: pubStates.length ? pubStates : undefined,
      graph_status: graphStatuses.length ? graphStatuses : undefined,
      source_type: sourceTypes.length ? sourceTypes : undefined,
      format: formats.length ? formats : undefined,
      tags: tags.length ? tags : undefined,
      metadata: metaFilters.length ? JSON.stringify(metaFilters) : undefined,
      withdrawn: onlyWithdrawn ? true : undefined,
      sort,
      cursor: currentCursor,
      page_size: pageSize,
    }),
    [
      currentCursor,
      formats,
      graphStatuses,
      metaFilters,
      onlyWithdrawn,
      pageSize,
      procStatuses,
      pubStates,
      q,
      sort,
      sourceTypes,
      tags,
    ],
  );

  const docsQuery = useQuery({
    queryKey: qk.documents(spaceId, kbId, listParams),
    queryFn: () => api.documentsApi.list(spaceId, kbId, listParams),
    enabled: Boolean(spaceId && kbId),
    refetchInterval: (query) => {
      const items = query.state.data?.items ?? [];
      return items.some((d) =>
        documentNeedsPolling(d, apiMode === 'hybrid' || !caps?.features.search),
      )
        ? 3000
        : false;
    },
  });

  const schemaQuery = useQuery({
    queryKey: qk.metadataFields(spaceId, kbId),
    queryFn: () => api.metadataApi.getSchema(spaceId, kbId),
    enabled: Boolean(spaceId && kbId && caps?.features.metadata_schema),
  });

  const tagsQuery = useQuery({
    queryKey: qk.kbTags(spaceId, kbId),
    queryFn: () => api.metadataApi.listTags(spaceId, kbId),
    enabled: Boolean(spaceId && kbId && caps?.features.metadata_schema),
  });

  const retryMutation = useMutation({
    mutationFn: (versionId: string) => api.versionsApi.retry(spaceId, kbId, versionId),
    onSuccess: () => {
      message.success('已重新入队处理');
      void queryClient.invalidateQueries({
        queryKey: ['spaces', spaceId, 'kb', kbId, 'documents'],
      });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '重试失败'),
  });

  const withdrawMutation = useMutation({
    mutationFn: ({ docId, reason }: { docId: string; reason: string }) =>
      api.documentsApi.withdraw(spaceId, kbId, docId, { reason }),
    onSuccess: (doc) => {
      setWithdrawTarget(null);
      message.success('已紧急撤下，立即退出在线检索');
      const kbKey = qk.kb(spaceId, kbId);
      void queryClient.invalidateQueries({ queryKey: [...kbKey, 'documents'] });
      void queryClient.invalidateQueries({ queryKey: qk.document(spaceId, kbId, doc.id) });
      void queryClient.invalidateQueries({ queryKey: kbKey, exact: true });
      void queryClient.invalidateQueries({ queryKey: qk.kbs(spaceId).slice(0, 3) });
      void queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : t.documentLifecycle.withdrawalFailed),
  });

  const restoreMutation = useMutation({
    mutationFn: (docId: string) => api.documentsApi.restore(spaceId, kbId, docId),
    onSuccess: (restoring) => {
      message.success(t.documentLifecycle.restoreQueued);
      queryClient.setQueryData(qk.document(spaceId, kbId, restoring.id), restoring);
      void queryClient.invalidateQueries({ queryKey: [...qk.kb(spaceId, kbId), 'documents'] });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : t.documentLifecycle.restoreFailed),
  });

  const deleteMutation = useMutation({
    mutationFn: (docId: string) => api.documentsApi.remove(spaceId, kbId, docId),
    onSuccess: () => {
      setDeleteTarget(null);
      message.success('已提交删除任务');
      void queryClient.invalidateQueries({
        queryKey: ['spaces', spaceId, 'kb', kbId, 'documents'],
      });
    },
  });

  const batchReparseMutation = useMutation({
    mutationFn: ({ docIds, ack }: { docIds: string[]; ack: boolean }) =>
      api.batchesApi.create(spaceId, kbId, {
        type: 'reparse',
        document_ids: docIds,
        acknowledge_manual_changes: ack,
      }, crypto.randomUUID()),
    onSuccess: (batch) => {
      setBatchAckDocs(null);
      setSelectedRowKeys([]);
      message.success('已创建批量重解析任务');
      navigate(`/s/${spaceId}/kb/${kbId}/batches/${batch.id}`);
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'manual_changes_unacknowledged') {
        const docs = Array.isArray(err.details?.documents)
          ? (err.details.documents as Array<{ id: string; title: string }>)
          : [];
        setBatchAckDocs(docs);
      } else {
        message.error(err instanceof Error ? err.message : '批量重解析失败');
      }
    },
  });

  const isArchived = kb?.status === 'archived';
  const batchReparseEnabled = !isArchived && can('batch.manage') && can('doc.reparse') && Boolean(caps?.features.batches && caps.features.reparse);
  const batchLimit = caps?.upload.max_files_per_batch ?? 20;
  const hasFilters = Boolean(
    q ||
    procStatuses.length ||
    pubStates.length ||
    graphStatuses.length ||
    sourceTypes.length ||
    formats.length ||
    tags.length ||
    onlyWithdrawn ||
    metaFilters.length,
  );

  const resetFilters = () => {
    setQInput('');
    setQ('');
    setProcStatuses([]);
    setPubStates([]);
    setGraphStatuses([]);
    setSourceTypes([]);
    setFormats([]);
    setTags([]);
    setOnlyWithdrawn(false);
    setMetaFilters([]);
    setCursorStack([]);
  };

  const columns: ColumnsType<DocumentSummary> = [
    {
      title: '文档',
      render: (_, doc) => (
        <Space direction="vertical" size={2}>
          <Space size={6} wrap>
            <Link to={`/s/${spaceId}/kb/${kbId}/documents/${doc.id}`}>
              <strong>{doc.title}</strong>
            </Link>
            {doc.withdrawn && <Tag color="warning">{doc.restore_state === 'pending' ? t.documentLifecycle.restorePending : doc.restore_state === 'blocked' ? t.documentLifecycle.restoreBlocked : t.status.publish.withdrawn}</Tag>}
          </Space>
          <Space size={8} wrap style={{ fontSize: 12, color: '#8c8c8c' }}>
            <Tag style={{ fontSize: 11, marginInlineEnd: 0 }}>
              {doc.source_type === 'upload'
                ? '上传'
                : doc.source_type === 'text'
                  ? '粘贴文本'
                  : '网页'}
            </Tag>
            {doc.latest_version.format && <span>{doc.latest_version.format.toUpperCase()}</span>}
            <span>{formatBytes(doc.latest_version.size_bytes)}</span>
            {doc.source_url && (
              <Tooltip title={doc.source_url}>
                <a
                  href={doc.source_url}
                  target="_blank"
                  rel="noopener noreferrer nofollow"
                  onClick={(e) => e.stopPropagation()}
                >
                  <LinkOutlined /> 来源链接
                </a>
              </Tooltip>
            )}
          </Space>
        </Space>
      ),
    },
    {
      title: '最新处理状态',
      width: 170,
      render: (_, doc) => {
        const v = doc.latest_version;
        return (
          <Space size={6}>
            <StatusTag
              kind="processing"
              value={v.processing_status}
              stage={v.current_stage}
              progress={v.progress}
            />
            {v.error && (
              <Tooltip title={v.error.message}>
                <Tag color="error">查看错误</Tag>
              </Tooltip>
            )}
          </Space>
        );
      },
    },
    {
      title: '生效与发布',
      width: 210,
      render: (_, doc) => {
        const cur = doc.current_version;
        const latest = doc.latest_version;
        return (
          <Space direction="vertical" size={2}>
            <Space size={6}>
              <Badge status={doc.searchable ? 'success' : 'default'} />
              {cur ? (
                <span>{doc.withdrawn ? t.documentLifecycle.withdrawn(cur.number) : t.documentLifecycle.current(cur.number)}</span>
              ) : (
                <StatusTag
                  kind="publish"
                  value={latest.publish_state}
                  hybridPending={
                    apiMode === 'hybrid' &&
                    latest.processing_status === 'completed' &&
                    latest.publish_state === 'pending'
                  }
                />
              )}
            </Space>
            {cur && latest.number > cur.number && (
              <Space size={4}>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  最新 v{latest.number}
                </Typography.Text>
                <StatusTag kind="publish" value={latest.publish_state} size="small" />
              </Space>
            )}
          </Space>
        );
      },
    },
    ...(caps?.features.graph
      ? [
          {
            title: '图谱',
            width: 110,
            render: (_: unknown, doc: DocumentSummary) => (
              <StatusTag kind="graph" value={doc.latest_version.graph_status} />
            ),
          },
        ]
      : []),
    {
      title: '标签与元数据同步',
      width: 180,
      render: (_, doc) => (
        <Space size={4} wrap>
          {doc.tags.slice(0, 3).map((tag) => (
            <Tag key={tag} style={{ fontSize: 11 }}>
              {tag}
            </Tag>
          ))}
          {doc.tags.length > 3 && <Tag style={{ fontSize: 11 }}>+{doc.tags.length - 3}</Tag>}
          {doc.metadata_sync !== 'synced' && (
            <StatusTag kind="sync" value={doc.metadata_sync} size="small" />
          )}
        </Space>
      ),
    },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      width: 120,
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '操作',
      width: 165,
      render: (_, doc) => (
        <Space size={4}>
          <Button
            size="small"
            onClick={() => navigate(`/s/${spaceId}/kb/${kbId}/documents/${doc.id}`)}
          >
            详情
          </Button>
          {!doc.withdrawn && doc.latest_version.publish_state !== 'superseded' && (doc.latest_version.processing_status === 'failed' ||
            (apiMode === 'real' && doc.latest_version.processing_status === 'cancelled')) &&
            can('doc.retry') &&
            !isArchived && (
              <Button
                size="small"
                type="primary"
                ghost
                icon={<ReloadOutlined />}
                loading={retryMutation.isPending}
                onClick={() => retryMutation.mutate(doc.latest_version.id)}
              >
                重试
              </Button>
            )}
          <Dropdown
            menu={{
              items: [
                ...(can('doc.new_version') && caps?.features.versions && !isArchived && !doc.withdrawn &&
                (apiMode !== 'real' || !versionUploadInFlight(doc.latest_version))
                  ? [
                      {
                        key: 'newver',
                        label: '上传新版',
                        onClick: () =>
                          navigate(`/s/${spaceId}/kb/${kbId}/documents/${doc.id}?tab=versions`),
                      },
                    ]
                  : []),
                ...(!isArchived && (doc.restore_state === 'pending' || (!doc.withdrawn && doc.current_version?.publish_state === 'published')) &&
                can('doc.withdraw') &&
                caps?.features.withdraw
                  ? [
                      {
                        key: 'withdraw',
                        label: '紧急撤下',
                        onClick: () => setWithdrawTarget(doc),
                      },
                    ]
                  : []),
                ...(doc.withdrawn && !isArchived && doc.restore_state !== 'pending' && can('doc.restore') && caps?.features.restore &&
                (apiMode !== 'real' || (kb?.channels.bm25 && !kb.channels.vector))
                  ? [
                      {
                        key: 'restore',
                        label: t.documentLifecycle.restoreAction,
                        onClick: () => restoreMutation.mutate(doc.id),
                      },
                    ]
                  : []),
                ...(can('doc.delete')
                  ? [
                      {
                        key: 'delete',
                        label: '删除文档',
                        danger: true,
                        onClick: () => setDeleteTarget(doc),
                      },
                    ]
                  : []),
              ],
            }}
          >
            <Button size="small" icon={<MoreOutlined />} aria-label="更多" />
          </Dropdown>
        </Space>
      ),
    },
  ];

  if (docsQuery.isError) {
    return <ErrorState error={docsQuery.error} onRetry={() => void docsQuery.refetch()} />;
  }

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {isArchived && (
        <Alert
          type="warning"
          showIcon
          title="该知识库已归档，当前仅支持只读查询，不允许导入或更改文档。"
        />
      )}

      <Card>
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            marginBottom: 12,
            flexWrap: 'wrap',
            gap: 12,
          }}
        >
          <Space wrap>
            <Input.Search
              allowClear
              placeholder="搜索文档标题或文件名"
              style={{ width: 230 }}
              value={qInput}
              onChange={(e) => setQInput(e.target.value)}
            />
            <Select
              mode="multiple"
              allowClear
              placeholder="处理状态"
              style={{ minWidth: 140 }}
              value={procStatuses}
              onChange={(v) => {
                setProcStatuses(v);
                setCursorStack([]);
              }}
              options={[
                { value: 'queued', label: '排队中' },
                { value: 'processing', label: '解析中' },
                { value: 'indexing', label: '建索引中' },
                { value: 'completed', label: '已完成' },
                { value: 'failed', label: '失败' },
                { value: 'cancelled', label: '已取消' },
              ]}
            />
            <Select
              mode="multiple"
              allowClear
              placeholder="发布状态"
              style={{ minWidth: 140 }}
              value={pubStates}
              onChange={(v) => {
                setPubStates(v);
                setCursorStack([]);
              }}
              options={[
                { value: 'published', label: '生效中' },
                { value: 'pending', label: '待发布' },
                { value: 'publishing', label: '发布中' },
                { value: 'withdrawn', label: '已撤下' },
              ]}
            />
            <Select
              mode="multiple"
              allowClear
              placeholder="格式"
              style={{ minWidth: 120 }}
              value={formats}
              onChange={(v) => {
                setFormats(v);
                setCursorStack([]);
              }}
              options={(caps?.upload.allowed_extensions &&
              caps.upload.allowed_extensions.length > 0
                ? caps.upload.allowed_extensions
                : ['pdf', 'docx', 'xlsx', 'pptx', 'md', 'txt', 'html', 'doc', 'xls', 'ppt']
              ).map((f) => ({ value: f, label: f.toUpperCase() }))}
            />
            <Space size={4}>
              <Switch size="small" checked={onlyWithdrawn} onChange={setOnlyWithdrawn} />
              <span>仅看已撤下</span>
            </Space>
            <Select
              value={sort}
              style={{ width: 140 }}
              onChange={setSort}
              options={[
                { value: 'updated_at:desc', label: '按更新时间' },
                { value: 'title:asc', label: '按标题 A-Z' },
                { value: 'size_bytes:desc', label: '按文件大小' },
              ]}
            />
          </Space>

          <Can perm="doc.create" feature="upload">
            <Dropdown.Button
              type="primary"
              icon={<DownOutlined />}
              disabled={isArchived}
              onClick={() => {
                setImportTab('upload');
                setImportOpen(true);
              }}
              menu={{
                items: [
                  {
                    key: 'upload',
                    icon: <UploadOutlined />,
                    label: '上传文件',
                    onClick: () => {
                      setImportTab('upload');
                      setImportOpen(true);
                    },
                  },
                  {
                    key: 'text',
                    icon: <PlusOutlined />,
                    label: '粘贴文本 / Markdown',
                    disabled: !caps?.features.text_import,
                    onClick: () => {
                      setImportTab('text');
                      setImportOpen(true);
                    },
                  },
                  {
                    key: 'url',
                    icon: <LinkOutlined />,
                    label: t.urlImport.menu,
                    disabled: !caps?.features.url_import,
                    onClick: () => {
                      setImportTab('url');
                      setImportOpen(true);
                    },
                  },
                ],
              }}
            >
              导入文档
            </Dropdown.Button>
          </Can>
        </div>

        {caps?.features.metadata_schema && schemaQuery.data && (
          <Collapse
            size="small"
            style={{ marginBottom: 12 }}
            items={[
              {
                key: 'advanced',
                label: (
                  <Space>
                    <FilterOutlined />
                    <span>标签、来源与自定义元数据高级筛选</span>
                  </Space>
                ),
                children: (
                  <Space direction="vertical" size={10} style={{ width: '100%' }}>
                    <Space wrap>
                      <Select
                        mode="multiple"
                        allowClear
                        placeholder="按标签筛选"
                        style={{ minWidth: 200 }}
                        value={tags}
                        onChange={setTags}
                        options={(tagsQuery.data?.tags ?? []).map((x) => ({
                          value: x.name,
                          label: `${x.name} (${x.count})`,
                        }))}
                      />
                      <Select
                        mode="multiple"
                        allowClear
                        placeholder="来源类型"
                        style={{ minWidth: 160 }}
                        value={sourceTypes}
                        onChange={setSourceTypes}
                        options={[
                          { value: 'upload', label: '文件上传' },
                          { value: 'text', label: '粘贴文本' },
                          { value: 'url', label: '网页导入' },
                        ]}
                      />
                      <Select
                        mode="multiple"
                        allowClear
                        placeholder="图谱状态"
                        style={{ minWidth: 160 }}
                        value={graphStatuses}
                        onChange={setGraphStatuses}
                        options={[
                          { value: 'ready', label: '已就绪' },
                          { value: 'running', label: '抽取中' },
                          { value: 'failed', label: '抽取失败' },
                          { value: 'budget_exceeded', label: '超出预算' },
                        ]}
                      />
                    </Space>
                    <MetadataFilterBuilder
                      schema={schemaQuery.data}
                      value={metaFilters}
                      onChange={(next) => {
                        setMetaFilters(next);
                        setCursorStack([]);
                      }}
                    />
                  </Space>
                ),
              },
            ]}
          />
        )}

        {selectedRowKeys.length > 0 && batchReparseEnabled && (
          <Alert
            type="info"
            style={{ marginBottom: 12 }}
            title={
              <Space>
                <span>已选 {selectedRowKeys.length} 篇文档</span>
                <Button
                  size="small"
                  type="primary"
                  loading={batchReparseMutation.isPending}
                  onClick={() =>
                    batchReparseMutation.mutate({ docIds: selectedRowKeys, ack: false })
                  }
                >
                  批量重新解析
                </Button>
                <Button size="small" onClick={() => setSelectedRowKeys([])}>
                  取消选择
                </Button>
              </Space>
            }
          />
        )}

        <Table<DocumentSummary>
          rowKey="id"
          size="middle"
          loading={docsQuery.isLoading}
          dataSource={docsQuery.data?.items ?? []}
          columns={columns}
          pagination={false}
          rowSelection={
            batchReparseEnabled
              ? {
                  selectedRowKeys,
                  getCheckboxProps: (doc) => ({ disabled: !doc.current_version || Boolean(doc.withdrawn) || (apiMode === 'real' && versionUploadInFlight(doc.latest_version)) }),
                  onChange: (keys) => {
                    setSelectedRowKeys(keys.slice(0, batchLimit).map(String));
                    if (keys.length > batchLimit) message.warning(t.documentBatch.limit(batchLimit));
                  },
                }
              : undefined
          }
          locale={{
            emptyText: (
              <EmptyState
                variant={hasFilters ? 'filtered' : 'empty'}
                onResetFilters={resetFilters}
              />
            ),
          }}
        />

        <CursorPagination
          hasPrev={cursorStack.length > 0}
          hasNext={Boolean(docsQuery.data?.next_cursor)}
          pageSize={pageSize}
          total={docsQuery.data?.total}
          loading={docsQuery.isFetching}
          onPrev={() => setCursorStack((s) => s.slice(0, -1))}
          onNext={() => {
            const next = docsQuery.data?.next_cursor;
            if (next) setCursorStack((s) => [...s, next]);
          }}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setCursorStack([]);
          }}
        />
      </Card>

      <ImportDrawer
        open={importOpen}
        spaceId={spaceId}
        kbId={kbId}
        initialTab={importTab}
        onClose={() => setImportOpen(false)}
      />

      <ConfirmDangerModal
        open={Boolean(withdrawTarget)}
        title="紧急撤下文档"
        description={t.documentLifecycle.withdrawalConfirmation(withdrawTarget?.title ?? '')}
        confirmText="确认撤下"
        requireReason
        reasonPlaceholder={t.documentLifecycle.withdrawalReasonPlaceholder}
        loading={withdrawMutation.isPending}
        onConfirm={({ reason }) => {
          if (withdrawTarget && reason) {
            withdrawMutation.mutate({ docId: withdrawTarget.id, reason });
          }
        }}
        onCancel={() => setWithdrawTarget(null)}
      />

      <ConfirmDangerModal
        open={Boolean(deleteTarget)}
        title="删除文档"
        description="将逻辑删除文档并异步清理检索索引及图谱孤立事实。"
        requireText={deleteTarget?.title}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        onCancel={() => setDeleteTarget(null)}
      />

      <Modal
        open={Boolean(batchAckDocs)}
        title="批量重解析确认：部分文档存在人工修改"
        okText="确认继续批量重解析"
        onOk={() => batchReparseMutation.mutate({ docIds: selectedRowKeys, ack: true })}
        onCancel={() => setBatchAckDocs(null)}
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          title="以下文档当前生效版本包含人工修订或停用记录，重解析将生成新版本并从原件重新切片（历史修改保留在原版本）："
        />
        {(batchAckDocs ?? []).map((d) => (
          <div key={d.id} style={{ padding: '4px 0' }}>
            • {d.title}
          </div>
        ))}
      </Modal>
    </Space>
  );
}
