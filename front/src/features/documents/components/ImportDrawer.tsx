import { InboxOutlined } from '@ant-design/icons';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Collapse,
  Drawer,
  Form,
  Input,
  List,
  Progress,
  Radio,
  Space,
  Tabs,
  Tag,
  Typography,
  Upload,
} from 'antd';
import dayjs from 'dayjs';
import { useReducer, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import { api, ApiError, apiMode, qk } from '@/api';
import { forgetUploadBatch, resumeBatchCreate, uploadBatchResumeKey, uploadFileIdentity } from '@/api/uploadBatchResume';
import { useSessionStore } from '@/stores/session';
import { newUploadId } from '@/utils/uploadId';
import type { DocumentCreateMeta, MetadataValue } from '@/api/types';
import { MetadataFieldsForm } from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';
import { t } from '@/locales/zh-CN';
import { formatBytes } from '@/utils/format';
import { validateUploadFile } from '@/utils/file';

export interface ImportDrawerProps {
  open: boolean;
  spaceId: string;
  kbId: string;
  initialTab?: 'upload' | 'text' | 'url';
  onClose: () => void;
}

interface UploadQueueItem {
  uid: string;
  file: File;
  status: 'waiting' | 'uploading' | 'queued' | 'duplicate' | 'failed' | 'invalid';
  percent: number;
  error?: string;
  existingDocId?: string;
  idempotencyKey: string;
}

type QueueAction =
  | { type: 'ADD'; items: UploadQueueItem[] }
  | { type: 'UPDATE'; uid: string; patch: Partial<UploadQueueItem> }
  | { type: 'REMOVE'; uid: string }
  | { type: 'RESET' };

function queueReducer(state: UploadQueueItem[], action: QueueAction): UploadQueueItem[] {
  switch (action.type) {
    case 'ADD':
      return [...state, ...action.items];
    case 'UPDATE':
      return state.map((item) => (item.uid === action.uid ? { ...item, ...action.patch } : item));
    case 'REMOVE':
      return state.filter((item) => item.uid !== action.uid);
    case 'RESET':
      return [];
  }
}

function serializeMeta(rawValues: Record<string, unknown>): DocumentCreateMeta | undefined {
  const tags = Array.isArray(rawValues.tags) ? (rawValues.tags as string[]) : undefined;
  const rawBuiltin = (rawValues.builtin as Record<string, unknown> | undefined) ?? {};
  const builtin = {
    doc_type:
      typeof rawBuiltin.doc_type === 'string' && rawBuiltin.doc_type
        ? rawBuiltin.doc_type
        : undefined,
    source:
      typeof rawBuiltin.source === 'string' && rawBuiltin.source ? rawBuiltin.source : undefined,
    created_date: dayjs.isDayjs(rawBuiltin.created_date)
      ? rawBuiltin.created_date.format('YYYY-MM-DD')
      : undefined,
    effective_date: dayjs.isDayjs(rawBuiltin.effective_date)
      ? rawBuiltin.effective_date.format('YYYY-MM-DD')
      : undefined,
  };
  const rawMeta = (rawValues.metadata as Record<string, unknown> | undefined) ?? {};
  const metadata: Record<string, MetadataValue> = {};
  for (const [k, v] of Object.entries(rawMeta)) {
    if (v === undefined || v === '') continue;
    metadata[k] = dayjs.isDayjs(v) ? v.format('YYYY-MM-DD') : (v as MetadataValue);
  }
  const hasBuiltin = Object.values(builtin).some((v) => v !== undefined);
  const hasMeta = Object.keys(metadata).length > 0;
  if (!tags?.length && !hasBuiltin && !hasMeta) return undefined;
  return {
    ...(tags?.length ? { tags } : {}),
    ...(hasBuiltin ? { builtin } : {}),
    ...(hasMeta ? { metadata } : {}),
  };
}

export function ImportDrawer({
  open,
  spaceId,
  kbId,
  initialTab = 'upload',
  onClose,
}: ImportDrawerProps) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const { data: caps } = useCapabilities();
  const userId = useSessionStore((state) => state.user?.id);

  const [tab, setTab] = useState<'upload' | 'text' | 'url'>(initialTab);
  const [queue, dispatch] = useReducer(queueReducer, []);
  const [uploading, setUploading] = useState(false);
  const [createdBatchId, setCreatedBatchId] = useState<string | null>(null);
  const [pendingClose, setPendingClose] = useState<string | null>(null);
  const [textSubmitting, setTextSubmitting] = useState(false);
  const [urlSubmitting, setUrlSubmitting] = useState(false);
  const [urlError, setUrlError] = useState<string | null>(null);

  const [metaForm] = Form.useForm();
  const [textForm] = Form.useForm();
  const [urlForm] = Form.useForm();
  const urlImport = useRef<{ signature: string; key: string } | null>(null);
  const controllersRef = useRef<Map<string, AbortController>>(new Map());
  const batchCreation = useRef<{ signature: string; key: string } | null>(null);
  const [activeBatch, setActiveBatch] = useState<{
    id: string; // 批次 UUID。
    storeKey: string; // 用于浏览器刷新后找回该批次的索引。
    remaining: string[]; // 批次内尚未受理的队列项。
    order: string[]; // 批次内文件次序，重试时保持其序号。
    meta?: DocumentCreateMeta; // 创建批次时冻结的登记参数。
  } | null>(null);

  const schemaQuery = useQuery({
    queryKey: qk.metadataFields(spaceId, kbId),
    queryFn: () => api.metadataApi.getSchema(spaceId, kbId),
    enabled: open && Boolean(caps?.features.metadata_schema),
  });

  const tagsQuery = useQuery({
    queryKey: qk.kbTags(spaceId, kbId),
    queryFn: () => api.metadataApi.listTags(spaceId, kbId),
    enabled: open && Boolean(caps?.features.metadata_schema),
  });

  const uploadCap = caps?.upload ?? {
    max_file_bytes: 16 * 1024 * 1024,
    allowed_extensions: ['pdf', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'md', 'txt', 'html'],
    max_files_per_batch: 100,
    max_concurrent_uploads: 3,
  };

  const handleSelectFiles = (files: File[]) => {
    const remainingSlots = Math.max(0, uploadCap.max_files_per_batch - queue.length);
    const sliced = files.slice(0, remainingSlots);
    if (files.length > remainingSlots) {
      message.warning(
        `单批最多 ${uploadCap.max_files_per_batch} 个文件，已截取前 ${remainingSlots} 个`,
      );
    }
    const items: UploadQueueItem[] = sliced.map((file) => {
      const check = validateUploadFile(file, uploadCap);
      return {
        uid: `${file.name}-${file.size}-${Math.random().toString(36).slice(2, 8)}`,
        file,
        status: check.valid ? 'waiting' : 'invalid',
        percent: 0,
        error: check.reason,
        idempotencyKey: newUploadId(),
      };
    });
    dispatch({ type: 'ADD', items });
  };

  const finishBatch = async (batchId: string, storeKey = activeBatch?.storeKey) => {
    try {
      await api.batchesApi.close(spaceId, kbId, batchId);
      setPendingClose(null);
      setCreatedBatchId(batchId);
      if (storeKey) forgetUploadBatch(storeKey);
      setActiveBatch(null);
    } catch (err) {
      setPendingClose(batchId);
      message.error(t.documentBatch.closeFailed(err instanceof Error ? err.message : ''));
    } finally {
      void queryClient.invalidateQueries({ queryKey: [...qk.kb(spaceId, kbId), 'batches'] });
    }
  };

  const runUploadQueue = async (itemsToSend: UploadQueueItem[]) => {
    if (!caps || itemsToSend.length === 0 || uploading || pendingClose) return;
    setUploading(true);
    setCreatedBatchId(null);

    let resumableBatch = activeBatch;
    const meta = resumableBatch ? resumableBatch.meta : serializeMeta(metaForm.getFieldsValue());
    let batchId = resumableBatch?.id;

    if (!batchId && itemsToSend.length > 1 && caps.features.batches) {
      // 1. 创建响应中断时，未变更的本地清单复用同一个操作键。
      const order = [...itemsToSend].sort((a, b) => {
        const left = uploadFileIdentity(a.file);
        const right = uploadFileIdentity(b.file);
        return left < right ? -1 : left > right ? 1 : 0;
      }).map((item) => item.uid);
      const storeKey = caps.upload.resumable && userId
        ? uploadBatchResumeKey([spaceId, kbId, userId], itemsToSend.map((item) => item.file), meta)
        : '';
      const signature = storeKey || JSON.stringify([order, meta]);
      if (batchCreation.current?.signature !== signature) {
        batchCreation.current = { signature, key: storeKey ? resumeBatchCreate(storeKey) : newUploadId() };
      }
      try {
        const batch = await api.batchesApi.create(
          spaceId,
          kbId,
          { type: 'upload', total: itemsToSend.length, meta },
          batchCreation.current.key,
        );
        batchId = batch.id;
        if (caps.upload.resumable) {
          resumableBatch = { id: batch.id, storeKey, order, remaining: order, meta };
          setActiveBatch(resumableBatch);
        }
        batchCreation.current = null;
      } catch (err) {
        message.error(t.documentBatch.createFailed(err instanceof Error ? err.message : ''));
        setUploading(false);
        return;
      }
    }

    const concurrency = Math.max(1, uploadCap.max_concurrent_uploads || 3);
    let cursor = 0;
    const remaining = new Set(resumableBatch?.remaining);

    const worker = async () => {
      while (cursor < itemsToSend.length) {
        const idx = cursor;
        cursor += 1;
        const item = itemsToSend[idx];
        if (!item) continue;

        const controller = new AbortController();
        controllersRef.current.set(item.uid, controller);
        dispatch({
          type: 'UPDATE',
          uid: item.uid,
          patch: { status: 'uploading', percent: 0, error: undefined },
        });

        try {
          await api.documentsApi.upload(spaceId, kbId, {
            file: item.file,
            meta,
            resumable: caps?.upload.resumable && caps.upload.part_bytes && caps.upload.parallel_parts
              ? { part_bytes: caps.upload.part_bytes, parallel_parts: caps.upload.parallel_parts }
              : undefined,
            batchId,
            batchItem: resumableBatch ? resumableBatch.order.indexOf(item.uid) + 1 : undefined,
            signal: controller.signal,
            idempotencyKey: item.idempotencyKey,
            onProgress: (loaded, total) => {
              const pct = total > 0 ? Math.round((loaded / total) * 100) : 0;
              dispatch({ type: 'UPDATE', uid: item.uid, patch: { percent: pct } });
            },
          });
          remaining.delete(item.uid);
          dispatch({ type: 'UPDATE', uid: item.uid, patch: { status: 'queued', percent: 100 } });
        } catch (err) {
          if (err instanceof ApiError && err.code === 'duplicate_document') {
            remaining.delete(item.uid);
            dispatch({
              type: 'UPDATE',
              uid: item.uid,
              patch: {
                status: 'duplicate',
                error: err.message,
                existingDocId:
                  typeof err.details?.existing_document_id === 'string'
                    ? err.details.existing_document_id
                    : undefined,
              },
            });
          } else {
            dispatch({
              type: 'UPDATE',
              uid: item.uid,
              patch: {
                status: 'failed',
                error: err instanceof Error ? err.message : '上传失败',
              },
            });
          }
        } finally {
          controllersRef.current.delete(item.uid);
        }
      }
    };

    await Promise.all(
      Array.from({ length: Math.min(concurrency, itemsToSend.length) }, () => worker()),
    );

    // 2. 保留有失败项的批次，以原分片会话重试。所有文件受理后自动关闭批次。
    if (resumableBatch && remaining.size > 0) {
      setActiveBatch({ ...resumableBatch, remaining: [...remaining] });
    } else if (batchId) {
      await finishBatch(batchId, resumableBatch?.storeKey);
    }

    setUploading(false);
    void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kb', kbId, 'documents'] });
    void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId) });
  };

  const handleStartUpload = () => {
    const waiting = queue.filter((i) => activeBatch ? activeBatch.remaining.includes(i.uid) : i.status === 'waiting' || i.status === 'failed');
    void runUploadQueue(waiting);
  };

  const handleClose = () => {
    if (urlSubmitting) return;
    if (uploading) {
      message.warning(t.documentBatch.waitForClose);
      return;
    }
    for (const c of controllersRef.current.values()) {
      c.abort();
    }
    controllersRef.current.clear();
    dispatch({ type: 'RESET' });
    batchCreation.current = null;
    setActiveBatch(null);
    setPendingClose(null);
    setCreatedBatchId(null);
    onClose();
  };

  const handleImportText = async (vals: {
    title: string;
    format: 'markdown' | 'text';
    content: string;
  }) => {
    setTextSubmitting(true);
    try {
      const meta = serializeMeta(metaForm.getFieldsValue());
      const res = await api.documentsApi.importText(
        spaceId,
        kbId,
        { ...vals, meta },
        newUploadId(),
      );
      message.success('已提交文本入库');
      textForm.resetFields();
      void queryClient.invalidateQueries({
        queryKey: ['spaces', spaceId, 'kb', kbId, 'documents'],
      });
      onClose();
      navigate(`/s/${spaceId}/kb/${kbId}/documents/${res.document.id}?tab=timeline`);
    } catch (err) {
      message.error(err instanceof Error ? err.message : '导入失败');
    } finally {
      setTextSubmitting(false);
    }
  };

  const handleImportUrl = async (vals: { url: string; title?: string }) => {
    setUrlSubmitting(true);
    setUrlError(null);
    try {
      const meta = serializeMeta(metaForm.getFieldsValue());
      // 1. 同一个库、地址和表单内容在失败后重试时复用幂等键。
      const body = { url: vals.url.trim(), title: vals.title?.trim(), meta };
      const signature = JSON.stringify([spaceId, kbId, body]);
      if (urlImport.current?.signature !== signature) {
        urlImport.current = { signature, key: newUploadId() };
      }
      const res = await api.documentsApi.importUrl(spaceId, kbId, body, urlImport.current.key);
      // 2. 后端完成抓取和版本登记后，跳转到解析时间线。
      urlImport.current = null;
      message.success(t.urlImport.queued);
      urlForm.resetFields();
      void queryClient.invalidateQueries({
        queryKey: ['spaces', spaceId, 'kb', kbId, 'documents'],
      });
      onClose();
      navigate(`/s/${spaceId}/kb/${kbId}/documents/${res.document.id}?tab=timeline`);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.fieldErrors?.url || err.code === 'url_blocked') {
          urlForm.setFields([{ name: 'url', errors: [err.fieldErrors?.url ?? err.message] }]);
        } else {
          setUrlError(err.message);
        }
      } else {
        setUrlError(t.urlImport.failed);
      }
    } finally {
      setUrlSubmitting(false);
    }
  };

  return (
    <Drawer open={open} title="导入知识文档" width={720} onClose={handleClose} destroyOnHidden>
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        <Alert
          type="info"
          showIcon
          title={`支持格式：${uploadCap.allowed_extensions.join(' / ')}，单文件上限 ${formatBytes(uploadCap.max_file_bytes)}${apiMode === 'hybrid' ? '（Hybrid 模式最多 3 并发，不创建批次）' : ''}`}
          description={caps?.upload.resumable ? t.documentUpload.resumeHelp : undefined}
        />

        <Collapse
          size="small"
          items={[
            {
              key: 'meta',
              label: caps?.features.metadata_schema
                ? '统一设置标签和元数据（可选）'
                : '文档标签（可选）',
              children: (
                <Form form={metaForm} layout="vertical">
                  <MetadataFieldsForm
                    schema={schemaQuery.data}
                    availableTags={(tagsQuery.data?.tags ?? []).map((x) => x.name)}
                    maxTags={caps?.metadata.max_tags_per_doc ?? 10}
                    maxValueLength={caps?.metadata.max_value_length ?? 256}
                    showMetadataSchemaFields={Boolean(caps?.features.metadata_schema)}
                  />
                </Form>
              ),
            },
          ]}
        />

        <Tabs
          activeKey={tab}
          onChange={(k) => setTab(k as 'upload' | 'text' | 'url')}
          items={[
            {
              key: 'upload',
              label: '文件上传',
              children: (
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  <Upload.Dragger
                    multiple
                    disabled={!caps || uploading || Boolean(pendingClose) || Boolean(activeBatch)}
                    showUploadList={false}
                    beforeUpload={(_, fileList) => {
                      if (fileList[0]?.uid && _?.uid === fileList[0].uid) {
                        handleSelectFiles(fileList);
                      }
                      return false;
                    }}
                  >
                    <p className="ant-upload-drag-icon">
                      <InboxOutlined />
                    </p>
                    <p className="ant-upload-text">点击或拖拽文件到此区域</p>
                    <p className="ant-upload-hint">
                      单批最多 {uploadCap.max_files_per_batch}{' '}
                      个文件，{caps?.upload.resumable ? '支持文件分片并行和续传' : '按单文件并发提交'}
                    </p>
                  </Upload.Dragger>

                  {queue.length > 0 && (
                    <>
                      <List
                        size="small"
                        bordered
                        dataSource={queue}
                        renderItem={(item) => (
                          <List.Item
                            actions={[
                              item.status === 'uploading' ? (
                                <Button
                                  key="cancel"
                                  size="small"
                                  onClick={() => controllersRef.current.get(item.uid)?.abort()}
                                >
                                  取消
                                </Button>
                              ) : item.status === 'failed' ? (
                                <Button
                                  key="retry"
                                  size="small"
                                  disabled={uploading || Boolean(pendingClose) || Boolean(activeBatch && !activeBatch.remaining.includes(item.uid))}
                                  onClick={() => void runUploadQueue([item])}
                                >
                                  重试
                                </Button>
                              ) : item.status === 'duplicate' && item.existingDocId ? (
                                <Link
                                  key="dup"
                                  to={`/s/${spaceId}/kb/${kbId}/documents/${item.existingDocId}`}
                                  onClick={onClose}
                                >
                                  查看已有文档
                                </Link>
                              ) : (
                                <Button
                                  key="rm"
                                  size="small"
                                  type="text"
                                  disabled={uploading || Boolean(activeBatch)}
                                  onClick={() => dispatch({ type: 'REMOVE', uid: item.uid })}
                                >
                                  移除
                                </Button>
                              ),
                            ]}
                          >
                            <div style={{ width: '100%', paddingRight: 12 }}>
                              <Space>
                                <Typography.Text strong>{item.file.name}</Typography.Text>
                                <Typography.Text type="secondary">
                                  {formatBytes(item.file.size)}
                                </Typography.Text>
                                <Tag
                                  color={
                                    item.status === 'queued'
                                      ? 'success'
                                      : item.status === 'duplicate'
                                        ? 'warning'
                                        : item.status === 'failed' || item.status === 'invalid'
                                          ? 'error'
                                          : item.status === 'uploading'
                                            ? 'processing'
                                            : 'default'
                                  }
                                >
                                  {item.status === 'waiting'
                                    ? '待上传'
                                    : item.status === 'uploading'
                                      ? '上传中'
                                      : item.status === 'queued'
                                        ? '已入队'
                                        : item.status === 'duplicate'
                                          ? '重复已跳过'
                                          : item.status === 'invalid'
                                            ? '校验失败'
                                            : '上传失败'}
                                </Tag>
                              </Space>
                              {item.status === 'uploading' && (
                                <Progress percent={item.percent} size="small" />
                              )}
                              {item.error && (
                                <div>
                                  <Typography.Text type="danger" style={{ fontSize: 12 }}>
                                    {item.error}
                                  </Typography.Text>
                                </div>
                              )}
                            </div>
                          </List.Item>
                        )}
                      />

                      <Space>
                        <Button
                          type="primary"
                          loading={uploading}
                          disabled={
                            !caps || Boolean(pendingClose) ||
                            !queue.some((i) => activeBatch ? activeBatch.remaining.includes(i.uid) : i.status === 'waiting' || i.status === 'failed')
                          }
                          onClick={handleStartUpload}
                        >
                          开始上传
                        </Button>
                        <Button disabled={uploading || Boolean(pendingClose) || Boolean(activeBatch)} onClick={() => dispatch({ type: 'RESET' })}>
                          清空队列
                        </Button>
                        {activeBatch && !pendingClose && (
                          <Button disabled={uploading} onClick={async () => {
                            setUploading(true);
                            try { await finishBatch(activeBatch.id); } finally { setUploading(false); }
                          }}>
                            结束批次，保留已提交文件
                          </Button>
                        )}
                        {pendingClose && (
                          <Button loading={uploading} onClick={async () => {
                            setUploading(true);
                            try { await finishBatch(pendingClose); } finally { setUploading(false); }
                          }}>
                            {t.documentBatch.retryClose}
                          </Button>
                        )}
                        {(createdBatchId || pendingClose) && !uploading && (
                          <Button
                            type="link"
                            onClick={() => {
                              handleClose();
                              navigate(`/s/${spaceId}/kb/${kbId}/batches/${createdBatchId || pendingClose}`);
                            }}
                          >
                            前往批次详情查看处理进度 →
                          </Button>
                        )}
                      </Space>
                    </>
                  )}
                </Space>
              ),
            },
            {
              key: 'text',
              label: '粘贴文本 / Markdown',
              disabled: !caps?.features.text_import,
              children: (
                <Form
                  form={textForm}
                  layout="vertical"
                  initialValues={{ format: 'markdown' }}
                  onFinish={(v) => void handleImportText(v)}
                >
                  <Form.Item
                    name="title"
                    label="文档标题"
                    rules={[{ required: true, message: '请输入文档标题' }]}
                  >
                    <Input maxLength={200} placeholder="例如：研发值班流程规范" />
                  </Form.Item>
                  <Form.Item name="format" label="文本格式">
                    <Radio.Group>
                      <Radio value="markdown">Markdown</Radio>
                      <Radio value="text">纯文本</Radio>
                    </Radio.Group>
                  </Form.Item>
                  <Form.Item
                    name="content"
                    label="正文内容"
                    rules={[{ required: true, message: '请输入正文内容' }]}
                  >
                    <Input.TextArea
                      rows={10}
                      maxLength={caps?.text_import.max_chars ?? 200_000}
                      showCount
                      placeholder="粘贴 Markdown 或纯文本内容"
                    />
                  </Form.Item>
                  <Button type="primary" htmlType="submit" loading={textSubmitting}>
                    提交入库
                  </Button>
                </Form>
              ),
            },
            {
              key: 'url',
              label: t.urlImport.tab,
              disabled: !caps?.features.url_import,
              children: (
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  <Alert
                    type="warning"
                    showIcon
                    title={t.urlImport.help(
                      formatBytes(caps?.url_import.max_html_bytes || 2 * 1024 * 1024),
                      formatBytes(caps?.url_import.max_bytes || 16 * 1024 * 1024),
                    )}
                  />
                  {urlError && <Alert type="error" showIcon title={urlError} />}
                  <Form form={urlForm} layout="vertical" onFinish={(v) => void handleImportUrl(v)}>
                    <Form.Item
                      name="url"
                      label="公开 URL"
                      rules={[
                        { required: true, message: '请输入 URL' },
                        {
                          validator: async (_, val: string | undefined) => {
                            if (val && !/^https?:\/\//i.test(val.trim())) {
                              throw new Error('仅支持 http:// 或 https:// 协议');
                            }
                          },
                        },
                      ]}
                    >
                      <Input
                      maxLength={caps?.url_import.max_url_length ?? 2048}
                      placeholder="https://docs.example.com/guide"
                    />
                    </Form.Item>
                    <Form.Item name="title" label="自定义标题（选填，留空自动提取）">
                      <Input maxLength={200} />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" loading={urlSubmitting}>
                      抓取并入库
                    </Button>
                  </Form>
                </Space>
              ),
            },
          ]}
        />
      </Space>
    </Drawer>
  );
}
