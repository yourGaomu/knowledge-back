import {
  BarChartOutlined,
  CopyOutlined,
  EditOutlined,
  KeyOutlined,
  PlusOutlined,
  ReloadOutlined,
  StopOutlined,
  SyncOutlined,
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
  InputNumber,
  Radio,
  Segmented,
  Select,
  Space,
  Statistic,
  Row,
  Col,
  Table,
  Tabs,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useMemo, useState } from 'react';
import { api, devScopeConfig, qk } from '@/api';
import type { McpToken, McpTokenCreateRequest, McpTokenSecret, McpTool } from '@/api/types';
import {
  ConfirmDangerModal,
  EmptyState,
  ErrorState,
  PageHeader,
  SecretRevealModal,
  StatusTag,
  TimeText,
} from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { usePermission } from '@/hooks/usePermission';
import { useSessionStore } from '@/stores/session';

const MCP_TOOLS: Array<{ value: McpTool; label: string; desc: string }> = [
  { value: 'list_knowledge_bases', label: 'list_knowledge_bases', desc: '列出授权知识库' },
  { value: 'search_knowledge', label: 'search_knowledge', desc: '混合检索与重排' },
  { value: 'read_source', label: 'read_source', desc: '按定位读取原文片段' },
  { value: 'read_chunk_context', label: 'read_chunk_context', desc: '读取切片上下文邻域' },
  { value: 'query_graph', label: 'query_graph', desc: '查询实体关系与证据' },
];

interface TokenFormValues {
  name: string;
  expires_in_days: number | null;
  scopeMode: 'all' | 'selected';
  kbIds: string[];
  tools: McpTool[];
  rate_limit_per_minute: number;
  max_response_tokens: number;
}

function buildClientSnippet(endpointUrl: string, secret: string) {
  return JSON.stringify(
    {
      mcpServers: {
        'myai-knowledge': {
          transport: 'streamable-http',
          url: endpointUrl,
          headers: {
            Authorization: `Bearer ${secret}`,
          },
        },
      },
    },
    null,
    2,
  );
}

