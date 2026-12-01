import { EditOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  App as AntdApp,
  Button,
  Card,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useMemo, useState } from 'react';
import { Link } from 'react-router';
import { api, apiMode, qk } from '@/api';
import type { AdminSpace } from '@/api/types';
import {
  CursorPagination,
  EmptyState,
  ErrorState,
  IdCopy,
  PageHeader,
  SecretRevealModal,
  TimeText,
} from '@/components';

export default function AdminSpacesPage() {
  const { message } = AntdApp.useApp();
  const queryClient = useQueryClient();

  const [searchInput, setSearchInput] = useState('');
  const [searchQ, setSearchQ] = useState('');
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const [createOpen, setCreateOpen] = useState(false);
  const [createForm] = Form.useForm<{
    name: string;
    description?: string;
    owner_email: string;
  }>();

  const [editingSpace, setEditingSpace] = useState<AdminSpace | null>(null);
  const [editForm] = Form.useForm<{
    name: string;
    description?: string;
    status: 'active' | 'archived';
  }>();
  const [reissueSpace, setReissueSpace] = useState<AdminSpace | null>(null);
  const [reissueForm] = Form.useForm<{ owner_email: string }>();

  const [revealItems, setRevealItems] = useState<
    Array<{ label: string; value: string; mono?: boolean }> | null
  >(null);
  const [revealTitle, setRevealTitle] = useState('空间创建成功 · 首位 Owner 一次性邀请链接');

  const currentCursor = cursorStack[cursorStack.length - 1];
  const params = useMemo(
    () => ({
      cursor: currentCursor,
      page_size: pageSize,
      q: searchQ || undefined,
    }),
    [currentCursor, pageSize, searchQ],
  );

  const spacesQuery = useQuery({
    queryKey: qk.admin.spaces(params),
    queryFn: () => api.adminApi.listSpaces(params),
  });

  const createMutation = useMutation({
    mutationFn: (body: { name: string; description?: string; owner_email: string }) =>
      api.adminApi.createSpace(body),
    onSuccess: async (res) => {
      setCreateOpen(false);
      createForm.resetFields();
      message.success(`空间「${res.space.name}」已创建，等待首位 Owner 接受邀请后激活`);
      await queryClient.invalidateQueries({ queryKey: ['admin', 'spaces'] });
      if (res.owner_invitation.invite_url) {
        setRevealTitle('空间创建成功 · 首位 Owner 一次性邀请链接');
        setRevealItems([
          { label: '空间名称', value: res.space.name },
          { label: 'Owner 邮箱', value: res.owner_invitation.email },
          { label: '一次性 Owner 邀请链接', value: res.owner_invitation.invite_url, mono: true },
        ]);
      }
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '创建空间失败');
    },
  });

  const resendOwnerMutation = useMutation({
    mutationFn: ({ spaceId, email }: { spaceId: string; email: string }) =>
      api.adminApi.resendOwnerInvitation(spaceId, email),
    onSuccess: async (res) => {
      setReissueSpace(null);
      reissueForm.resetFields();
      await queryClient.invalidateQueries({ queryKey: ['admin', 'spaces'] });
      if (res.invite_url) {
        setRevealTitle('已重发首位 Owner 邀请链接（原链接已作废）');
        setRevealItems([
          { label: 'Owner 邮箱', value: res.email },
          { label: '一次性 Owner 邀请链接', value: res.invite_url, mono: true },
        ]);
      } else {
        message.success('已重发首位 Owner 邀请');
      }
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '重发首位 Owner 邀请失败');
    },
  });

  const updateMutation = useMutation({
    mutationFn: ({
      id,
      body,
    }: {
      id: string;
      body: { name?: string; description?: string; status?: 'active' | 'archived' };
    }) => api.adminApi.updateSpace(id, body),
    onSuccess: async () => {
      message.success('空间信息已更新');
      setEditingSpace(null);
      await queryClient.invalidateQueries({ queryKey: ['admin', 'spaces'] });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '更新空间失败');
    },
  });

  const columns: ColumnsType<AdminSpace> = [
    {
      title: '空间名称',
      key: 'name',
      render: (_, r) => (
        <Space direction="vertical" size={2}>
          <Space size={6}>
            {r.status === 'active' && apiMode !== 'real' ? (
              <Link to={`/s/${r.id}/overview`}><Typography.Text strong>{r.name}</Typography.Text></Link>
            ) : (
              <Typography.Text strong>{r.name}</Typography.Text>
            )}
            <IdCopy value={r.id} />
          </Space>
          {r.description && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {r.description}
            </Typography.Text>
          )}
        </Space>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 145,
      render: (st: AdminSpace['status']) =>
        st === 'pending_owner' ? (
          <Tag color="warning">待首位 Owner 激活</Tag>
        ) : (
          <Tag color={st === 'active' ? 'success' : 'default'}>
            {st === 'active' ? '正常' : '已归档'}
          </Tag>
        ),
    },
    {
      title: '成员 / KB',
      key: 'counts',
      width: 120,
      render: (_, r) => `${r.member_count} 人 · ${r.kb_count} 库`,
    },
    {
      title: '所有者 (唯一 Owner)',
      dataIndex: 'owner',
      render: (owner: AdminSpace['owner'], record) => {
        if (record.status === 'pending_owner') {
          const email = record.pending_owner_invitation?.email ?? '';
          return (
            <Space size={6} wrap>
              <Tag color="orange">
                待激活：{email || '待接收'}
              </Tag>
              <Button
                type="link"
                size="small"
                onClick={() => {
                  setReissueSpace(record);
                  reissueForm.setFieldsValue({ owner_email: email });
                }}
              >
                重发首位 Owner 邀请
              </Button>
            </Space>
          );
        }
        return owner ? (
          <Tag color="gold">
            {owner.display_name}
            {owner.email ? ` (${owner.email})` : ''}
          </Tag>
        ) : null;
      },
    },
    {
      title: '创建时间',
      dataIndex: 'created_at',
      width: 170,
      render: (v: string) => <TimeText value={v} />,
    },
    ...(apiMode === 'real'
      ? []
      : [
          {
            title: '操作',
            key: 'actions',
            width: 100,
            render: (_: unknown, r: AdminSpace) => (
              <Button
                type="link"
                size="small"
                icon={<EditOutlined />}
                onClick={() => {
                  setEditingSpace(r);
                  editForm.setFieldsValue({
                    name: r.name,
                    description: r.description ?? '',
                    status: r.status === 'archived' ? 'archived' : 'active',
                  });
                }}
              >
                编辑
              </Button>
            ),
          },
        ]),
  ];

  return (
    <div>
      <PageHeader
        title="全平台工作空间管理"
        subtitle={apiMode === 'real' ? '创建工作空间并指派首位 Owner。' : '创建、归档工作空间并指派初始 Owner。'}
        extra={
          <Button
            type="primary"
            icon={<PlusOutlined />}
            onClick={() => {
              createForm.resetFields();
              setCreateOpen(true);
            }}
          >
            新建空间
          </Button>
        }
      />

      <Card>
        <Space style={{ marginBottom: 16 }} wrap>
          <Input.Search
            allowClear
            placeholder="搜索空间名称或 ID"
            style={{ width: 260 }}
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            onSearch={(val) => {
              setCursorStack([]);
              setSearchQ(val.trim());
            }}
          />
          <Button
            icon={<ReloadOutlined />}
            onClick={() => void spacesQuery.refetch()}
            loading={spacesQuery.isFetching}
          >
            刷新
          </Button>
        </Space>

        {spacesQuery.isError ? (
          <ErrorState error={spacesQuery.error} onRetry={() => void spacesQuery.refetch()} />
        ) : (
          <>
            <Table<AdminSpace>
              rowKey="id"
              loading={spacesQuery.isLoading}
              dataSource={spacesQuery.data?.items ?? []}
              columns={columns}
              pagination={false}
              locale={{ emptyText: <EmptyState description="暂无工作空间" /> }}
            />
            <CursorPagination
              hasPrev={cursorStack.length > 0}
              hasNext={Boolean(spacesQuery.data?.next_cursor)}
              pageSize={pageSize}
              total={spacesQuery.data?.total}
              loading={spacesQuery.isFetching}
              onPrev={() => setCursorStack((s) => s.slice(0, -1))}
              onNext={() => {
                const next = spacesQuery.data?.next_cursor;
                if (next) setCursorStack((s) => [...s, next]);
              }}
              onPageSizeChange={(size) => {
                setCursorStack([]);
                setPageSize(size);
              }}
            />
          </>
        )}
      </Card>

      <Modal
        open={createOpen}
        title="新建工作空间"
        okText="创建空间"
        cancelText="取消"
        confirmLoading={createMutation.isPending}
        onOk={async () => {
          const v = await createForm.validateFields();
          createMutation.mutate({
            name: v.name.trim(),
            description: v.description?.trim(),
            owner_email: v.owner_email.trim(),
          });
        }}
        onCancel={() => setCreateOpen(false)}
        destroyOnHidden
      >
        <Form form={createForm} layout="vertical">
          <Form.Item
            name="name"
            label="空间名称"
            rules={[{ required: true, message: '请输入空间名称' }]}
          >
            <Input placeholder="例如：法务合规空间" maxLength={60} />
          </Form.Item>
          <Form.Item name="description" label="空间描述">
            <Input.TextArea rows={2} maxLength={200} />
          </Form.Item>
          <Form.Item
            name="owner_email"
            label="初始 Owner 邮箱"
            rules={[
              { required: true, message: '请输入 Owner 邮箱' },
              { type: 'email', message: '邮箱格式无效' },
            ]}
          >
            <Input placeholder="owner@company.example" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        open={Boolean(editingSpace)}
        title={editingSpace ? `编辑空间 · ${editingSpace.name}` : '编辑空间'}
        okText="保存"
        cancelText="取消"
        confirmLoading={updateMutation.isPending}
        onOk={async () => {
          if (!editingSpace) return;
          const v = await editForm.validateFields();
          updateMutation.mutate({
            id: editingSpace.id,
            body: {
              name: v.name.trim(),
              description: v.description?.trim(),
              status: v.status,
            },
          });
        }}
        onCancel={() => setEditingSpace(null)}
        destroyOnHidden
      >
        <Form form={editForm} layout="vertical">
          <Form.Item
            name="name"
            label="空间名称"
            rules={[{ required: true, message: '请输入空间名称' }]}
          >
            <Input maxLength={60} />
          </Form.Item>
          <Form.Item name="description" label="空间描述">
            <Input.TextArea rows={2} maxLength={200} />
          </Form.Item>
          <Form.Item
            name="status"
            label="空间状态"
            extra={
              editingSpace?.status === 'pending_owner'
                ? '待首位 Owner 接受邀请后将自动激活，此处暂不可切换状态'
                : undefined
            }
            rules={[{ required: true }]}
          >
            <Select
              disabled={editingSpace?.status === 'pending_owner'}
              options={[
                { value: 'active', label: '正常 (active)' },
                { value: 'archived', label: '已归档 (archived)' },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        open={Boolean(reissueSpace)}
        title={reissueSpace ? `重发 / 替换首位 Owner 邀请 · ${reissueSpace.name}` : '重发首位 Owner 邀请'}
        okText="确认发送并生成新链接"
        cancelText="取消"
        confirmLoading={resendOwnerMutation.isPending}
        onOk={async () => {
          if (!reissueSpace) return;
          const v = await reissueForm.validateFields();
          resendOwnerMutation.mutate({
            spaceId: reissueSpace.id,
            email: v.owner_email.trim(),
          });
        }}
        onCancel={() => {
          setReissueSpace(null);
          reissueForm.resetFields();
        }}
        destroyOnHidden
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Typography.Text type="secondary">
            提交后将作废原有待激活邀请，并为下方邮箱生成新的一次性激活链接。
          </Typography.Text>
          <Form form={reissueForm} layout="vertical">
            <Form.Item
              name="owner_email"
              label="首位 Owner 邮箱"
              rules={[
                { required: true, message: '请输入 Owner 邮箱' },
                { type: 'email', message: '邮箱格式无效' },
              ]}
            >
              <Input placeholder="owner@company.example" />
            </Form.Item>
          </Form>
        </Space>
      </Modal>

      <SecretRevealModal
        open={Boolean(revealItems)}
        title={revealTitle}
        items={revealItems ?? []}
        onClose={() => setRevealItems(null)}
      />
    </div>
  );
}
