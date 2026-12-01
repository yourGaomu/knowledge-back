import {
  CheckCircleOutlined,
  CrownOutlined,
  ReloadOutlined,
  StopOutlined,
  UserAddOutlined,
} from '@ant-design/icons';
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
import { ApiError, api, qk } from '@/api';
import type { AdminUser, PlatformRole, SpaceRole } from '@/api/types';
import {
  ConfirmDangerModal,
  CursorPagination,
  EmptyState,
  ErrorState,
  PageHeader,
  SecretRevealModal,
  StatusTag,
  TimeText,
} from '@/components';
import { useSessionStore } from '@/stores/session';

export default function AdminUsersPage() {
  const { message, modal } = AntdApp.useApp();
  const queryClient = useQueryClient();
  const currentUser = useSessionStore((s) => s.user);

  const [searchInput, setSearchInput] = useState('');
  const [searchQ, setSearchQ] = useState('');
  const [statusFilter, setStatusFilter] = useState<AdminUser['status'] | undefined>();
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const [inviteOpen, setInviteOpen] = useState(false);
  const [inviteForm] = Form.useForm<{ email: string; space_id: string; role: SpaceRole }>();
  const [revealItems, setRevealItems] = useState<
    Array<{ label: string; value: string; mono?: boolean }> | null
  >(null);

  const [pendingAction, setPendingAction] = useState<{
    user: AdminUser;
    kind: 'disable' | 'enable' | 'grant_admin' | 'revoke_admin';
  } | null>(null);

  const currentCursor = cursorStack[cursorStack.length - 1];
  const params = useMemo(
    () => ({
      cursor: currentCursor,
      page_size: pageSize,
      q: searchQ || undefined,
      status: statusFilter,
    }),
    [currentCursor, pageSize, searchQ, statusFilter],
  );

  const usersQuery = useQuery({
    queryKey: qk.admin.users(params),
    queryFn: () => api.adminApi.listUsers(params),
  });

  const spacesQuery = useQuery({
    queryKey: qk.admin.spaces({ page_size: 100 }),
    queryFn: () => api.adminApi.listSpaces({ page_size: 100 }),
    enabled: inviteOpen,
  });

  const updateUserMutation = useMutation({
    mutationFn: ({
      id,
      body,
    }: {
      id: string;
      body: { status?: 'active' | 'disabled'; platform_role?: PlatformRole };
    }) => api.adminApi.updateUser(id, body),
    onSuccess: async () => {
      message.success('用户状态已更新');
      setPendingAction(null);
      await queryClient.invalidateQueries({ queryKey: ['admin', 'users'] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'last_platform_admin') {
        message.error('平台至少需要保留一位平台管理员');
        return;
      }
      if (err instanceof ApiError && err.code === 'owner_transfer_required') {
        const spaces = Array.isArray(err.details?.spaces)
          ? (err.details.spaces as Array<{ id: string; name: string }>)
          : [];
        setPendingAction(null);
        modal.error({
          title: '无法停用活跃空间的所有者账号',
          content: (
            <div>
              <Typography.Paragraph style={{ marginBottom: 8 }}>
                {err.message}
              </Typography.Paragraph>
              {spaces.length > 0 && (
                <Space size={4} wrap>
                  {spaces.map((sp) => (
                    <Tag key={sp.id} color="gold">
                      {sp.name} ({sp.id})
                    </Tag>
                  ))}
                </Space>
              )}
            </div>
          ),
        });
        return;
      }
      message.error(err instanceof Error ? err.message : '更新用户失败');
    },
  });

  const inviteMutation = useMutation({
    mutationFn: (body: { email: string; space_id: string; role: SpaceRole }) =>
      api.adminApi.inviteUserToSpace(body),
    onSuccess: async (res) => {
      setInviteOpen(false);
      inviteForm.resetFields();
      if (res.invite_url) {
        setRevealItems([
          { label: '受邀邮箱', value: res.email },
          { label: '一次性邀请链接', value: res.invite_url, mono: true },
        ]);
      } else {
        message.success('邀请已发送');
      }
      await queryClient.invalidateQueries({ queryKey: ['admin', 'users'] });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '发送邀请失败');
    },
  });

  const columns: ColumnsType<AdminUser> = [
    {
      title: '用户',
      key: 'user',
      render: (_, r) => (
        <Space direction="vertical" size={2}>
          <Space size={6}>
            <Typography.Text strong>{r.display_name}</Typography.Text>
            {r.id === currentUser?.id && <Tag color="blue">当前登录</Tag>}
          </Space>
          <Typography.Text type="secondary">{r.email}</Typography.Text>
        </Space>
      ),
    },
    {
      title: '平台角色',
      dataIndex: 'platform_role',
      width: 140,
      render: (role: PlatformRole) =>
        role === 'platform_admin' ? (
          <Tag color="purple">平台管理员</Tag>
        ) : (
          <Tag>普通用户</Tag>
        ),
    },
    {
      title: '账号状态',
      dataIndex: 'status',
      width: 100,
      render: (st: AdminUser['status']) => (
        <Tag color={st === 'active' ? 'success' : 'error'}>
          {st === 'active' ? '正常' : '已停用'}
        </Tag>
      ),
    },
    {
      title: '所属工作空间',
      dataIndex: 'spaces',
      render: (spaces: AdminUser['spaces']) => (
        <Space size={4} wrap>
          {spaces.length === 0 ? (
            <Typography.Text type="secondary">未加入任何空间</Typography.Text>
          ) : (
            spaces.map((sp) => (
              <Tag key={sp.space_id}>
                {sp.space_name} · <StatusTag kind="role" value={sp.role} />
              </Tag>
            ))
          )}
        </Space>
      ),
    },
    {
      title: '最近登录',
      dataIndex: 'last_login_at',
      width: 170,
      render: (v: string | null | undefined) =>
        v ? <TimeText value={v} /> : <Typography.Text type="secondary">从未登录</Typography.Text>,
    },
    {
      title: '操作',
      key: 'actions',
      width: 240,
      render: (_, r) => (
        <Space size={4} wrap>
          {r.status === 'active' ? (
            <Button
              type="link"
              danger
              size="small"
              icon={<StopOutlined />}
              disabled={r.id === currentUser?.id}
              onClick={() => setPendingAction({ user: r, kind: 'disable' })}
            >
              停用
            </Button>
          ) : (
            <Button
              type="link"
              size="small"
              icon={<CheckCircleOutlined />}
              onClick={() => setPendingAction({ user: r, kind: 'enable' })}
            >
              启用
            </Button>
          )}
          {r.platform_role === 'platform_admin' ? (
            <Button
              type="link"
              size="small"
              icon={<CrownOutlined />}
              onClick={() => setPendingAction({ user: r, kind: 'revoke_admin' })}
            >
              撤销平台管理员
            </Button>
          ) : (
            <Button
              type="link"
              size="small"
              icon={<CrownOutlined />}
              onClick={() => setPendingAction({ user: r, kind: 'grant_admin' })}
            >
              设为平台管理员
            </Button>
          )}
        </Space>
      ),
    },
  ];

  const getModalProps = () => {
    if (!pendingAction) return { title: '', description: '', confirmText: '确认' };
    const label = `${pendingAction.user.display_name} (${pendingAction.user.email})`;
    switch (pendingAction.kind) {
      case 'disable':
        return {
          title: '确认停用账号',
          description: `停用后「${label}」的所有会话将失效并无法登录平台。`,
          confirmText: '停用账号',
        };
      case 'enable':
        return {
          title: '确认恢复账号',
          description: `恢复后「${label}」可重新登录并访问其所属空间。`,
          confirmText: '启用账号',
        };
      case 'grant_admin':
        return {
          title: '授予平台管理员权限',
          description: `确定将「${label}」设为平台管理员吗？平台管理员可管理空间、用户、全局端点与平台审计。`,
          confirmText: '确认授权',
        };
      case 'revoke_admin':
        return {
          title: '撤销平台管理员权限',
          description: `确定撤销「${label}」的平台管理员权限吗？平台至少需保留一位管理员。`,
          confirmText: '确认撤销',
        };
    }
  };

  const modalProps = getModalProps();

  return (
    <div>
      <PageHeader
        title="全平台用户管理"
        subtitle="查看平台用户账号状态、所属工作空间，并可发起跨空间邀请或调整平台管理员权限。"
        extra={
          <Button
            type="primary"
            icon={<UserAddOutlined />}
            onClick={() => {
              inviteForm.setFieldsValue({ role: 'editor' });
              setInviteOpen(true);
            }}
          >
            邀请用户入驻空间
          </Button>
        }
      />

      <Card>
        <Space style={{ marginBottom: 16 }} wrap>
          <Input.Search
            allowClear
            placeholder="按姓名或邮箱搜索"
            style={{ width: 260 }}
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            onSearch={(val) => {
              setCursorStack([]);
              setSearchQ(val.trim());
            }}
          />
          <Select<AdminUser['status']>
            allowClear
            placeholder="按账号状态筛选"
            style={{ width: 160 }}
            value={statusFilter}
            options={[
              { value: 'active', label: '正常' },
              { value: 'disabled', label: '已停用' },
            ]}
            onChange={(val) => {
              setCursorStack([]);
              setStatusFilter(val);
            }}
          />
          <Button
            icon={<ReloadOutlined />}
            onClick={() => void usersQuery.refetch()}
            loading={usersQuery.isFetching}
          >
            刷新
          </Button>
        </Space>

        {usersQuery.isError ? (
          <ErrorState error={usersQuery.error} onRetry={() => void usersQuery.refetch()} />
        ) : (
          <>
            <Table<AdminUser>
              rowKey="id"
              loading={usersQuery.isLoading}
              dataSource={usersQuery.data?.items ?? []}
              columns={columns}
              pagination={false}
              locale={{ emptyText: <EmptyState description="暂无匹配用户" /> }}
            />
            <CursorPagination
              hasPrev={cursorStack.length > 0}
              hasNext={Boolean(usersQuery.data?.next_cursor)}
              pageSize={pageSize}
              total={usersQuery.data?.total}
              loading={usersQuery.isFetching}
              onPrev={() => setCursorStack((s) => s.slice(0, -1))}
              onNext={() => {
                const next = usersQuery.data?.next_cursor;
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
        open={inviteOpen}
        title="邀请用户加入指定工作空间"
        okText="生成邀请"
        cancelText="取消"
        confirmLoading={inviteMutation.isPending}
        onOk={async () => {
          const v = await inviteForm.validateFields();
          inviteMutation.mutate({
            email: v.email.trim(),
            space_id: v.space_id,
            role: v.role,
          });
        }}
        onCancel={() => setInviteOpen(false)}
        destroyOnHidden
      >
        <Form form={inviteForm} layout="vertical">
          <Form.Item
            name="email"
            label="受邀人邮箱"
            rules={[
              { required: true, message: '请输入受邀人邮箱' },
              { type: 'email', message: '邮箱格式无效' },
            ]}
          >
            <Input placeholder="user@company.example" />
          </Form.Item>
          <Form.Item
            name="space_id"
            label="目标工作空间"
            rules={[{ required: true, message: '请选择目标空间' }]}
          >
            <Select
              loading={spacesQuery.isLoading}
              placeholder="选择工作空间"
              options={(spacesQuery.data?.items ?? [])
                .filter((s) => s.status !== 'pending_owner')
                .map((s) => ({
                  value: s.id,
                  label: `${s.name} (${s.id})`,
                }))}
            />
          </Form.Item>
          <Form.Item
            name="role"
            label="分配空间角色"
            extra="活跃空间仅允许唯一 Owner，需调整 Owner 请由原 Owner 在空间内执行「转让所有权」"
            rules={[{ required: true }]}
          >
            <Select
              options={[
                { value: 'admin', label: '管理员 (Admin)' },
                { value: 'editor', label: '编辑者 (Editor)' },
                { value: 'viewer', label: '查看者 (Viewer)' },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <ConfirmDangerModal
        open={Boolean(pendingAction)}
        title={modalProps.title}
        description={modalProps.description}
        confirmText={modalProps.confirmText}
        loading={updateUserMutation.isPending}
        onConfirm={async () => {
          if (!pendingAction) return;
          const { user, kind } = pendingAction;
          if (kind === 'disable') {
            await updateUserMutation.mutateAsync({ id: user.id, body: { status: 'disabled' } });
          } else if (kind === 'enable') {
            await updateUserMutation.mutateAsync({ id: user.id, body: { status: 'active' } });
          } else if (kind === 'grant_admin') {
            await updateUserMutation.mutateAsync({
              id: user.id,
              body: { platform_role: 'platform_admin' },
            });
          } else {
            await updateUserMutation.mutateAsync({
              id: user.id,
              body: { platform_role: 'none' },
            });
          }
        }}
        onCancel={() => setPendingAction(null)}
      />

      <SecretRevealModal
        open={Boolean(revealItems)}
        title="一次性空间邀请链接"
        items={revealItems ?? []}
        onClose={() => setRevealItems(null)}
      />
    </div>
  );
}