export default function McpTokensPage() {
  const { message } = AntdApp.useApp();
  const queryClient = useQueryClient();
  const { spaceId } = useCurrentSpace();
  const can = usePermission();
  const currentUser = useSessionStore((s) => s.user);
  const canSelfManage = can('mcp.self_manage');
  const isSpaceManager = can('mcp.manage');
  const { data: caps } = useCapabilities();

  const [scopeTab, setScopeTab] = useState<'mine' | 'all'>('mine');
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [editingToken, setEditingToken] = useState<McpToken | null>(null);
  const [form] = Form.useForm<TokenFormValues>();
  const scopeModeWatch = Form.useWatch('scopeMode', form) ?? 'selected';

  const [rotatingToken, setRotatingToken] = useState<McpToken | null>(null);
  const [revokingToken, setRevokingToken] = useState<McpToken | null>(null);
  const [revealedSecret, setRevealedSecret] = useState<McpTokenSecret | null>(null);

  const [usageToken, setUsageToken] = useState<McpToken | null>(null);
  const [usageWindow, setUsageWindow] = useState<'24h' | '7d'>('24h');

  const effectiveScope: 'mine' | 'all' = isSpaceManager ? scopeTab : 'mine';

  const tokensQuery = useQuery({
    queryKey: [...qk.mcpTokens(spaceId), effectiveScope],
    queryFn: () => api.mcpApi.listTokens(spaceId, effectiveScope),
    enabled: Boolean(spaceId),
  });

  const kbsQuery = useQuery({
    queryKey: qk.kbs(spaceId, { page_size: 100 }),
    queryFn: () => api.kbApi.list(spaceId, { page_size: 100 }),
    enabled: Boolean(spaceId),
  });

  const readableKbs = useMemo(
    () => (kbsQuery.data?.items ?? []).filter((kb) => kb.access.can_read_content),
    [kbsQuery.data],
  );

  const usageQuery = useQuery({
    queryKey: qk.mcpUsage(spaceId, usageToken?.id ?? '', usageWindow),
    queryFn: () => api.mcpApi.usage(spaceId, usageToken!.id, usageWindow),
    enabled: Boolean(spaceId && usageToken),
  });

  const kbNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const kb of kbsQuery.data?.items ?? []) {
      map.set(kb.id, kb.name);
    }
    return map;
  }, [kbsQuery.data]);

  const publicEndpoint =
    devScopeConfig.mcpPublicUrl ||
    caps?.mcp.endpoint_url ||
    (typeof window !== 'undefined' ? `${window.location.origin}/mcp` : '/mcp');

  const createMutation = useMutation({
    mutationFn: (body: McpTokenCreateRequest) => api.mcpApi.createToken(spaceId, body),
    onSuccess: async (res) => {
      setDrawerOpen(false);
      setRevealedSecret(res);
      await queryClient.invalidateQueries({ queryKey: qk.mcpTokens(spaceId) });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '创建 MCP 令牌失败');
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({ id, body }: { id: string; body: Omit<McpTokenCreateRequest, 'expires_in_days'> }) =>
      api.mcpApi.updateToken(spaceId, id, body),
    onSuccess: async () => {
      message.success('MCP 令牌配置已更新');
      setDrawerOpen(false);
      setEditingToken(null);
      await queryClient.invalidateQueries({ queryKey: qk.mcpTokens(spaceId) });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '更新 MCP 令牌失败');
    },
  });

  const rotateMutation = useMutation({
    mutationFn: (id: string) => api.mcpApi.rotateToken(spaceId, id),
    onSuccess: async (res) => {
      setRotatingToken(null);
      setRevealedSecret(res);
      await queryClient.invalidateQueries({ queryKey: qk.mcpTokens(spaceId) });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '轮换失败');
    },
  });

  const revokeMutation = useMutation({
    mutationFn: (id: string) => api.mcpApi.revokeToken(spaceId, id),
    onSuccess: async () => {
      message.success('令牌已吊销');
      setRevokingToken(null);
      await queryClient.invalidateQueries({ queryKey: qk.mcpTokens(spaceId) });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '吊销失败');
    },
  });

  const openCreateDrawer = () => {
    setEditingToken(null);
    form.setFieldsValue({
      name: '',
      expires_in_days: 90,
      scopeMode: 'selected',
      kbIds: readableKbs.length > 0 ? [readableKbs[0]!.id] : [],
      tools: MCP_TOOLS.map((t) => t.value),
      rate_limit_per_minute: 60,
      max_response_tokens: 4000,
    });
    setDrawerOpen(true);
  };

  const openEditDrawer = (token: McpToken) => {
    setEditingToken(token);
    form.setFieldsValue({
      name: token.name,
      expires_in_days: null,
      scopeMode: token.kb_scope.mode,
      kbIds: token.kb_scope.kb_ids,
      tools: token.tools,
      rate_limit_per_minute: token.rate_limit_per_minute,
      max_response_tokens: token.max_response_tokens,
    });
    setDrawerOpen(true);
  };

  const handleSubmitDrawer = async () => {
    const values = await form.validateFields();
    if (values.scopeMode === 'selected' && (!values.kbIds || values.kbIds.length === 0)) {
      message.error('指定知识库范围时，请至少选择一个知识库');
      return;
    }
    const basePayload = {
      name: values.name.trim(),
      kb_scope: {
        mode: values.scopeMode,
        kb_ids: values.scopeMode === 'all' ? [] : values.kbIds,
      },
      tools: values.tools,
      rate_limit_per_minute: values.rate_limit_per_minute,
      max_response_tokens: values.max_response_tokens,
    };

    if (editingToken) {
      updateMutation.mutate({ id: editingToken.id, body: basePayload });
    } else {
      createMutation.mutate({
        ...basePayload,
        expires_in_days: values.expires_in_days,
      });
    }
  };

  const columns: ColumnsType<McpToken> = [
    {
      title: '名称 / 前缀',
      key: 'name',
      render: (_, r) => (
        <Space direction="vertical" size={2}>
          <Space size={6}>
            <Typography.Text strong>{r.name}</Typography.Text>
            {r.owner.id === currentUser?.id && <Tag color="blue">我的</Tag>}
          </Space>
          <Typography.Text code>{r.prefix}…</Typography.Text>
        </Space>
      ),
    },
    ...(effectiveScope === 'all'
      ? [
          {
            title: '归属成员',
            key: 'owner',
            width: 170,
            render: (_: unknown, r: McpToken) => (
              <Space direction="vertical" size={0}>
                <Typography.Text strong>{r.owner.display_name}</Typography.Text>
                {r.owner.email && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {r.owner.email}
                  </Typography.Text>
                )}
              </Space>
            ),
          },
        ]
      : []),
    {
      title: '状态',
      dataIndex: 'status',
      width: 100,
      render: (st: McpToken['status']) => <StatusTag kind="mcp" value={st} />,
    },
    {
      title: '知识库范围',
      key: 'kb_scope',
      render: (_, r) =>
        r.kb_scope.mode === 'all' ? (
          <Tag color="blue">当前空间全部知识库</Tag>
        ) : (
          <Space size={4} wrap>
            {r.kb_scope.kb_ids.map((id) => (
              <Tag key={id}>{kbNameMap.get(id) ?? id}</Tag>
            ))}
          </Space>
        ),
    },
    {
      title: '授权工具',
      dataIndex: 'tools',
      render: (tools: McpTool[]) => (
        <Space size={4} wrap>
          {tools.map((tool) => (
            <Tag key={tool}>{tool}</Tag>
          ))}
        </Space>
      ),
    },
    {
      title: '限流 / 单次返回上限',
      key: 'limits',
      width: 170,
      render: (_, r) => (
        <Typography.Text type="secondary">
          {r.rate_limit_per_minute} 次/分 · {r.max_response_tokens} tokens
        </Typography.Text>
      ),
    },
    {
      title: '最近使用 / 过期时间',
      key: 'times',
      width: 190,
      render: (_, r) => (
        <Space direction="vertical" size={2}>
          <span>
            最近：{r.last_used_at ? <TimeText value={r.last_used_at} /> : <Typography.Text type="secondary">尚未使用</Typography.Text>}
          </span>
          <span>
            过期：{r.expires_at ? <TimeText value={r.expires_at} /> : <Typography.Text type="secondary">永久有效</Typography.Text>}
          </span>
        </Space>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 240,
      render: (_, r) => {
        const isMine = r.owner.id === currentUser?.id;
        const canEditOrRotate = isMine && r.status === 'active';
        const canRevoke = (isMine || isSpaceManager) && r.status === 'active';
        return (
          <Space size={4} wrap>
            <Button
              type="link"
              size="small"
              icon={<BarChartOutlined />}
              onClick={() => {
                setUsageWindow('24h');
                setUsageToken(r);
              }}
            >
              用量
            </Button>
            {isMine ? (
              <>
                <Button
                  type="link"
                  size="small"
                  icon={<EditOutlined />}
                  disabled={!canEditOrRotate}
                  onClick={() => openEditDrawer(r)}
                >
                  编辑
                </Button>
                <Button
                  type="link"
                  size="small"
                  icon={<SyncOutlined />}
                  disabled={!canEditOrRotate}
                  onClick={() => setRotatingToken(r)}
                >
                  轮换
                </Button>
              </>
            ) : (
              isSpaceManager && (
                <Tooltip title="仅令牌归属人可编辑范围或轮换密钥；空间管理员可查看与吊销">
                  <Button type="link" size="small" icon={<EditOutlined />} disabled>
                    编辑
                  </Button>
                </Tooltip>
              )
            )}
            {(isMine || isSpaceManager) && (
              <Button
                type="link"
                danger
                size="small"
                icon={<StopOutlined />}
                disabled={!canRevoke}
                onClick={() => setRevokingToken(r)}
              >
                吊销
              </Button>
            )}
          </Space>
        );
      },
    },
  ];

  return (
    <div>
      <PageHeader
        title="MCP 访问令牌"
        subtitle="任一拥有知识库读权限的空间成员均可签发个人只读 MCP 令牌；运行时严格取「令牌范围 ∩ 成员身份 ∩ 知识库授权 ∩ 只读工具」交集。"
        extra={
          <Space>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void tokensQuery.refetch()}
              loading={tokensQuery.isFetching}
            >
              刷新
            </Button>
            {canSelfManage && (
              <Button
                type="primary"
                icon={<PlusOutlined />}
                disabled={readableKbs.length === 0}
                onClick={openCreateDrawer}
              >
                创建个人令牌
              </Button>
            )}
          </Space>
        }
      />

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        title="V1 只读 MCP 服务端点（Streamable HTTP）"
        description={
          <Space wrap>
            <Typography.Text code>{publicEndpoint}</Typography.Text>
            <Button
              size="small"
              icon={<CopyOutlined />}
              onClick={async () => {
                await navigator.clipboard.writeText(publicEndpoint);
                message.success('已复制 MCP 端点地址');
              }}
            >
              复制地址
            </Button>
            <Typography.Text type="secondary">
              V1 仅开放 5 个只读知识工具；团队集成可使用企业托管的专用账号签发个人令牌。
            </Typography.Text>
          </Space>
        }
      />

      <Card>
        {isSpaceManager && (
          <Tabs
            activeKey={scopeTab}
            onChange={(k) => setScopeTab(k as 'mine' | 'all')}
            items={[
              { key: 'mine', label: '我的个人令牌' },
              { key: 'all', label: '空间全部令牌（治理视图）' },
            ]}
            style={{ marginBottom: 8 }}
          />
        )}
        {tokensQuery.isError ? (
          <ErrorState error={tokensQuery.error} onRetry={() => void tokensQuery.refetch()} />
        ) : (
          <Table<McpToken>
            rowKey="id"
            loading={tokensQuery.isLoading}
            dataSource={tokensQuery.data ?? []}
            columns={columns}
            pagination={false}
            locale={{
              emptyText: (
                <EmptyState
                  description={
                    effectiveScope === 'all'
                      ? '当前空间尚无任何成员创建 MCP 令牌'
                      : '您尚未创建个人 MCP 令牌，点击右上角「创建个人令牌」开始接入'
                  }
                />
              ),
            }}
          />
        )}
      </Card>

      <Drawer
        open={drawerOpen}
        title={editingToken ? `编辑令牌 · ${editingToken.name}` : '创建 MCP 只读令牌'}
        width={560}
        onClose={() => setDrawerOpen(false)}
        destroyOnHidden
        extra={
          <Space>
            <Button onClick={() => setDrawerOpen(false)}>取消</Button>
            <Button
              type="primary"
              icon={<KeyOutlined />}
              loading={createMutation.isPending || updateMutation.isPending}
              onClick={() => void handleSubmitDrawer()}
            >
              {editingToken ? '保存变更' : '创建并生成密钥'}
            </Button>
          </Space>
        }
      >
        <Form form={form} layout="vertical">
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 16 }}
            title="个人令牌权限交集说明"
            description="令牌归属于您个人账号，仅能访问您在当前空间内拥有读取权限的知识库（受限库需先加入访问清单）；成员被移出空间时将自动吊销名下令牌。"
          />
          <Form.Item
            name="name"
            label="令牌名称"
            rules={[{ required: true, message: '请输入令牌名称' }]}
          >
            <Input placeholder="例如：Claude Desktop - 研发规范库" maxLength={60} />
          </Form.Item>

          {!editingToken && (
            <Form.Item name="expires_in_days" label="有效期">
              <Select
                options={[
                  { value: 7, label: '7 天' },
                  { value: 30, label: '30 天' },
                  { value: 90, label: '90 天（推荐）' },
                  { value: 365, label: '365 天' },
                  { value: null, label: '永不过期' },
                ]}
              />
            </Form.Item>
          )}

          <Form.Item name="scopeMode" label="知识库访问范围" rules={[{ required: true }]}>
            <Radio.Group>
              <Radio value="selected">仅限指定知识库（推荐）</Radio>
              <Radio value="all">动态跟随我有权访问的全部知识库</Radio>
            </Radio.Group>
          </Form.Item>

          {scopeModeWatch === 'selected' && (
            <Form.Item
              name="kbIds"
              label="选择授权知识库（仅展示您有内容读取权限的知识库）"
              rules={[{ required: true, message: '请选择至少一个知识库' }]}
            >
              <Select
                mode="multiple"
                placeholder="选择一个或多个知识库"
                options={readableKbs.map((kb) => ({
                  value: kb.id,
                  label: kb.visibility === 'restricted' ? `${kb.name}（受限已授权）` : kb.name,
                }))}
              />
            </Form.Item>
          )}

          <Form.Item
            name="tools"
            label="允许调用的只读工具"
            rules={[{ required: true, message: '请至少保留一个工具' }]}
          >
            <Checkbox.Group style={{ width: '100%' }}>
              <Space direction="vertical" size={6}>
                {MCP_TOOLS.map((tool) => (
                  <Checkbox key={tool.value} value={tool.value}>
                    <Typography.Text code>{tool.label}</Typography.Text>{' '}
                    <Typography.Text type="secondary">{tool.desc}</Typography.Text>
                  </Checkbox>
                ))}
              </Space>
            </Checkbox.Group>
          </Form.Item>

          <Row gutter={16}>
            <Col span={12}>
              <Form.Item
                name="rate_limit_per_minute"
                label="每分钟请求上限"
                rules={[{ required: true }]}
              >
                <InputNumber min={1} max={6000} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
            <Col span={12}>
              <Form.Item
                name="max_response_tokens"
                label="单次最大返回 Token"
                rules={[{ required: true }]}
              >
                <InputNumber min={256} max={32000} step={500} style={{ width: '100%' }} />
              </Form.Item>
            </Col>
          </Row>
        </Form>
      </Drawer>

      <Drawer
        open={Boolean(usageToken)}
        title={usageToken ? `MCP 令牌用量 · ${usageToken.name}` : '令牌用量'}
        width={680}
        onClose={() => setUsageToken(null)}
        destroyOnHidden
        extra={
          <Segmented<'24h' | '7d'>
            value={usageWindow}
            options={[
              { label: '近 24 小时', value: '24h' },
              { label: '近 7 天', value: '7d' },
            ]}
            onChange={(v) => setUsageWindow(v)}
          />
        }
      >
        {usageQuery.isError ? (
          <ErrorState error={usageQuery.error} onRetry={() => void usageQuery.refetch()} />
        ) : (
          <Space direction="vertical" size={16} style={{ width: '100%' }}>
            <Row gutter={12}>
              <Col span={6}>
                <Card size="small">
                  <Statistic title="总调用" value={usageQuery.data?.calls ?? 0} />
                </Card>
              </Col>
              <Col span={6}>
                <Card size="small">
                  <Statistic title="失败" value={usageQuery.data?.errors ?? 0} />
                </Card>
              </Col>
              <Col span={6}>
                <Card size="small">
                  <Statistic title="越权拒绝" value={usageQuery.data?.denied ?? 0} />
                </Card>
              </Col>
              <Col span={6}>
                <Card size="small">
                  <Statistic title="触发限流" value={usageQuery.data?.rate_limited ?? 0} />
                </Card>
              </Col>
            </Row>

            <Card size="small" title="按工具调用分布">
              <Space wrap>
                {Object.entries(usageQuery.data?.by_tool ?? {}).map(([tool, count]) => (
                  <Tag key={tool} color="blue">
                    {tool}: {count ?? 0}
                  </Tag>
                ))}
                {Object.keys(usageQuery.data?.by_tool ?? {}).length === 0 && (
                  <Typography.Text type="secondary">该窗口内暂无工具调用记录</Typography.Text>
                )}
              </Space>
            </Card>

            <Card size="small" title="最近调用记录">
              <Table
                size="small"
                rowKey="id"
                loading={usageQuery.isLoading}
                dataSource={usageQuery.data?.recent ?? []}
                pagination={false}
                columns={[
                  { title: '时间', dataIndex: 'at', width: 165, render: (v: string) => <TimeText value={v} /> },
                  { title: '动作', dataIndex: 'action', render: (v: string) => <Typography.Text code>{v}</Typography.Text> },
                  { title: '结果', dataIndex: 'result', width: 90, render: (v: 'success' | 'denied' | 'failed') => <StatusTag kind="audit_result" value={v} /> },
                  { title: '来源 IP', dataIndex: 'ip', width: 130, render: (v: string | null) => v ?? '—' },
                ]}
              />
            </Card>
          </Space>
        )}
      </Drawer>

      <ConfirmDangerModal
        open={Boolean(rotatingToken)}
        title="轮换 MCP 令牌密钥"
        description={
          rotatingToken
            ? `轮换将为「${rotatingToken.name}」生成新密钥并使旧密钥立即失效，正在连接的 MCP 客户端需同步更新配置。`
            : ''
        }
        confirmText="确认轮换"
        loading={rotateMutation.isPending}
        onConfirm={async () => {
          if (rotatingToken) await rotateMutation.mutateAsync(rotatingToken.id);
        }}
        onCancel={() => setRotatingToken(null)}
      />

      <ConfirmDangerModal
        open={Boolean(revokingToken)}
        title="吊销 MCP 令牌"
        description={
          revokingToken
            ? `吊销后，使用「${revokingToken.name}」的客户端请求将被立即拒绝，且不可恢复。`
            : ''
        }
        confirmText="确认吊销"
        loading={revokeMutation.isPending}
        onConfirm={async () => {
          if (revokingToken) await revokeMutation.mutateAsync(revokingToken.id);
        }}
        onCancel={() => setRevokingToken(null)}
      />

      <SecretRevealModal
        open={Boolean(revealedSecret)}
        title="MCP 令牌密钥（仅显示这一次）"
        items={
          revealedSecret
            ? [
                { label: '令牌名称', value: revealedSecret.token.name },
                { label: 'Bearer Token', value: revealedSecret.secret, mono: true },
                {
                  label: 'MCP 端点地址',
                  value: revealedSecret.endpoint_url || publicEndpoint,
                  mono: true,
                },
              ]
            : []
        }
        snippet={
          revealedSecret
            ? {
                title: '客户端 Streamable HTTP 配置示例（可直接复制到 MCP 宿主配置）',
                language: 'json',
                content: buildClientSnippet(
                  revealedSecret.endpoint_url || publicEndpoint,
                  revealedSecret.secret,
                ),
              }
            : undefined
        }
        onClose={() => setRevealedSecret(null)}
      />
    </div>
  );
}
