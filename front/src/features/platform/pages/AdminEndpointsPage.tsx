import {
  CheckCircleOutlined,
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SaveOutlined,
} from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Checkbox,
  Drawer,
  Form,
  Input,
  Radio,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { api, qk } from '@/api';
import type {
  EndpointAdapter,
  ModelCapability,
  ModelEndpoint,
  ModelEndpointInput,
} from '@/api/types';
import { EmptyState, ErrorState, PageHeader, StatusTag } from '@/components';

const ADAPTER_OPTIONS: Array<{ value: EndpointAdapter; label: string }> = [
  { value: 'openai_embeddings', label: 'openai_embeddings' },
  { value: 'openai_chat', label: 'openai_chat' },
  { value: 'openai_multimodal_chat', label: 'openai_multimodal_chat' },
  { value: 'cohere_rerank', label: 'cohere_rerank' },
  { value: 'bailian_rerank', label: 'bailian_rerank' },
];

const CAPABILITY_OPTIONS: Array<{ value: ModelCapability; label: string }> = [
  { value: 'embedding', label: 'Embedding' },
  { value: 'rerank', label: 'Rerank' },
  { value: 'graph_extraction', label: '图谱抽取' },
  { value: 'vlm', label: 'VLM 视觉' },
  { value: 'chat', label: 'Chat' },
];

interface EndpointFormValues {
  name: string;
  adapter: EndpointAdapter;
  category: 'external' | 'internal';
  base_url: string;
  capabilities: ModelCapability[];
  status: 'active' | 'disabled';
  spacesMode: 'all' | 'selected';
  spaceIds: string[];
  shared_api_key?: string;
}

