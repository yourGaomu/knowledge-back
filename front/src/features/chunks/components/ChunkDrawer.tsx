import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Breadcrumb,
  Button,
  Card,
  Drawer,
  Input,
  InputNumber,
  List,
  Modal,
  Select,
  Space,
  Spin,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import { diffWordsWithSpace } from 'diff';
import { useEffect, useState } from 'react';
import { api, ApiError, apiMode, qk } from '@/api';
import { usePermission } from '@/hooks/usePermission';
import { t } from '@/locales/zh-CN';
import type { Chunk, DisableReason } from '@/api/types';
import {
  Can,
  ErrorState,
  LocatorBadge,
  StatusTag,
  TimeText,
} from '@/components';

export interface ChunkDrawerProps {
  open: boolean;
  spaceId: string;
  kbId: string;
  chunkId: string | null;
  initialTab?: 'edit' | 'revisions' | 'context';
  onOpenPreview?: (chunk: Chunk) => void;
  onClose: () => void;
}

const DISABLE_REASONS: Array<{ value: DisableReason; label: string }> = [
  { value: 'header_footer', label: '页眉/页脚' },
  { value: 'disclaimer', label: '免责声明/版权模板' },
  { value: 'ocr_noise', label: 'OCR 乱码噪声' },
  { value: 'duplicate', label: '重复冗余片段' },
  { value: 'other', label: '其他原因' },
];

function DiffView({ oldText, newText }: { oldText: string; newText: string }) {
  const parts = diffWordsWithSpace(oldText, newText);
  return (
    <div
      className="mk-mono"
      style={{
        padding: 12,
        background: '#fafafa',
        border: '1px solid #f0f0f0',
        borderRadius: 6,
        whiteSpace: 'pre-wrap',
        fontSize: 13,
      }}
    >
      {parts.map((part, idx) => (
        <span
          key={idx}
          style={{
            background: part.added ? '#d9f7be' : part.removed ? '#ffccc7' : 'transparent',
            textDecoration: part.removed ? 'line-through' : 'none',
          }}
        >
          {part.value}
        </span>
      ))}
    </div>
  );
}

