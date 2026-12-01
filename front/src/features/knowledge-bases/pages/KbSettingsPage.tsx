import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Checkbox,
  Form,
  Input,
  InputNumber,
  Progress,
  Select,
  Skeleton,
  Space,
  Switch,
  Tag,
  Typography,
} from 'antd';
import { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import { api, qk } from '@/api';
import type { KbSettings, ReindexJob } from '@/api/types';
import { Can, ConfirmDangerModal, ErrorState } from '@/components';
import { useBeforeUnload } from '@/hooks/useBeforeUnload';
import { useCurrentKb } from '@/hooks/useCurrentKb';

export default function KbSettingsPage() {
  const { spaceId, kbId, data: kb } = useCurrentKb();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message, modal } = AntdApp.useApp();

  const [form] = Form.useForm();
  const [dirty, setDirty] = useState(false);
  const [activeReindexId, setActiveReindexId] = useState<string | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);

  useBeforeUnload(dirty);

  const settingsQuery = useQuery({
    queryKey: qk.kbSettings(spaceId, kbId),
    queryFn: () => api.kbApi.getSettings(spaceId, kbId),
    enabled: Boolean(spaceId && kbId),
  });

  const endpointsQuery = useQuery({
    queryKey: qk.spaceEndpoints(spaceId),
    queryFn: () => api.modelsApi.listEndpoints(spaceId),
    enabled: Boolean(spaceId),
  });

  const credentialsQuery = useQuery({
    queryKey: qk.credentials(spaceId),
    queryFn: () => api.modelsApi.listCredentials(spaceId),
    enabled: Boolean(spaceId),
  });

  const egressQuery = useQuery({
    queryKey: qk.egress(spaceId),
    queryFn: () => api.modelsApi.getEgressPolicy(spaceId),
    enabled: Boolean(spaceId),
  });

  const reindexQuery = useQuery({
    queryKey: qk.reindexJob(spaceId, kbId, activeReindexId ?? ''),
    queryFn: () => api.kbApi.getReindexJob(spaceId, kbId, activeReindexId!),
    enabled: Boolean(activeReindexId),
    refetchInterval: (q) => (q.state.data?.status === 'running' ? 5000 : false),
  });

  useEffect(() => {
    if (settingsQuery.data) {
      form.setFieldsValue(settingsQuery.data);
      setDirty(false);
    }
  }, [form, settingsQuery.data]);

  const saveMutation = useMutation({
    mutationFn: (nextSettings: KbSettings) =>
      api.kbApi.updateSettings(spaceId, kbId, {
        ...nextSettings,
        expected_settings_version: settingsQuery.data!.version,
      }),
    onSuccess: (res) => {
      setDirty(false);
      message.success('知识库设置已保存');
      if (res.reindex_job) {
        setActiveReindexId(res.reindex_job.id);
      }
      void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId) });
      void queryClient.invalidateQueries({ queryKey: qk.kbSettings(spaceId, kbId) });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '保存失败'),
  });

  const archiveMutation = useMutation({
    mutationFn: () =>
      kb?.status === 'archived'
        ? api.kbApi.unarchive(spaceId, kbId)
        : api.kbApi.archive(spaceId, kbId),
    onSuccess: () => {
      message.success(kb?.status === 'archived' ? '已恢复知识库' : '已归档知识库');
      void queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId) });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.kbApi.remove(spaceId, kbId, kb!.name),
    onSuccess: () => {
      setDeleteOpen(false);
      message.success('已提交删除任务');
      navigate(`/s/${spaceId}/kb`, { replace: true });
    },
  });

  if (settingsQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 10 }} />;
  }
  if (settingsQuery.isError || !settingsQuery.data) {
    return <ErrorState error={settingsQuery.error} onRetry={() => void settingsQuery.refetch()} />;
  }

  const current = settingsQuery.data;
  const endpoints = endpointsQuery.data ?? [];
  const creds = credentialsQuery.data ?? [];
  const egress = egressQuery.data;

  const isEndpointAuthorized = (epId?: string) => {
    if (!epId) return true;
    const ep = endpoints.find((e) => e.id === epId);
    if (!ep || ep.category === 'internal') return true;
    return Boolean(egress?.external_enabled);
  };

  const handleFinish = (values: KbSettings) => {
    const merged: KbSettings = {
      ...current,
      ...values,
      chunking: { ...values.chunking, keep_table_rows: true },
    };
    const embedChanged =
      JSON.stringify(current.embedding?.endpoint_id) !== JSON.stringify(merged.embedding?.endpoint_id) ||
      current.embedding?.model_id !== merged.embedding?.model_id ||
      current.embedding?.dimension !== merged.embedding?.dimension ||
      current.embedding?.distance !== merged.embedding?.distance;

    if (embedChanged) {
      modal.confirm({
        title: '修改 Embedding Profile 将触发全库索引重建',
        content:
          '向量空间变更后，系统将在后台按新 Profile 重建全部向量索引；重建完成切换前，旧版本索引仍可继续服务检索。确认保存吗？',
        onOk: () => saveMutation.mutateAsync(merged).then(() => undefined),
      });
    } else {
      saveMutation.mutate(merged);
    }
  };

  const job: ReindexJob | undefined = reindexQuery.data;

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {job && (
        <Alert
          type={job.status === 'failed' ? 'error' : job.status === 'completed' ? 'success' : 'info'}
          showIcon
          title={`索引重建任务（${job.status}）`}
          description={
            <Progress
              percent={
                job.progress.total_chunks > 0
                  ? Math.round((job.progress.done_chunks / job.progress.total_chunks) * 100)
                  : 0
              }
              size="small"
            />
          }
        />
      )}

      <Form
        form={form}
        layout="vertical"
        onValuesChange={() => setDirty(true)}
        onFinish={handleFinish}
      >
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <Card title="1. 检索通道开关">
            <Space size={24} wrap>
              <Form.Item name={['channels', 'bm25']} label="BM25 关键词" valuePropName="checked">
                <Switch />
              </Form.Item>
              <Form.Item name={['channels', 'vector']} label="向量检索" valuePropName="checked">
                <Switch />
              </Form.Item>
              <Form.Item name={['channels', 'graph']} label="基础知识图谱" valuePropName="checked">
                <Switch />
              </Form.Item>
            </Space>
          </Card>

          <Card title="2. 解析、OCR 与可选 VLM">
            <Space size={24} wrap>
              <Form.Item name={['parsing', 'ocr_enabled']} label="启用扫描件 OCR" valuePropName="checked">
                <Switch />
              </Form.Item>
              <Form.Item name={['parsing', 'vlm_enabled']} label="启用可选 VLM 页面理解" valuePropName="checked">
                <Switch />
              </Form.Item>
            </Space>
            <Form.Item name={['parsing', 'ocr_languages']} label="OCR 识别语言">
              <Select
                mode="multiple"
                style={{ maxWidth: 360 }}
                options={[
                  { value: 'chi_sim', label: '简体中文 (chi_sim)' },
                  { value: 'eng', label: '英文 (eng)' },
                ]}
              />
            </Form.Item>
          </Card>

          <Card title="3. 分块策略（仅对后续新入库/重解析生效）">
            <Space size={16} wrap>
              <Form.Item name={['chunking', 'max_chars']} label="单块最大字符数">
                <InputNumber min={200} max={4000} />
              </Form.Item>
              <Form.Item name={['chunking', 'overlap_chars']} label="重叠字符数">
                <InputNumber min={0} max={500} />
              </Form.Item>
              <Form.Item
                name={['chunking', 'prepend_heading_path']}
                label="检索文本前置章节路径"
                valuePropName="checked"
              >
                <Switch />
              </Form.Item>
              <Form.Item label="表格行完整性保护">
                <Checkbox checked disabled>
                  强制完整行与续表表头（V1 锁定）
                </Checkbox>
              </Form.Item>
            </Space>
          </Card>

          <Card title="4. Embedding Profile 与分词配置">
            <Alert
              type="info"
              style={{ marginBottom: 12 }}
              title={`中文分词：${current.analyzer_profile.label} · 预处理版本：${current.embedding?.preprocess_version ?? 'prep-v1'}`}
              description={
                current.embedding?.fingerprint && (
                  <Typography.Text className="mk-mono" style={{ fontSize: 12 }}>
                    Profile 摘要：{current.embedding.fingerprint}
                  </Typography.Text>
                )
              }
            />
            <Space size={16} wrap>
              <Form.Item name={['embedding', 'endpoint_id']} label="Embedding 端点">
                <Select
                  style={{ width: 260 }}
                  options={endpoints
                    .filter((e) => e.capabilities.includes('embedding'))
                    .map((e) => ({
                      value: e.id,
                      label: `${e.name} (${e.category === 'internal' ? '内网' : '外部'})`,
                    }))}
                />
              </Form.Item>
              <Form.Item name={['embedding', 'credential_id']} label="绑定凭证">
                <Select
                  style={{ width: 240 }}
                  options={creds.map((c) => ({
                    value: c.id,
                    label: `${c.name} (${c.masked_key})`,
                  }))}
                />
              </Form.Item>
              <Form.Item name={['embedding', 'model_id']} label="模型 ID">
                <Input placeholder="bge-m3" />
              </Form.Item>
              <Form.Item name={['embedding', 'dimension']} label="维度">
                <InputNumber min={128} max={4096} />
              </Form.Item>
              <Form.Item name={['embedding', 'distance']} label="距离度量">
                <Select
                  style={{ width: 150 }}
                  options={[
                    { value: 'cosine', label: 'Cosine' },
                    { value: 'l2', label: 'L2' },
                    { value: 'inner_product', label: 'Inner Product' },
                  ]}
                />
              </Form.Item>
              <Form.Item name={['embedding', 'normalize']} label="归一化" valuePropName="checked">
                <Switch />
              </Form.Item>
            </Space>
            {!isEndpointAuthorized(current.embedding?.endpoint_id) && (
              <Alert
                type="warning"
                showIcon
                title={
                  <span>
                    所选外部端点尚未在空间外发授权开启。
                    <Link to={`/s/${spaceId}/models`}> 前往授权 →</Link>
                  </span>
                }
              />
            )}
          </Card>

          <Card title="5. Rerank 重排与图谱抽取">
            <Space size={16} wrap>
              <Form.Item name={['rerank', 'enabled']} label="启用 BYOK Rerank" valuePropName="checked">
                <Switch />
              </Form.Item>
              <Form.Item name={['rerank', 'candidate_limit']} label="候选上限">
                <InputNumber min={5} max={100} />
              </Form.Item>
              <Form.Item name={['rerank', 'timeout_ms']} label="超时 (ms)">
                <InputNumber min={500} max={10000} />
              </Form.Item>
              <Form.Item name={['graph', 'extractor']} label="图谱抽取器">
                <Select
                  style={{ width: 180 }}
                  options={[
                    { value: 'rule', label: '本地规则抽取器' },
                    { value: 'llm', label: 'LLM 抽取器 (BYOK)' },
                  ]}
                />
              </Form.Item>
              <Form.Item name={['graph', 'entity_types']} label="实体类型">
                <Select mode="tags" style={{ minWidth: 260 }} />
              </Form.Item>
            </Space>
          </Card>

          <Card title="6. 默认检索参数">
            <Space size={16} wrap>
              <Form.Item name={['retrieval_defaults', 'top_k']} label="默认 Top-K">
                <InputNumber min={1} max={50} />
              </Form.Item>
              <Form.Item name={['retrieval_defaults', 'bm25_candidates']} label="BM25 候选">
                <InputNumber min={10} max={200} />
              </Form.Item>
              <Form.Item name={['retrieval_defaults', 'vector_candidates']} label="向量候选">
                <InputNumber min={10} max={200} />
              </Form.Item>
              <Form.Item name={['retrieval_defaults', 'rrf_k']} label="RRF K">
                <InputNumber min={1} max={200} />
              </Form.Item>
              <Form.Item name={['retrieval_defaults', 'graph_max_degree']} label="图谱 Hub 度数上限">
                <InputNumber min={5} max={500} />
              </Form.Item>
            </Space>
          </Card>

          <div>
            <Button type="primary" htmlType="submit" size="large" loading={saveMutation.isPending}>
              保存全部知识库设置
            </Button>
            {dirty && <Tag color="warning" style={{ marginLeft: 12 }}>有未保存修改</Tag>}
          </div>
        </Space>
      </Form>

      <Card title="危险操作区">
        <Space>
          <Can perm="kb.archive">
            <Button onClick={() => archiveMutation.mutate()} loading={archiveMutation.isPending}>
              {kb?.status === 'archived' ? '恢复知识库' : '归档知识库（只读）'}
            </Button>
          </Can>
          <Can perm="kb.delete">
            <Button danger onClick={() => setDeleteOpen(true)}>
              删除知识库
            </Button>
          </Can>
        </Space>
      </Card>

      <ConfirmDangerModal
        open={deleteOpen}
        title="删除知识库"
        description="删除后无法恢复，所有文档、切片与图谱证据将被清除。"
        requireText={kb?.name}
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
        onCancel={() => setDeleteOpen(false)}
      />
    </Space>
  );
}