export default function AdminEndpointsPage() {
  const { message } = AntdApp.useApp();
  const queryClient = useQueryClient();

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [editing, setEditing] = useState<ModelEndpoint | null>(null);
  const [form] = Form.useForm<EndpointFormValues>();
  const baseUrlWatch = Form.useWatch('base_url', form);
  const spacesModeWatch = Form.useWatch('spacesMode', form) ?? 'all';

  const endpointsQuery = useQuery({
    queryKey: qk.admin.endpoints,
    queryFn: () => api.adminApi.listEndpoints(),
  });

  const spacesQuery = useQuery({
    queryKey: qk.admin.spaces({ page_size: 100 }),
    queryFn: () => api.adminApi.listSpaces({ page_size: 100 }),
    enabled: drawerOpen,
  });

  const createMutation = useMutation({
    mutationFn: (body: ModelEndpointInput) => api.adminApi.createEndpoint(body),
    onSuccess: async () => {
      message.success('模型端点已登记');
      setDrawerOpen(false);
      await queryClient.invalidateQueries({ queryKey: qk.admin.endpoints });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '登记端点失败');
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({ id, body }: { id: string; body: Partial<ModelEndpointInput> }) =>
      api.adminApi.updateEndpoint(id, body),
    onSuccess: async () => {
      message.success('模型端点配置已更新');
      setDrawerOpen(false);
      setEditing(null);
      await queryClient.invalidateQueries({ queryKey: qk.admin.endpoints });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '更新端点失败');
    },
  });

  const testMutation = useMutation({
    mutationFn: (id: string) => api.adminApi.testEndpoint(id),
    onSuccess: (res) => {
      if (res.ok) {
        message.success(`端点合成测试通过${res.latency_ms ? `（${res.latency_ms} ms）` : ''}`);
      } else {
        message.error(`测试失败：${res.message}`);
      }
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '测试请求失败');
    },
  });

  const openCreate = () => {
    setEditing(null);
    form.setFieldsValue({
      name: '',
      adapter: 'openai_embeddings',
      category: 'internal',
      base_url: '',
      capabilities: ['embedding'],
      status: 'active',
      spacesMode: 'all',
      spaceIds: [],
      shared_api_key: '',
    });
    setDrawerOpen(true);
  };

  const openEdit = (ep: ModelEndpoint) => {
    setEditing(ep);
    form.setFieldsValue({
      name: ep.name,
      adapter: ep.adapter,
      category: ep.category,
      base_url: ep.base_url,
      capabilities: ep.capabilities,
      status: ep.status,
      spacesMode: ep.allowed_spaces.mode,
      spaceIds: ep.allowed_spaces.space_ids,
      shared_api_key: '',
    });
    setDrawerOpen(true);
  };

  const handleSave = async () => {
    const v = await form.validateFields();
    const payload: ModelEndpointInput = {
      name: v.name.trim(),
      adapter: v.adapter,
      category: v.category,
      base_url: v.base_url.trim(),
      capabilities: v.capabilities,
      status: v.status,
      allowed_spaces: {
        mode: v.spacesMode,
        space_ids: v.spacesMode === 'all' ? [] : v.spaceIds,
      },
      ...(v.shared_api_key?.trim() ? { shared_api_key: v.shared_api_key.trim() } : {}),
    };

    if (editing) {
      updateMutation.mutate({ id: editing.id, body: payload });
    } else {
      createMutation.mutate(payload);
    }
  };

  const baseUrlChanged =
    Boolean(editing) && Boolean(baseUrlWatch) && baseUrlWatch.trim() !== editing?.base_url;

  const columns: ColumnsType<ModelEndpoint> = [
    {
      title: '端点名称 / URL',
      key: 'name',
      render: (_, r) => (
        <Space direction="vertical" size={2}>
          <Typography.Text strong>{r.name}</Typography.Text>
          <Typography.Text code style={{ fontSize: 12 }}>
            {r.base_url}
          </Typography.Text>
        </Space>
      ),
    },
    {
      title: '网络分类',
      dataIndex: 'category',
      width: 110,
      render: (c: ModelEndpoint['category']) => <StatusTag kind="endpoint_category" value={c} />,
    },
    {
      title: '适配器',
      dataIndex: 'adapter',
      width: 185,
      render: (v: string) => <Typography.Text code>{v}</Typography.Text>,
    },
    {
      title: '能力',
      dataIndex: 'capabilities',
      render: (caps: ModelCapability[]) => (
        <Space size={4} wrap>
          {caps.map((c) => (
            <Tag key={c}>{c}</Tag>
          ))}
        </Space>
      ),
    },
    {
      title: '共享凭据',
      dataIndex: 'shared_credential',
      width: 150,
      render: (sc: ModelEndpoint['shared_credential']) =>
        sc ? <Typography.Text code>{sc.masked_key}</Typography.Text> : <Tag>未配置</Tag>,
    },
    {
      title: '版本 / 状态',
      key: 'ver',
      width: 120,
      render: (_, r) => (
        <Space size={6}>
          <Tag>v{r.version}</Tag>
          <Tag color={r.status === 'active' ? 'success' : 'default'}>
            {r.status === 'active' ? '启用' : '停用'}
          </Tag>
        </Space>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 165,
      render: (_, r) => (
        <Space size={4}>
          <Button
            type="link"
            size="small"
            icon={<CheckCircleOutlined />}
            loading={testMutation.isPending}
            onClick={() => testMutation.mutate(r.id)}
          >
            测试
          </Button>
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(r)}>
            编辑
          </Button>
        </Space>
      ),
    },
  ];

  return (
    <div>
      <PageHeader
        title="平台模型端点目录 (SSRF 白名单)"
        subtitle="所有可接入的外部或内网模型端点必须在此登记，空间仅能使用白名单内的端点。"
        extra={
          <Space>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void endpointsQuery.refetch()}
              loading={endpointsQuery.isFetching}
            >
              刷新
            </Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
              登记模型端点
            </Button>
          </Space>
        }
      />

      <Card>
        {endpointsQuery.isError ? (
          <ErrorState
            error={endpointsQuery.error}
            onRetry={() => void endpointsQuery.refetch()}
          />
        ) : (
          <Table<ModelEndpoint>
            rowKey="id"
            loading={endpointsQuery.isLoading}
            dataSource={endpointsQuery.data ?? []}
            columns={columns}
            pagination={false}
            locale={{ emptyText: <EmptyState description="尚未登记平台模型端点" /> }}
          />
        )}
      </Card>

      <Drawer
        open={drawerOpen}
        title={editing ? `编辑端点 · ${editing.name}` : '登记平台模型端点'}
        width={560}
        onClose={() => setDrawerOpen(false)}
        destroyOnHidden
        extra={
          <Space>
            <Button onClick={() => setDrawerOpen(false)}>取消</Button>
            <Button
              type="primary"
              icon={<SaveOutlined />}
              loading={createMutation.isPending || updateMutation.isPending}
              onClick={() => void handleSave()}
            >
              保存端点
            </Button>
          </Space>
        }
      >
        <Form form={form} layout="vertical">
          <Form.Item
            name="name"
            label="端点显示名称"
            rules={[{ required: true, message: '请输入端点名称' }]}
          >
            <Input placeholder="例如：内网 BGE-M3 Embedding 服务" maxLength={80} />
          </Form.Item>

          <Form.Item name="adapter" label="协议适配器" rules={[{ required: true }]}>
            <Select options={ADAPTER_OPTIONS} />
          </Form.Item>

          <Form.Item name="category" label="网络区域分类" rules={[{ required: true }]}>
            <Radio.Group>
              <Radio value="internal">企业内网 (internal)</Radio>
              <Radio value="external">外部云端 (external，需空间显式授权外发)</Radio>
            </Radio.Group>
          </Form.Item>

          <Form.Item
            name="base_url"
            label="Base URL"
            rules={[
              { required: true, message: '请输入合法的 http/https Base URL' },
              { type: 'url', message: '请输入合法 URL' },
            ]}
          >
            <Input placeholder="https://api.example.com/v1" />
          </Form.Item>

          {baseUrlChanged && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 16 }}
              title="变更 Base URL 将递增端点版本号"
              description={`当前版本为 v${editing?.version}，保存后将递增为 v${(editing?.version ?? 1) + 1}，依赖旧版本向量空间的知识库会收到变更提示。`}
            />
          )}

          <Form.Item
            name="capabilities"
            label="支持能力"
            rules={[{ required: true, message: '请至少勾选一项能力' }]}
          >
            <Checkbox.Group options={CAPABILITY_OPTIONS} />
          </Form.Item>

          <Form.Item name="status" label="端点状态" rules={[{ required: true }]}>
            <Radio.Group>
              <Radio value="active">启用</Radio>
              <Radio value="disabled">停用</Radio>
            </Radio.Group>
          </Form.Item>

          <Form.Item name="spacesMode" label="可用空间范围" rules={[{ required: true }]}>
            <Radio.Group>
              <Radio value="all">全部工作空间可用</Radio>
              <Radio value="selected">仅限指定工作空间</Radio>
            </Radio.Group>
          </Form.Item>

          {spacesModeWatch === 'selected' && (
            <Form.Item
              name="spaceIds"
              label="选择允许访问的空间"
              rules={[{ required: true, message: '请至少选择一个空间' }]}
            >
              <Select
                mode="multiple"
                loading={spacesQuery.isLoading}
                options={(spacesQuery.data?.items ?? []).map((sp) => ({
                  value: sp.id,
                  label: `${sp.name} (${sp.id})`,
                }))}
              />
            </Form.Item>
          )}

          <Form.Item
            name="shared_api_key"
            label={editing ? '更新平台共享 API Key（留空则保持不变）' : '平台共享 API Key（可选）'}
            extra="配置共享密钥后，空间无需自备 BYOK 凭据即可选用该端点（界面永久脱敏）。"
          >
            <Input.Password placeholder="可选，保存后脱敏展示" autoComplete="new-password" />
          </Form.Item>
        </Form>
      </Drawer>
    </div>
  );
}
