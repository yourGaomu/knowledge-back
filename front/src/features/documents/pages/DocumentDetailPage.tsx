import {
  DownloadOutlined,
  EyeOutlined,
  LinkOutlined,
  ReloadOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Checkbox,
  Collapse,
  Descriptions,
  Form,
  Input,
  Modal,
  Select,
  Skeleton,
  Space,
  Table,
  Tabs,
  Tag,
  Timeline,
  Tooltip,
  Typography,
  Upload,
} from 'antd';
import dayjs from 'dayjs';
import { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { api, ApiError, apiMode, qk } from '@/api';
import type { Chunk, MetadataValue, Stage, VersionSummary } from '@/api/types';
import {
  Can,
  ConfirmDangerModal,
  CursorPagination,
  EmptyState,
  ErrorState,
  IdCopy,
  LocatorBadge,
  ManualChangesConfirmModal,
  MetadataFieldsForm,
  PageHeader,
  StatusTag,
  TimeText,
} from '@/components';
import { ChunkDrawer } from '@/features/chunks/components/ChunkDrawer';
import { PreviewDrawer } from '@/features/preview/components/PreviewDrawer';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';
import { useUrlState } from '@/hooks/useUrlState';
import { t } from '@/locales/zh-CN';
import { validateUploadFile } from '@/utils/file';
import { newUploadId } from '@/utils/uploadId';
import { formatBytes, formatDurationMs } from '@/utils/format';
import { documentNeedsPolling, isProcessingTerminal, versionNeedsPolling, versionUploadInFlight } from '@/utils/status';

function VirtualChunkList({
  chunks,
  onSelectChunk,
  onOpenPreview,
}: {
  chunks: Chunk[];
  onSelectChunk?: (chunk: Chunk) => void;
  onOpenPreview: (chunk: Chunk) => void;
}) {
  const parentRef = useRef<HTMLDivElement | null>(null);
  const virtualizer = useVirtualizer({
    count: chunks.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 112,
    overscan: 8,
  });

  return (
    <div
      ref={parentRef}
      style={{ height: 560, overflowY: 'auto', border: '1px solid #f0f0f0', borderRadius: 6 }}
    >
      <div style={{ height: virtualizer.getTotalSize(), position: 'relative' }}>
        {virtualizer.getVirtualItems().map((vRow) => {
          const chunk = chunks[vRow.index];
          if (!chunk) return null;
          return (
            <div
              key={chunk.id}
              style={{
                position: 'absolute',
                top: 0,
                left: 0,
                width: '100%',
                transform: `translateY(${vRow.start}px)`,
                padding: '10px 14px',
                borderBottom: '1px solid #f0f0f0',
                background: chunk.status === 'disabled' ? '#fafafa' : '#ffffff',
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                <Space size={8}>
                  <Tag>#{chunk.ordinal}</Tag>
                  <StatusTag kind="chunk" value={chunk.status} size="small" />
                  {chunk.edited && <Tag color="blue">已修订 v{chunk.revision}</Tag>}
                  <LocatorBadge
                    locator={chunk.locator}
                    headingPath={chunk.heading_path}
                    onClick={() => onOpenPreview(chunk)}
                  />
                </Space>
                {onSelectChunk && (
                  <Button size="small" type="link" onClick={() => onSelectChunk(chunk)}>
                    查看/编辑
                  </Button>
                )}
              </div>
              <Typography.Paragraph
                ellipsis={{ rows: 2 }}
                style={{
                  marginBottom: 0,
                  color: chunk.status === 'disabled' ? '#8c8c8c' : undefined,
                  textDecoration: chunk.status === 'disabled' ? 'line-through' : undefined,
                }}
              >
                {chunk.text}
              </Typography.Paragraph>
            </div>
          );
        })}
      </div>
    </div>
  );
}

export default function DocumentDetailPage() {
  const { spaceId = '', kbId = '', docId = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const can = usePermission();
  const { data: kb } = useCurrentKb();
  const { data: caps } = useCapabilities();

  const [tab, setTab] = useUrlState('tab', 'chunks');
  const [urlVersion, setUrlVersion] = useUrlState('version', '');
  const [urlChunk, setUrlChunk] = useUrlState('chunk', '');

  const [chunkSearch, setChunkSearch] = useState('');
  const [chunkStatusFilter, setChunkStatusFilter] = useState<'enabled' | 'disabled' | undefined>();
  const [onlyEdited, setOnlyEdited] = useState(false);
  const [chunkCursorStack, setChunkCursorStack] = useState<string[]>([]);
  const [chunkPageSize, setChunkPageSize] = useState(50);

  const [uploadNewVerOpen, setUploadNewVerOpen] = useState(false);
  const [newVerFile, setNewVerFile] = useState<File | null>(null);
  const [manualAckAction, setManualAckAction] = useState<'new_version' | 'reparse' | null>(null);
  const [withdrawOpen, setWithdrawOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [previewState, setPreviewState] = useState<{
    open: boolean;
    versionId: string;
    locator?: Chunk['locator'];
  } | null>(null);
  const [metaForm] = Form.useForm();

  const docQuery = useQuery({
    queryKey: qk.document(spaceId, kbId, docId),
    queryFn: () => api.documentsApi.get(spaceId, kbId, docId),
    enabled: Boolean(spaceId && kbId && docId),
    refetchInterval: (query) => {
      const d = query.state.data;
      return d && documentNeedsPolling(d, !caps?.features.search) ? 3000 : false;
    },
  });

  const versionsQuery = useQuery({
    queryKey: qk.versions(spaceId, kbId, docId),
    queryFn: () => api.documentsApi.listVersions(spaceId, kbId, docId),
    enabled: Boolean(spaceId && kbId && docId),
    refetchInterval: (query) =>
      docQuery.data?.restore_state === 'pending' ||
      (!docQuery.data?.withdrawn && query.state.data?.some((v) => versionNeedsPolling(v, !caps?.features.search))) ? 3000 : false,
  });

  const doc = docQuery.data;
  const restorePending = doc?.restore_state === 'pending';
  const restoreWasPending = useRef(false);
  useEffect(() => {
    const completed = restoreWasPending.current && !restorePending && doc && !doc.withdrawn;
    restoreWasPending.current = restorePending;
    if (!completed) return;
    void queryClient.invalidateQueries({ queryKey: qk.versions(spaceId, kbId, docId) });
    void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId), exact: true });
    void queryClient.invalidateQueries({ queryKey: qk.kbs(spaceId).slice(0, 3) });
    void queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) });
  }, [restorePending, doc, docId, kbId, queryClient, spaceId]);
  const versionList = useMemo(() => versionsQuery.data ?? [], [versionsQuery.data]);

  const activeVersionId = useMemo(() => {
    if (urlVersion && versionList.some((v) => v.id === urlVersion)) return urlVersion;
    if (tab === 'timeline') return doc?.latest_version.id ?? '';
    return doc?.current_version?.id ?? doc?.latest_version.id ?? '';
  }, [doc, tab, urlVersion, versionList]);

  const activeVersion: VersionSummary | undefined =
    versionList.find((v) => v.id === activeVersionId) ?? doc?.latest_version;

  const chunkCursor = chunkCursorStack[chunkCursorStack.length - 1];
  const chunkParams = {
    cursor: chunkCursor,
    page_size: chunkPageSize,
    q: chunkSearch.trim() || undefined,
    status: chunkStatusFilter,
    edited: onlyEdited ? true : undefined,
  };

  const chunksQuery = useQuery({
    queryKey: qk.chunks(spaceId, kbId, activeVersionId, chunkParams),
    queryFn: () => api.versionsApi.chunks(spaceId, kbId, activeVersionId, chunkParams),
    enabled:
      Boolean(activeVersionId) &&
      tab === 'chunks' &&
      activeVersion?.processing_status === 'completed',
  });

  const attemptsQuery = useQuery({
    queryKey: qk.attempts(spaceId, kbId, activeVersionId),
    queryFn: () => api.versionsApi.attempts(spaceId, kbId, activeVersionId),
    enabled: Boolean(activeVersionId) && tab === 'timeline',
    refetchInterval: (q) => {
      const list = q.state.data ?? [];
      return list.some((a) => !isProcessingTerminal(a.status)) ? 2000 : false;
    },
  });

  const schemaQuery = useQuery({
    queryKey: qk.metadataFields(spaceId, kbId),
    queryFn: () => api.metadataApi.getSchema(spaceId, kbId),
    enabled: tab === 'metadata' && Boolean(caps?.features.metadata_schema),
  });

  const tagsQuery = useQuery({
    queryKey: qk.kbTags(spaceId, kbId),
    queryFn: () => api.metadataApi.listTags(spaceId, kbId),
    enabled: tab === 'metadata' && Boolean(caps?.features.metadata_schema),
  });

  const docGraphQuery = useQuery({
    queryKey: qk.documentGraph(spaceId, kbId, docId),
    queryFn: () => api.documentsApi.graph(spaceId, kbId, docId),
    enabled: tab === 'graph' && Boolean(caps?.features.graph),
  });

  useEffect(() => {
    if (!doc || tab !== 'metadata') return;
    const metaValues: Record<string, unknown> = { ...doc.metadata };
    for (const field of schemaQuery.data?.fields ?? []) {
      if (field.type === 'date' && typeof metaValues[field.key] === 'string') {
        metaValues[field.key] = dayjs(metaValues[field.key] as string);
      }
    }
    metaForm.setFieldsValue({
      tags: doc.tags,
      builtin: {
        doc_type: doc.builtin.doc_type ?? undefined,
        source: doc.builtin.source ?? undefined,
        created_date: doc.builtin.created_date ? dayjs(doc.builtin.created_date) : undefined,
        effective_date: doc.builtin.effective_date ? dayjs(doc.builtin.effective_date) : undefined,
      },
      metadata: metaValues,
    });
  }, [doc, metaForm, schemaQuery.data, tab]);

  const invalidateDoc = () => {
    void queryClient.invalidateQueries({ queryKey: qk.document(spaceId, kbId, docId) });
    void queryClient.invalidateQueries({ queryKey: qk.versions(spaceId, kbId, docId) });
    void queryClient.invalidateQueries({ queryKey: [...qk.kb(spaceId, kbId), 'documents'] });
    void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId), exact: true });
    void queryClient.invalidateQueries({ queryKey: qk.kbs(spaceId).slice(0, 3) });
    void queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) });
  };

  const uploadNewVersionMutation = useMutation({
    mutationFn: ({ file, ack }: { file: File; ack: boolean }) =>
      api.documentsApi.uploadNewVersion(spaceId, kbId, docId, {
        file,
        acknowledgeManualChanges: ack,
        resumable: caps?.upload.resumable && caps.upload.part_bytes && caps.upload.parallel_parts
          ? { part_bytes: caps.upload.part_bytes, parallel_parts: caps.upload.parallel_parts }
          : undefined,
        idempotencyKey: caps?.upload.resumable ? undefined : newUploadId(),
      }),
    onSuccess: (ver) => {
      setUploadNewVerOpen(false);
      setNewVerFile(null);
      setManualAckAction(null);
      message.success(`已上传新版 v${ver.number}，正在后台处理`);
      invalidateDoc();
      setUrlVersion(ver.id);
      setTab('timeline');
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'manual_changes_unacknowledged') {
        setManualAckAction('new_version');
      } else {
        message.error(err instanceof Error ? err.message : '上传新版失败');
      }
    },
  });

  const reparseMutation = useMutation({
    mutationFn: (ack: boolean) =>
      api.documentsApi.reparse(spaceId, kbId, docId, { acknowledge_manual_changes: ack }, crypto.randomUUID()),
    onSuccess: (ver) => {
      setManualAckAction(null);
      message.success(`已发起重新解析（v${ver.number}）`);
      invalidateDoc();
      setUrlVersion(ver.id);
      setTab('timeline');
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'manual_changes_unacknowledged') {
        setManualAckAction('reparse');
      } else {
        message.error(err instanceof Error ? err.message : '重解析失败');
      }
    },
  });

  const retryVersionMutation = useMutation({
    mutationFn: (vid: string) => api.versionsApi.retry(spaceId, kbId, vid),
    onSuccess: () => {
      message.success('已重新提交处理');
      invalidateDoc();
      void queryClient.invalidateQueries({ queryKey: qk.attempts(spaceId, kbId, activeVersionId) });
    },
  });

  const cancelVersionMutation = useMutation({
    mutationFn: (vid: string) => api.versionsApi.cancel(spaceId, kbId, vid),
    onSuccess: () => {
      message.success('已取消处理');
      invalidateDoc();
    },
  });

  const retryGraphMutation = useMutation({
    mutationFn: (vid: string) => api.versionsApi.retryGraph(spaceId, kbId, vid),
    onSuccess: () => {
      message.success('已重新发起图谱抽取');
      invalidateDoc();
      void queryClient.invalidateQueries({ queryKey: qk.documentGraph(spaceId, kbId, docId) });
    },
  });

  const patchMetaMutation = useMutation({
    mutationFn: (vals: Record<string, unknown>) => {
      const rawBuiltin = (vals.builtin as Record<string, unknown> | undefined) ?? {};
      const rawMeta = (vals.metadata as Record<string, unknown> | undefined) ?? {};
      const metadata: Record<string, MetadataValue> = {};
      for (const [k, v] of Object.entries(rawMeta)) {
        metadata[k] = dayjs.isDayjs(v) ? v.format('YYYY-MM-DD') : ((v as MetadataValue) ?? null);
      }
      return api.documentsApi.patch(spaceId, kbId, docId, {
        tags: (vals.tags as string[]) ?? [],
        builtin: {
          doc_type: (rawBuiltin.doc_type as string) || null,
          source: (rawBuiltin.source as string) || null,
          created_date: dayjs.isDayjs(rawBuiltin.created_date)
            ? rawBuiltin.created_date.format('YYYY-MM-DD')
            : null,
          effective_date: dayjs.isDayjs(rawBuiltin.effective_date)
            ? rawBuiltin.effective_date.format('YYYY-MM-DD')
            : null,
        },
        metadata,
        expected_metadata_version: doc!.metadata_version,
      });
    },
    onSuccess: () => {
      message.success('元数据已保存，索引过滤投影异步同步中');
      invalidateDoc();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '保存失败'),
  });

  const withdrawMutation = useMutation({
    mutationFn: (reason: string) => api.documentsApi.withdraw(spaceId, kbId, docId, { reason }),
    onSuccess: () => {
      setWithdrawOpen(false);
      message.success('文档已紧急撤下');
      invalidateDoc();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : t.documentLifecycle.withdrawalFailed),
  });

  const restoreMutation = useMutation({
    mutationFn: () => api.documentsApi.restore(spaceId, kbId, docId),
    onSuccess: (restoring) => {
      queryClient.setQueryData(qk.document(spaceId, kbId, docId), restoring);
      message.success(t.documentLifecycle.restoreQueued);
      invalidateDoc();
    },
    onError: (err) => message.error(err instanceof Error ? err.message : t.documentLifecycle.restoreFailed),
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.documentsApi.remove(spaceId, kbId, docId),
    onSuccess: () => {
      setDeleteOpen(false);
      message.success('文档已提交删除');
      navigate(`/s/${spaceId}/kb/${kbId}/documents`, { replace: true });
    },
  });

  if (docQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 8 }} />;
  }
  if (docQuery.isError || !doc) {
    return <ErrorState error={docQuery.error} onRetry={() => void docQuery.refetch()} />;
  }

  const chunkItems = chunksQuery.data?.items ?? [];
  const hasManualChanges = Boolean(
    doc.current_version?.manual_changes &&
    doc.current_version.manual_changes.edited_chunks +
      doc.current_version.manual_changes.disabled_chunks >
      0,
  );
  const originalUrl = activeVersion
    ? api.versionsApi.originalUrl(spaceId, kbId, activeVersion.id, 'attachment')
    : '';
  const uploadingReplacement = versionUploadInFlight(doc.latest_version);
  const showGraphTab = Boolean(caps?.features.graph);
  const showMetadataForm = apiMode !== 'real' || Boolean(caps?.features.metadata_schema);
  const showMetadataTab = showMetadataForm || doc.tags.length > 0;
  const visibleTabKeys = [
    'chunks',
    'versions',
    'timeline',
    ...(showMetadataTab ? ['metadata'] : []),
    ...(showGraphTab ? ['graph'] : []),
  ];
  const activeTab = visibleTabKeys.includes(tab) ? tab : 'chunks';

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <PageHeader
        title={doc.title}
        backTo={`/s/${spaceId}/kb/${kbId}/documents`}
        subtitle={
          <Space wrap size={12}>
            <Tag>{doc.source_type}</Tag>
            {doc.source_url && (
              <a href={doc.source_url} target="_blank" rel="noopener noreferrer nofollow">
                <LinkOutlined /> {doc.source_url}
              </a>
            )}
            <span>
              创建于 <TimeText value={doc.created_at} />
            </span>
          </Space>
        }
        tags={
          <Space wrap>
            {doc.current_version ? (
              <Tag color={doc.withdrawn ? 'warning' : 'success'}>
                {doc.withdrawn ? t.documentLifecycle.withdrawn(doc.current_version.number) : t.documentLifecycle.current(doc.current_version.number)}
              </Tag>
            ) : (
              <Tag>暂无生效版本</Tag>
            )}
            <Tag color="blue">最新：v{doc.latest_version.number}</Tag>
            <StatusTag
              kind="processing"
              value={doc.latest_version.processing_status}
              stage={doc.latest_version.current_stage}
            />
          </Space>
        }
        extra={
          <Space wrap>
            {activeVersion?.processing_status === 'completed' && caps?.features.ir_preview && (
              <Button
                icon={<EyeOutlined />}
                onClick={() => setPreviewState({ open: true, versionId: activeVersion.id })}
              >
                预览解析结果
              </Button>
            )}
            <Can perm="doc.new_version" feature="versions">
              <Button icon={<UploadOutlined />} disabled={Boolean(doc.withdrawn || kb?.status === 'archived' || (apiMode === 'real' && uploadingReplacement))} onClick={() => setUploadNewVerOpen(true)}>
                上传新版
              </Button>
            </Can>
            <Can perm="doc.reparse" feature="reparse">
              <Button
                icon={<ReloadOutlined />}
                loading={reparseMutation.isPending}
                disabled={Boolean(!doc.current_version || doc.withdrawn || kb?.status === 'archived' || (apiMode === 'real' && uploadingReplacement))}
                onClick={() => {
                  if (hasManualChanges) {
                    setManualAckAction('reparse');
                  } else {
                    reparseMutation.mutate(false);
                  }
                }}
              >
                重新解析
              </Button>
            </Can>
            {originalUrl &&
              (kb?.access.can_download ? (
                <Button icon={<DownloadOutlined />} href={originalUrl} target="_blank">
                  下载原件
                </Button>
              ) : (
                <Tooltip title="Viewer 默认仅支持在线预览，需空间管理员为此知识库开启下载授权后方可下载原件">
                  <Button icon={<DownloadOutlined />} disabled>
                    下载原件
                  </Button>
                </Tooltip>
              ))}
            {kb?.status !== 'archived' && (restorePending || (!doc.withdrawn && doc.current_version?.publish_state === 'published')) && (
              <Can perm="doc.withdraw" feature="withdraw">
                <Button onClick={() => setWithdrawOpen(true)}>紧急撤下</Button>
              </Can>
            )}
            <Can perm="doc.delete">
              <Button danger onClick={() => setDeleteOpen(true)}>
                删除
              </Button>
            </Can>
          </Space>
        }
      />

      {doc.withdrawn && (
        <Alert
          type="warning"
          showIcon
          title={restorePending ? t.documentLifecycle.restorePending : doc.restore_state === 'blocked' ? t.documentLifecycle.restoreBlocked : `该文档已紧急撤下（操作人：${doc.withdrawn.by.display_name}）`}
          description={t.documentLifecycle.withdrawnDescription(doc.withdrawn.reason)}
          action={
            <Can perm="doc.restore" feature="restore">
              <Button size="small" type="primary" disabled={restorePending || kb?.status === 'archived' || (apiMode === 'real' && (!kb?.channels.bm25 || kb?.channels.vector))} loading={restoreMutation.isPending} onClick={() => restoreMutation.mutate()}>
                {t.documentLifecycle.restoreAction}
              </Button>
            </Can>
          }
        />
      )}

      {apiMode === 'hybrid' && (
        <Alert
          type="info"
          showIcon
          title="Hybrid 模式：版本列表收集自开发接口，若文档版本超过 500 条历史记录可能不完整。"
        />
      )}

      <Card>
        <Tabs
          activeKey={activeTab}
          onChange={setTab}
          items={[
            {
              key: 'chunks',
              label: '切片列表',
              children: (
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  <Space wrap>
                    <span>查看版本：</span>
                    <Select
                      style={{ minWidth: 260 }}
                      value={activeVersionId}
                      onChange={(vid) => {
                        setUrlVersion(vid);
                        setChunkCursorStack([]);
                      }}
                      options={versionList.map((v) => ({
                        value: v.id,
                        label: `v${v.number} · ${v.filename}${doc.current_version?.id === v.id ? '（生效中）' : ''}`,
                      }))}
                    />
                    <Input.Search
                      allowClear
                      placeholder="搜索切片正文"
                      style={{ width: 220 }}
                      value={chunkSearch}
                      onChange={(e) => {
                        setChunkSearch(e.target.value);
                        setChunkCursorStack([]);
                      }}
                    />
                    <Select
                      allowClear
                      placeholder="启用状态"
                      style={{ width: 120 }}
                      value={chunkStatusFilter}
                      onChange={setChunkStatusFilter}
                      options={[
                        { value: 'enabled', label: '启用' },
                        { value: 'disabled', label: '已停用' },
                      ]}
                    />
                    <Checkbox
                      checked={onlyEdited}
                      onChange={(e) => setOnlyEdited(e.target.checked)}
                    >
                      仅看人工修订
                    </Checkbox>
                  </Space>

                  {activeVersion?.processing_status !== 'completed' ? (
                    <EmptyState description="当前所选版本尚未完成解析切片，请前往「处理时间线」查看进度。" />
                  ) : chunksQuery.isLoading ? (
                    <Skeleton active paragraph={{ rows: 5 }} />
                  ) : chunkItems.length === 0 ? (
                    <EmptyState description="暂无切片数据" />
                  ) : chunkItems.length > 200 ? (
                    <VirtualChunkList
                      chunks={chunkItems}
                      onSelectChunk={apiMode === 'hybrid' ? undefined : (c) => setUrlChunk(c.id)}
                      onOpenPreview={(c) =>
                        setPreviewState({ open: true, versionId: c.version_id, locator: c.locator })
                      }
                    />
                  ) : (
                    <Table<Chunk>
                      rowKey="id"
                      size="middle"
                      dataSource={chunkItems}
                      pagination={false}
                      columns={[
                        {
                          title: '#',
                          dataIndex: 'ordinal',
                          width: 70,
                          render: (o: number) => `#${o}`,
                        },
                        {
                          title: '正文摘要',
                          render: (_, c) => (
                            <div>
                              <Space size={6} style={{ marginBottom: 4 }}>
                                <StatusTag kind="chunk" value={c.status} size="small" />
                                {c.edited && <Tag color="blue">已修订 v{c.revision}</Tag>}
                                <LocatorBadge
                                  locator={c.locator}
                                  headingPath={c.heading_path}
                                  onClick={() =>
                                    setPreviewState({
                                      open: true,
                                      versionId: c.version_id,
                                      locator: c.locator,
                                    })
                                  }
                                />
                              </Space>
                              <Typography.Paragraph
                                ellipsis={{ rows: 2 }}
                                style={{
                                  marginBottom: 0,
                                  color: c.status === 'disabled' ? '#8c8c8c' : undefined,
                                  textDecoration:
                                    c.status === 'disabled' ? 'line-through' : undefined,
                                }}
                              >
                                {c.text}
                              </Typography.Paragraph>
                            </div>
                          ),
                        },
                        {
                          title: '索引同步',
                          width: kb?.channels.vector ? 210 : 120,
                          render: (_, c) => (
                            <Space size={6}>
                              <span>
                                BM25{' '}
                                <StatusTag kind="sync" value={c.index_sync.bm25} size="small" />
                              </span>
                              {kb?.channels.vector && (
                                <span>
                                  向量{' '}
                                  <StatusTag kind="sync" value={c.index_sync.vector} size="small" />
                                </span>
                              )}
                            </Space>
                          ),
                        },
                        {
                          title: '操作',
                          width: 140,
                          render: (_, c) => (
                            <Space size={4}>
                              {apiMode !== 'hybrid' && (
                                <Button size="small" onClick={() => setUrlChunk(c.id)}>
                                  查看/编辑
                                </Button>
                              )}
                              <Button
                                size="small"
                                icon={<EyeOutlined />}
                                aria-label="定位原文"
                                onClick={() =>
                                  setPreviewState({
                                    open: true,
                                    versionId: c.version_id,
                                    locator: c.locator,
                                  })
                                }
                              />
                            </Space>
                          ),
                        },
                      ]}
                    />
                  )}

                  <CursorPagination
                    hasPrev={chunkCursorStack.length > 0}
                    hasNext={Boolean(chunksQuery.data?.next_cursor)}
                    pageSize={chunkPageSize}
                    total={chunksQuery.data?.total}
                    loading={chunksQuery.isFetching}
                    onPrev={() => setChunkCursorStack((s) => s.slice(0, -1))}
                    onNext={() => {
                      const next = chunksQuery.data?.next_cursor;
                      if (next) setChunkCursorStack((s) => [...s, next]);
                    }}
                    onPageSizeChange={(size) => {
                      setChunkPageSize(size);
                      setChunkCursorStack([]);
                    }}
                  />
                </Space>
              ),
            },
            {
              key: 'versions',
              label: `版本历史 (${versionList.length})`,
              children: (
                <Table<VersionSummary>
                  rowKey="id"
                  size="middle"
                  dataSource={versionList}
                  pagination={false}
                  columns={[
                    {
                      title: '版本',
                      render: (_, v) => (
                        <Space>
                          <strong>v{v.number}</strong>
                          {doc.current_version?.id === v.id && <Tag color="success">生效中</Tag>}
                        </Space>
                      ),
                    },
                    { title: '文件名', dataIndex: 'filename' },
                    {
                      title: 'SHA-256',
                      dataIndex: 'sha256',
                      render: (s: string) => <IdCopy value={s} />,
                    },
                    {
                      title: '大小',
                      dataIndex: 'size_bytes',
                      render: (b: number | null) => formatBytes(b),
                    },
                    {
                      title: '处理 / 发布 / 图谱',
                      render: (_, v) => (
                        <Space size={4} wrap>
                          <StatusTag kind="processing" value={v.processing_status} />
                          <StatusTag kind="publish" value={v.publish_state} />
                          <StatusTag kind="graph" value={v.graph_status} />
                        </Space>
                      ),
                    },
                    {
                      title: '人工修改',
                      render: (_, v) =>
                        v.manual_changes
                          ? `修订 ${v.manual_changes.edited_chunks} / 停用 ${v.manual_changes.disabled_chunks}`
                          : '-',
                    },
                    {
                      title: '创建时间',
                      dataIndex: 'created_at',
                      render: (val: string) => <TimeText value={val} />,
                    },
                    {
                      title: '操作',
                      render: (_, v) => (
                        <Space size={4}>
                          <Button
                            size="small"
                            onClick={() => {
                              setUrlVersion(v.id);
                              setTab('chunks');
                            }}
                          >
                            切片
                          </Button>
                          <Button
                            size="small"
                            onClick={() => {
                              setUrlVersion(v.id);
                              setTab('timeline');
                            }}
                          >
                            时间线
                          </Button>
                          {!doc.withdrawn && v.publish_state !== 'superseded' && (apiMode !== 'real' || v.id === doc.latest_version.id) && (v.processing_status === 'failed' ||
                            (apiMode === 'real' && v.processing_status === 'cancelled')) &&
                            can('doc.retry') && (
                              <Button
                                size="small"
                                type="primary"
                                onClick={() => retryVersionMutation.mutate(v.id)}
                              >
                                重试
                              </Button>
                            )}
                        </Space>
                      ),
                    },
                  ]}
                />
              ),
            },
            {
              key: 'timeline',
              label: '处理时间线',
              children: (
                <Space direction="vertical" size={14} style={{ width: '100%' }}>
                  <Space wrap>
                    <span>版本：</span>
                    <Select
                      style={{ minWidth: 260 }}
                      value={activeVersionId}
                      onChange={setUrlVersion}
                      options={versionList.map((v) => ({
                        value: v.id,
                        label: `v${v.number} · ${v.filename}`,
                      }))}
                    />
                    {!doc.withdrawn && activeVersion?.publish_state !== 'superseded' && (apiMode !== 'real' || activeVersion?.id === doc.latest_version.id) && (activeVersion?.processing_status === 'failed' ||
                      (apiMode === 'real' && activeVersion?.processing_status === 'cancelled')) &&
                      can('doc.retry') && (
                        <Button
                          type="primary"
                          loading={retryVersionMutation.isPending}
                          onClick={() => retryVersionMutation.mutate(activeVersion.id)}
                        >
                          重试当前版本
                        </Button>
                      )}
                    {activeVersion &&
                      ['queued', 'processing', 'indexing'].includes(
                        activeVersion.processing_status,
                      ) &&
                      can('doc.cancel') &&
                      caps?.features.cancel && (
                        <Button
                          danger
                          loading={cancelVersionMutation.isPending}
                          onClick={() => cancelVersionMutation.mutate(activeVersion.id)}
                        >
                          取消处理
                        </Button>
                      )}
                  </Space>

                  {attemptsQuery.isLoading ? (
                    <Skeleton active />
                  ) : (attemptsQuery.data ?? []).length === 0 ? (
                    <EmptyState description="暂无 Attempt 阶段记录" />
                  ) : (
                    <Collapse
                      defaultActiveKey={[attemptsQuery.data![0]!.id]}
                      items={(attemptsQuery.data ?? []).map((att) => ({
                        key: att.id,
                        label: (
                          <Space wrap>
                            <strong>Attempt #{att.number}</strong>
                            <StatusTag kind="processing" value={att.status} />
                            <Tag>{att.trigger}</Tag>
                            <Tag color={att.queue === 'heavy' ? 'orange' : 'cyan'}>
                              {att.queue === 'heavy' ? '重解析队列' : '轻解析队列'}
                            </Tag>
                            {att.stale && <Tag color="default">已过期（不会覆盖新版结果）</Tag>}
                          </Space>
                        ),
                        children:
                          att.stages.length > 0 ? (
                            <Timeline
                              items={att.stages.map((st: Stage) => {
                                const dur =
                                  st.started_at && st.finished_at
                                    ? formatDurationMs(
                                        Date.parse(st.finished_at) - Date.parse(st.started_at),
                                      )
                                    : null;
                                return {
                                  color:
                                    st.status === 'succeeded'
                                      ? 'green'
                                      : st.status === 'failed'
                                        ? 'red'
                                        : st.status === 'running'
                                          ? 'blue'
                                          : 'gray',
                                  children: (
                                    <Space direction="vertical" size={2}>
                                      <Space wrap>
                                        <strong>{t.status.stage[st.name] ?? st.name}</strong>
                                        <Tag>{st.status}</Tag>
                                        {dur && (
                                          <Typography.Text type="secondary">{dur}</Typography.Text>
                                        )}
                                      </Space>
                                      {st.counts && (
                                        <Space size={6} wrap>
                                          {Object.entries(st.counts).map(([k, v]) => (
                                            <Tag
                                              key={k}
                                              color={k === 'reused_vectors' ? 'green' : 'default'}
                                            >
                                              {k === 'reused_vectors'
                                                ? `复用向量: ${v}`
                                                : `${k}: ${v}`}
                                            </Tag>
                                          ))}
                                        </Space>
                                      )}
                                      {st.error && (
                                        <Alert type="error" showIcon title={st.error.message} />
                                      )}
                                    </Space>
                                  ),
                                };
                              })}
                            />
                          ) : (
                            <Space direction="vertical" size={12} style={{ width: '100%' }}>
                              <Descriptions size="small" column={2} bordered>
                                <Descriptions.Item label="Attempt ID">
                                  <IdCopy value={att.id} />
                                </Descriptions.Item>
                                <Descriptions.Item label="处理状态">
                                  <StatusTag kind="processing" value={att.status} />
                                </Descriptions.Item>
                                <Descriptions.Item label="触发方式">{att.trigger}</Descriptions.Item>
                                <Descriptions.Item label="执行队列">
                                  {att.queue === 'heavy' ? '重解析队列' : '轻解析队列'}
                                </Descriptions.Item>
                                <Descriptions.Item label="发起人">
                                  {att.triggered_by?.display_name ?? '-'}
                                </Descriptions.Item>
                                <Descriptions.Item label="耗时">
                                  {att.started_at && att.finished_at
                                    ? formatDurationMs(
                                        Date.parse(att.finished_at) - Date.parse(att.started_at),
                                      )
                                    : '-'}
                                </Descriptions.Item>
                                <Descriptions.Item label="开始时间">
                                  <TimeText value={att.started_at} />
                                </Descriptions.Item>
                                <Descriptions.Item label="结束时间">
                                  <TimeText value={att.finished_at} />
                                </Descriptions.Item>
                              </Descriptions>
                              {activeVersion?.attempt === att.number && activeVersion.error && (
                                <Alert
                                  type="error"
                                  showIcon
                                  title={activeVersion.error.message}
                                  description={
                                    activeVersion.error.code
                                      ? `错误码：${activeVersion.error.code}`
                                      : undefined
                                  }
                                />
                              )}
                            </Space>
                          ),
                      }))}
                    />
                  )}
                </Space>
              ),
            },
            ...(showMetadataTab
              ? [
                  {
                    key: 'metadata',
                    label: showMetadataForm ? '元数据与标签' : '文档标签',
                    children: showMetadataForm ? (
                      <Space direction="vertical" size={14} style={{ width: '100%', maxWidth: 640 }}>
                        <Space>
                          <span>元数据版本号：v{doc.metadata_version}</span>
                          <span>索引投影状态：</span>
                          <StatusTag kind="sync" value={doc.metadata_sync} />
                        </Space>

                        <Form
                          form={metaForm}
                          layout="vertical"
                          onFinish={(vals) => patchMetaMutation.mutate(vals)}
                        >
                          <MetadataFieldsForm
                            schema={schemaQuery.data}
                            availableTags={(tagsQuery.data?.tags ?? []).map((x) => x.name)}
                            disabled={!can('doc.edit_metadata') || !caps?.features.metadata_schema}
                            showMetadataSchemaFields={Boolean(caps?.features.metadata_schema)}
                          />
                          <Can perm="doc.edit_metadata" feature="metadata_schema">
                            <Button
                              type="primary"
                              htmlType="submit"
                              loading={patchMetaMutation.isPending}
                            >
                              保存元数据
                            </Button>
                          </Can>
                        </Form>
                      </Space>
                    ) : (
                      <Space wrap>
                        {doc.tags.map((tag) => (
                          <Tag key={tag}>{tag}</Tag>
                        ))}
                      </Space>
                    ),
                  },
                ]
              : []),
            ...(showGraphTab
              ? [
                  {
                    key: 'graph',
                    label: '图谱实体',
                    children: docGraphQuery.isLoading ? (
                      <Skeleton active />
                    ) : (
                      <Space direction="vertical" size={12} style={{ width: '100%' }}>
                        <Space wrap>
                          <span>图谱抽取状态：</span>
                          <StatusTag
                            kind="graph"
                            value={
                              docGraphQuery.data?.graph_status ?? doc.latest_version.graph_status
                            }
                          />
                          <span>关系数：{docGraphQuery.data?.relations_count ?? 0}</span>
                          {(doc.latest_version.graph_status === 'failed' ||
                            doc.latest_version.graph_status === 'budget_exceeded') &&
                            can('graph.retry') && (
                              <Button
                                size="small"
                                type="primary"
                                loading={retryGraphMutation.isPending}
                                onClick={() => retryGraphMutation.mutate(doc.latest_version.id)}
                              >
                                重试图谱抽取
                              </Button>
                            )}
                        </Space>

                        <Table
                          rowKey="id"
                          size="small"
                          pagination={false}
                          dataSource={docGraphQuery.data?.entities ?? []}
                          columns={[
                            {
                              title: '实体名称',
                              render: (_, ent) => (
                                <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${ent.id}`}>
                                  <strong>{ent.name}</strong>
                                </Link>
                              ),
                            },
                            {
                              title: '类型',
                              dataIndex: 'type',
                              render: (tp: string) => <Tag>{tp}</Tag>,
                            },
                            { title: '规范名', dataIndex: 'normalized_name' },
                            { title: '本文档证据数', dataIndex: 'evidence_in_document' },
                          ]}
                        />
                      </Space>
                    ),
                  },
                ]
              : []),
          ]}
        />
      </Card>

      <Modal
        open={uploadNewVerOpen}
        title="上传文档新版本"
        onCancel={() => {
          setUploadNewVerOpen(false);
          setNewVerFile(null);
        }}
        okText="提交新版"
        okButtonProps={{
          disabled: !caps || !newVerFile,
          loading: uploadNewVersionMutation.isPending,
        }}
        onOk={() => {
          if (!newVerFile) return;
          if (hasManualChanges) {
            setManualAckAction('new_version');
          } else {
            uploadNewVersionMutation.mutate({ file: newVerFile, ack: false });
          }
        }}
        destroyOnHidden
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Alert
            type="info"
            showIcon
            title={apiMode === 'real' ? t.documentLifecycle.replacementBM25 : t.documentLifecycle.replacementAll}
          />
          {caps?.upload.resumable && <Typography.Text type="secondary">{t.documentUpload.resumeHelp}</Typography.Text>}
          <Upload
            disabled={!caps || uploadNewVersionMutation.isPending}
            maxCount={1}
            beforeUpload={(file) => {
              if (!caps) return Upload.LIST_IGNORE;
              const result = validateUploadFile(file, caps.upload);
              if (!result.valid) {
                message.error(result.reason);
                return Upload.LIST_IGNORE;
              }
              setNewVerFile(file);
              return false;
            }}
            onRemove={() => setNewVerFile(null)}
          >
            <Button icon={<UploadOutlined />}>选择新版文件</Button>
          </Upload>
        </Space>
      </Modal>

      <ManualChangesConfirmModal
        open={Boolean(manualAckAction)}
        spaceId={spaceId}
        kbId={kbId}
        documentId={docId}
        versionId={doc.current_version?.id}
        actionLabel={manualAckAction === 'new_version' ? '上传新版' : '重新解析'}
        loading={uploadNewVersionMutation.isPending || reparseMutation.isPending}
        onConfirm={() => {
          if (manualAckAction === 'new_version' && newVerFile) {
            return uploadNewVersionMutation
              .mutateAsync({ file: newVerFile, ack: true })
              .then(() => undefined);
          }
          if (manualAckAction === 'reparse') {
            return reparseMutation.mutateAsync(true).then(() => undefined);
          }
        }}
        onCancel={() => setManualAckAction(null)}
      />

      <ChunkDrawer
        open={apiMode !== 'hybrid' && Boolean(urlChunk)}
        spaceId={spaceId}
        kbId={kbId}
        chunkId={urlChunk || null}
        onOpenPreview={(c) =>
          setPreviewState({ open: true, versionId: c.version_id, locator: c.locator })
        }
        onClose={() => setUrlChunk('')}
      />

      {previewState && (
        <PreviewDrawer
          open={previewState.open}
          spaceId={spaceId}
          kbId={kbId}
          versionId={previewState.versionId}
          documentTitle={doc.title}
          format={
            versionList.find((v) => v.id === previewState.versionId)?.format ??
            activeVersion?.format
          }
          locator={previewState.locator}
          onClose={() => setPreviewState(null)}
        />
      )}

      <ConfirmDangerModal
        open={withdrawOpen}
        title="紧急撤下文档"
        description={t.documentLifecycle.withdrawalConfirmation(doc.title)}
        confirmText="确认撤下"
        requireReason
        reasonPlaceholder={t.documentLifecycle.withdrawalReasonPlaceholder}
        loading={withdrawMutation.isPending}
        onConfirm={({ reason }) => {
          if (reason) withdrawMutation.mutate(reason);
        }}
        onCancel={() => setWithdrawOpen(false)}
      />

      <ConfirmDangerModal
        open={deleteOpen}
        title="删除文档"
        description="将逻辑删除文档并清理衍生搜索索引与图谱证据。"
        requireText={doc.title}
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
        onCancel={() => setDeleteOpen(false)}
      />
    </Space>
  );
}