export function ChunkDrawer({
  open,
  spaceId,
  kbId,
  chunkId,
  initialTab = 'edit',
  onOpenPreview,
  onClose,
}: ChunkDrawerProps) {
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const can = usePermission();

  const [tab, setTab] = useState<'edit' | 'revisions' | 'context'>(initialTab);
  const [draft, setDraft] = useState<{ id: string; original: string; text: string; revision: number }>();
  const [editReason, setEditReason] = useState('');
  const [showDiff, setShowDiff] = useState(false);
  const [disableModalOpen, setDisableModalOpen] = useState(false);
  const [disableCode, setDisableCode] = useState<DisableReason>('header_footer');
  const [disableNote, setDisableNote] = useState('');
  const [conflictChunk, setConflictChunk] = useState<Chunk | null>(null);
  const [ctxBefore, setCtxBefore] = useState(2);
  const [ctxAfter, setCtxAfter] = useState(2);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab, chunkId]);

  const chunkQuery = useQuery({
    queryKey: qk.chunk(spaceId, kbId, chunkId ?? ''),
    queryFn: () => api.chunksApi.get(spaceId, kbId, chunkId!),
    enabled: open && Boolean(chunkId),
    refetchInterval: (q) => {
      const c = q.state.data;
      if (!c) return false;
      const syncing =
        c.index_sync.bm25 === 'pending' ||
        c.index_sync.vector === 'pending' ||
        c.index_sync.graph === 'pending';
      return syncing ? 2000 : false;
    },
  });

  const chunk = chunkQuery.data;
  const activeDraft = draft && draft.id === chunk?.id ? draft : undefined;
  const draftText = activeDraft?.text ?? chunk?.text ?? '';
  const setDraftText = (text: string) => {
    if (!chunk) return;
    setDraft(activeDraft ? { ...activeDraft, text } : { id: chunk.id, original: chunk.text, text, revision: chunk.revision });
  };

  useEffect(() => {
    setDraft(undefined);
    setEditReason('');
    setShowDiff(false);
  }, [chunkId, open]);

  const revisionsQuery = useQuery({
    queryKey: qk.chunkRevisions(spaceId, kbId, chunkId ?? ''),
    queryFn: () => api.chunksApi.revisions(spaceId, kbId, chunkId!),
    enabled: open && Boolean(chunkId) && tab === 'revisions',
  });

  const contextQuery = useQuery({
    queryKey: qk.chunkContext(spaceId, kbId, chunkId ?? '', ctxBefore, ctxAfter),
    queryFn: () => api.chunksApi.context(spaceId, kbId, chunkId!, ctxBefore, ctxAfter),
    enabled: open && Boolean(chunkId) && tab === 'context',
  });

  const invalidateChunk = (updated: Chunk) => {
    if (chunkId) {
      void queryClient.invalidateQueries({ queryKey: qk.chunk(spaceId, kbId, chunkId) });
      void queryClient.invalidateQueries({ queryKey: qk.chunkRevisions(spaceId, kbId, chunkId) });
    }
    queryClient.setQueryData(qk.chunk(spaceId, kbId, updated.id), updated);
    void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kb', kbId, 'version', updated.version_id, 'chunks'] });
    void queryClient.invalidateQueries({ queryKey: qk.document(spaceId, kbId, updated.document_id) });
  };

  const saveMutation = useMutation({
    mutationFn: () =>
      api.chunksApi.patch(spaceId, kbId, chunkId!, {
        text: draftText,
        reason: editReason.trim() || undefined,
        expected_revision: activeDraft?.revision ?? chunk!.revision,
      }),
    onSuccess: (updated) => {
      message.success(apiMode === 'real' ? t.chunkChange.saved : '已保存修订版本，正在同步关键词/向量索引与图谱证据');
      setDraft(undefined);
      setShowDiff(false);
      setEditReason('');
      invalidateChunk(updated);
    },
    onError: async (err) => {
      if (err instanceof ApiError && err.code === 'stale_chunk_revision' && chunkId) {
        const latest = await api.chunksApi.get(spaceId, kbId, chunkId);
        setConflictChunk(latest);
      } else {
        message.error(err instanceof Error ? err.message : '保存失败');
      }
    },
  });

  const disableMutation = useMutation({
    mutationFn: () =>
      api.chunksApi.disable(spaceId, kbId, chunkId!, {
        reason_code: disableCode,
        reason: disableNote.trim() || undefined,
      }),
    onSuccess: (updated) => {
      setDisableModalOpen(false);
      setDisableNote('');
      message.success(apiMode === 'real' ? t.chunkChange.disabled : '切片已停用，将在索引刷新后退出在线召回');
      invalidateChunk(updated);
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '停用失败'),
  });

  const enableMutation = useMutation({
    mutationFn: () => api.chunksApi.enable(spaceId, kbId, chunkId!),
    onSuccess: (updated) => {
      message.success('切片已恢复启用');
      invalidateChunk(updated);
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '恢复失败'),
  });

  const dirty = Boolean(activeDraft && activeDraft.text !== activeDraft.original);

  const handleClose = () => {
    if (dirty && !window.confirm('切片正文有未保存修改，确定关闭抽屉吗？')) {
      return;
    }
    onClose();
  };

  return (
    <Drawer
      open={open}
      width={720}
      onClose={handleClose}
      title={
        chunk ? (
          <Space wrap>
            <span>切片 #{chunk.ordinal}</span>
            <StatusTag kind="chunk" value={chunk.status} />
            <Tag color="blue">v{chunk.revision}</Tag>
            <LocatorBadge
              locator={chunk.locator}
              headingPath={chunk.heading_path}
              onClick={onOpenPreview ? () => onOpenPreview(chunk) : undefined}
            />
          </Space>
        ) : (
          '切片详情'
        )
      }
    >
      {chunkQuery.isLoading ? (
        <div style={{ padding: 48, textAlign: 'center' }}>
          <Spin />
        </div>
      ) : chunkQuery.isError || !chunk ? (
        <ErrorState error={chunkQuery.error} onRetry={() => void chunkQuery.refetch()} />
      ) : (
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Space wrap>
            <Typography.Text type="secondary">索引投影：</Typography.Text>
            <span>BM25 <StatusTag kind="sync" value={chunk.index_sync.bm25} size="small" /></span>
            <span>向量 <StatusTag kind="sync" value={chunk.index_sync.vector} size="small" /></span>
            <span>图谱 <StatusTag kind="sync" value={chunk.index_sync.graph} size="small" /></span>
          </Space>

          <Tabs
            activeKey={tab}
            onChange={(k) => setTab(k as 'edit' | 'revisions' | 'context')}
            items={[
              {
                key: 'edit',
                label: '正文与修订',
                children: (
                  <Space direction="vertical" size={12} style={{ width: '100%' }}>
                    {chunk.heading_path.length > 0 && (
                      <Breadcrumb items={chunk.heading_path.map((h) => ({ title: h }))} />
                    )}
                    {!chunk.editable && (
                      <Alert
                        type="info"
                        showIcon
                        title="历史版本或待发布版本的切片为只读状态，不允许修订。"
                      />
                    )}
                    {chunk.status === 'disabled' && chunk.disabled && (
                      <Alert
                        type="warning"
                        showIcon
                        title={`已停用（${chunk.disabled.reason_code}）：${chunk.disabled.reason ?? '无补充说明'}`}
                        description={`操作人：${chunk.disabled.by.display_name}`}
                      />
                    )}

                    <Input.TextArea
                      className="mk-mono"
                      rows={10}
                      value={draftText}
                      readOnly={!chunk.editable || !can('chunk.edit')}
                      maxLength={4000}
                      onChange={(e) => setDraftText(e.target.value)}
                    />
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <Typography.Text type="secondary">字符数：{draftText.length}</Typography.Text>
                      {dirty && (
                        <Button size="small" onClick={() => setShowDiff((d) => !d)}>
                          {showDiff ? '隐藏变更对比' : '预览本次变更 Diff'}
                        </Button>
                      )}
                    </div>

                    {showDiff && dirty && <DiffView oldText={chunk.text} newText={draftText} />}

                    {chunk.editable && (
                      <Can perm="chunk.edit" feature="chunk_edit">
                        <Space direction="vertical" size={8} style={{ width: '100%' }}>
                          <Input
                            placeholder="修订原因（可选，建议填写以便追溯）"
                            value={editReason}
                            onChange={(e) => setEditReason(e.target.value)}
                          />
                          <Space>
                            <Button
                              type="primary"
                              disabled={!dirty || !draftText.trim()}
                              loading={saveMutation.isPending}
                              onClick={() => saveMutation.mutate()}
                            >
                              保存修订
                            </Button>
                            {dirty && (
                            <Button onClick={() => setDraft(undefined)}>放弃修改</Button>
                            )}
                          </Space>
                        </Space>
                      </Can>
                    )}

                    <Card size="small" title="检索启停状态">
                      <Can perm="chunk.toggle" feature="chunk_toggle">
                        {chunk.status === 'enabled' ? (
                          <Button danger disabled={!chunk.editable} onClick={() => setDisableModalOpen(true)}>
                            停用此切片
                          </Button>
                        ) : (
                          <Button
                            type="primary"
                            disabled={!chunk.editable}
                            loading={enableMutation.isPending}
                            onClick={() => enableMutation.mutate()}
                          >
                            恢复启用
                          </Button>
                        )}
                      </Can>
                    </Card>
                  </Space>
                ),
              },
              {
                key: 'revisions',
                label: '修订历史',
                children: revisionsQuery.isLoading ? (
                  <Spin />
                ) : (
                  <List
                    size="small"
                    dataSource={revisionsQuery.data ?? []}
                    renderItem={(rev) => (
                      <List.Item>
                        <Space direction="vertical" size={4} style={{ width: '100%' }}>
                          <Space>
                            <Tag color="blue">v{rev.revision}</Tag>
                            <Tag>{rev.kind}</Tag>
                            <span>{rev.by?.display_name ?? '系统解析'}</span>
                            <TimeText value={rev.at} />
                          </Space>
                          {rev.reason && <Typography.Text type="secondary">原因：{rev.reason}</Typography.Text>}
                          {rev.text && (
                            <Typography.Paragraph style={{ marginBottom: 0, whiteSpace: 'pre-wrap' }}>
                              {rev.text}
                            </Typography.Paragraph>
                          )}
                        </Space>
                      </List.Item>
                    )}
                  />
                ),
              },
              {
                key: 'context',
                label: '邻接上下文',
                children: (
                  <Space direction="vertical" size={12} style={{ width: '100%' }}>
                    <Alert
                      type="info"
                      showIcon
                      title="仅按需加载同一生效版本中未停用的前后邻接切片（与 MCP read_chunk_context 同语义）。"
                    />
                    <Space>
                      <span>前</span>
                      <InputNumber min={1} max={5} value={ctxBefore} onChange={(v) => setCtxBefore(v ?? 2)} />
                      <span>块 / 后</span>
                      <InputNumber min={1} max={5} value={ctxAfter} onChange={(v) => setCtxAfter(v ?? 2)} />
                      <span>块</span>
                    </Space>
                    {contextQuery.isLoading ? (
                      <Spin />
                    ) : contextQuery.isError ? (
                      <ErrorState error={contextQuery.error} onRetry={() => void contextQuery.refetch()} />
                    ) : (
                      <Space direction="vertical" size={8} style={{ width: '100%' }}>
                        {contextQuery.data?.truncated && (
                          <Alert type="warning" showIcon title="受字节预算限制，部分邻接上下文已截断。" />
                        )}
                        {[
                          ...(contextQuery.data?.before ?? []).map((c) => ({ c, current: false })),
                          ...(contextQuery.data?.target ? [{ c: contextQuery.data.target, current: true }] : []),
                          ...(contextQuery.data?.after ?? []).map((c) => ({ c, current: false })),
                        ].map(({ c, current }) => (
                          <Card
                            key={c.id}
                            size="small"
                            style={{ borderColor: current ? '#2f54eb' : undefined, background: current ? '#f5f8ff' : undefined }}
                            title={
                              <Space>
                                <span>#{c.ordinal}</span>
                                {current && <Tag color="blue">当前目标切片</Tag>}
                                <LocatorBadge locator={c.locator} />
                              </Space>
                            }
                          >
                            <Typography.Paragraph style={{ marginBottom: 0, whiteSpace: 'pre-wrap' }}>
                              {c.text}
                            </Typography.Paragraph>
                          </Card>
                        ))}
                      </Space>
                    )}
                  </Space>
                ),
              },
            ]}
          />
        </Space>
      )}

      <Modal
        open={disableModalOpen}
        title="停用切片"
        okText="确认停用"
        okButtonProps={{ danger: true, loading: disableMutation.isPending }}
        onOk={() => disableMutation.mutate()}
        onCancel={() => setDisableModalOpen(false)}
        destroyOnHidden
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text>停用后将保留原件与记录，但退出关键词、向量和图谱检索。</Typography.Text>
          <Select
            value={disableCode}
            style={{ width: '100%' }}
            onChange={setDisableCode}
            options={DISABLE_REASONS}
          />
          <Input.TextArea
            rows={2}
            placeholder="补充说明（可选）"
            value={disableNote}
            onChange={(e) => setDisableNote(e.target.value)}
          />
        </Space>
      </Modal>

      <Modal
        open={Boolean(conflictChunk)}
        title="切片版本冲突（409）"
        okText="采用最新服务端内容"
        cancelText="保留我的草稿继续编辑"
        onOk={() => {
          if (conflictChunk) {
            queryClient.setQueryData(qk.chunk(spaceId, kbId, conflictChunk.id), conflictChunk);
            setDraft(undefined);
          }
          setConflictChunk(null);
        }}
        onCancel={() => {
          if (conflictChunk && activeDraft) {
            setDraft({ ...activeDraft, original: conflictChunk.text, revision: conflictChunk.revision });
          }
          void queryClient.invalidateQueries({ queryKey: qk.chunk(spaceId, kbId, chunkId ?? '') });
          setConflictChunk(null);
        }}
      >
        {conflictChunk && (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            <Alert type="warning" title={`切片已被他人更新至 v${conflictChunk.revision}，以下是最新内容与您当前草稿的对比：`} />
            <DiffView oldText={conflictChunk.text} newText={draftText} />
          </Space>
        )}
      </Modal>
    </Drawer>
  );
}
