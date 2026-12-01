import {
  CrownOutlined,
  DeleteOutlined,
  ReloadOutlined,
  SendOutlined,
  StopOutlined,
  UserAddOutlined,
} from '@ant-design/icons';
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Descriptions,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useMemo, useState } from 'react';
import { ApiError, api, qk } from '@/api';
import type { Invitation, InvitationCreateResult, Member, SpaceRole } from '@/api/types';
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
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { usePermission } from '@/hooks/usePermission';
import { useUrlState } from '@/hooks/useUrlState';
import { t } from '@/locales/zh-CN';
import { useSessionStore } from '@/stores/session';

const ALL_ROLES: Array<{ value: SpaceRole; label: string }> = [
  { value: 'owner', label: '所有者 (Owner)' },
  { value: 'admin', label: '管理员 (Admin)' },
  { value: 'editor', label: '编辑者 (Editor)' },
  { value: 'viewer', label: '查看者 (Viewer)' },
];

function parseEmails(raw: string): { valid: string[]; invalid: string[] } {
  const parts = raw
    .split(/[\s,;，；\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const emailRe = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  const valid: string[] = [];
  const invalid: string[] = [];
  for (const p of new Set(parts)) {
    if (emailRe.test(p)) valid.push(p);
    else invalid.push(p);
  }
  return { valid, invalid };
}

export default function MembersPage() {
  const { message, modal } = AntdApp.useApp();
  const queryClient = useQueryClient();
  const { spaceId, membership } = useCurrentSpace();
  const can = usePermission();
  const canWrite = can('member.manage');
  const currentUser = useSessionStore((s) => s.user);
  const { data: caps } = useCapabilities();

  const [tab, setTab] = useUrlState('tab', 'members');
  const [searchInput, setSearchInput] = useState('');
  const [searchQ, setSearchQ] = useState('');
  const [roleFilter, setRoleFilter] = useState<SpaceRole | undefined>();
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);
  const [invStatusFilter, setInvStatusFilter] = useState<Invitation['status'] | undefined>();

  const [inviteOpen, setInviteOpen] = useState(false);
  const [inviteForm] = Form.useForm<{ emailsText: string; role: SpaceRole }>();
  const [transferOpen, setTransferOpen] = useState(false);
  const [transferSearch, setTransferSearch] = useState('');
  const [transferForm] = Form.useForm<{ target_user_id: string }>();
  const [removingMember, setRemovingMember] = useState<Member | null>(null);
  const [revokingInvite, setRevokingInvite] = useState<Invitation | null>(null);
  const [revealItems, setRevealItems] = useState<
    Array<{ label: string; value: string; mono?: boolean }> | null
  >(null);

  const actorIsOwner = membership?.role === 'owner';
  // Owner 可邀请/调整 admin/editor/viewer；Admin 仅可邀请/调整 editor/viewer；活跃空间严格单 Owner
  const assignableRoles = useMemo(
    () =>
      actorIsOwner
        ? ALL_ROLES.filter((r) => r.value !== 'owner')
        : ALL_ROLES.filter((r) => r.value === 'editor' || r.value === 'viewer'),
    [actorIsOwner],
  );

  const currentCursor = cursorStack[cursorStack.length - 1];
  const memberParams = useMemo(
    () => ({
      cursor: currentCursor,
      page_size: pageSize,
      q: searchQ || undefined,
      role: roleFilter,
    }),
    [currentCursor, pageSize, roleFilter, searchQ],
  );

  const membersQuery = useQuery({
    queryKey: qk.members(spaceId, memberParams),
    queryFn: () => api.membersApi.list(spaceId, memberParams),
    enabled: Boolean(spaceId),
  });

  const invitationsQuery = useQuery({
    queryKey: qk.invitations(spaceId, { status: invStatusFilter, role: membership?.role }),
    queryFn: () => api.membersApi.listInvitations(spaceId, invStatusFilter),
    enabled: Boolean(spaceId) && canWrite && tab === 'invitations',
  });

  // 1. Use an independent member query so current table filters and cursors do not restrict eligible targets.
  const transferCandidates = useInfiniteQuery({
    queryKey: qk.members(spaceId, { purpose: 'ownership-transfer', q: transferSearch }),
    queryFn: ({ pageParam }) => api.membersApi.list(spaceId, { q: transferSearch, cursor: pageParam }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next_cursor ?? undefined,
    enabled: transferOpen && actorIsOwner,
  });

  const roleMutation = useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: SpaceRole }) =>
      api.membersApi.updateRole(spaceId, userId, role),
    onSuccess: async () => {
      message.success('成员角色已更新');
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'members'] });
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'owner_transfer_required') {
        message.error(t.members.ownerTransferRequired);
        return;
      }
      message.error(err instanceof Error ? err.message : '更新角色失败');
    },
  });

  const removeMutation = useMutation({
    mutationFn: (userId: string) => api.membersApi.remove(spaceId, userId),
    onSuccess: async () => {
      message.success('已移除成员');
      setRemovingMember(null);
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'members'] });
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'owner_transfer_required') {
        message.error(t.members.ownerTransferRequired);
        return;
      }
      message.error(err instanceof Error ? err.message : '移除成员失败');
    },
  });

  const createInvitesMutation = useMutation({
    mutationFn: (body: { emails: string[]; role: SpaceRole }) =>
      api.membersApi.createInvitations(spaceId, body),
    onSuccess: async (res) => {
      setInviteOpen(false);
      inviteForm.resetFields();
      setTab('invitations');
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
      handleInviteResults(res.results);
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '发送邀请失败');
    },
  });

  const resendMutation = useMutation({
    mutationFn: (id: string) => api.membersApi.resendInvitation(spaceId, id),
    onSuccess: async (res) => {
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
      if (res.invite_url) {
        setRevealItems([
          { label: `邀请对象 (${res.email})`, value: res.email },
          { label: '一次性接受链接', value: res.invite_url, mono: true },
        ]);
      } else {
        message.success('已重发邀请');
      }
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '重发失败');
    },
  });

  const revokeMutation = useMutation({
    mutationFn: (id: string) => api.membersApi.revokeInvitation(spaceId, id),
    onSuccess: async () => {
      message.success('已吊销邀请');
      setRevokingInvite(null);
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '吊销失败');
    },
  });

  const transferMutation = useMutation({
    mutationFn: (targetUserId: string) => api.membersApi.transferOwnership(spaceId, targetUserId),
    onSuccess: async () => {
      setTransferOpen(false);
      transferForm.resetFields();
      message.success('空间所有权已转让，您当前角色已自动变更为空间管理员 (Admin)');
      try {
        const freshMe = await api.authApi.me();
        queryClient.setQueryData(qk.me, freshMe);
        useSessionStore.getState().setSession(freshMe);
      } catch {
        await queryClient.invalidateQueries({ queryKey: qk.me });
      }
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'members'] });
      await queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'invitations'] });
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '转让所有权失败');
    },
  });

  const handleInviteResults = (results: InvitationCreateResult[]) => {
    const failed = results.filter((r) => !r.ok);
    const urls = results
      .filter((r): r is InvitationCreateResult & { invite_url: string } =>
        Boolean(r.ok && r.invite_url),
      )
      .map((r) => ({
        label: `邀请链接 · ${r.email}`,
        value: r.invite_url,
        mono: true,
      }));

    if (failed.length > 0) {
      modal.warning({
        title: `共 ${results.length} 条，其中 ${failed.length} 条未创建`,
        content: (
          <Descriptions size="small" column={1} bordered>
            {failed.map((f) => (
              <Descriptions.Item key={f.email} label={f.email}>
                {f.error?.message ?? '创建失败'}
              </Descriptions.Item>
            ))}
          </Descriptions>
        ),
      });
    } else {
      message.success(`已创建 ${results.length} 份邀请`);
    }

    if (urls.length > 0) {
      setRevealItems(urls);
    }
  };

  const canModifyTarget = (target: Member): boolean => {
    if (!canWrite) return false;
    if (target.role === 'owner') return false;
    if (!actorIsOwner && target.role === 'admin') return false;
    return true;
  };

  const canManageInvite = (inv: Invitation): boolean => {
    if (!canWrite) return false;
    if (inv.role === 'owner') return false;
    if (!actorIsOwner && inv.role === 'admin') return false;
    return true;
  };

  const memberColumns: ColumnsType<Member> = [
    {
      title: '成员',
      key: 'user',
      render: (_, record) => (
        <Space size={6} wrap>
          <Typography.Text strong>{record.user.display_name}</Typography.Text>
          <Typography.Text type="secondary">{record.user.email}</Typography.Text>
          {record.user.id === currentUser?.id && <Tag color="blue">我</Tag>}
        </Space>
      ),
    },
    {
      title: '角色',
      dataIndex: 'role',
      width: 190,
      render: (role: SpaceRole, record) => {
        const editable = canModifyTarget(record);
        if (!editable) {
          return <StatusTag kind="role" value={role} />;
        }
        return (
          <Select
            aria-label={`调整 ${record.user.display_name} 的角色`}
            size="small"
            style={{ width: 165 }}
            value={role}
            loading={roleMutation.isPending}
            options={assignableRoles}
            onChange={(nextRole) => {
              if (nextRole !== role) {
                roleMutation.mutate({ userId: record.user.id, role: nextRole });
              }
            }}
          />
        );
      },
    },
    {
      title: '加入时间',
      dataIndex: 'joined_at',
      width: 170,
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '最近活跃',
      dataIndex: 'last_active_at',
      width: 170,
      render: (v: string | null | undefined) => <TimeText value={v} />,
    },
    {
      title: '操作',
      key: 'actions',
      width: 100,
      render: (_, record) => {
        const removable = canModifyTarget(record) && record.user.id !== currentUser?.id;
        return (
          <Button
            type="link"
            danger
            size="small"
            icon={<DeleteOutlined />}
            disabled={!removable}
            onClick={() => setRemovingMember(record)}
          >
            移除
          </Button>
        );
      },
    },
  ];

  const invitationColumns: ColumnsType<Invitation> = [
    {
      title: '受邀邮箱',
      dataIndex: 'email',
      render: (email: string) => <Typography.Text copyable>{email}</Typography.Text>,
    },
    {
      title: '分配角色',
      dataIndex: 'role',
      width: 120,
      render: (role: SpaceRole) => <StatusTag kind="role" value={role} />,
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 110,
      render: (st: Invitation['status']) => <StatusTag kind="invitation" value={st} />,
    },
    {
      title: '邀请人',
      dataIndex: ['invited_by', 'display_name'],
      width: 140,
    },
    {
      title: '有效期至',
      dataIndex: 'expires_at',
      width: 170,
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '操作',
      key: 'actions',
      width: 150,
      render: (_, record) => (
        <Space size={4}>
          <Button
            type="link"
            size="small"
            icon={<SendOutlined />}
            disabled={!canManageInvite(record) || (record.status !== 'pending' && record.status !== 'expired')}
            loading={resendMutation.isPending}
            onClick={() => resendMutation.mutate(record.id)}
          >
            重发
          </Button>
          <Button
            type="link"
            danger
            size="small"
            icon={<StopOutlined />}
            disabled={!canManageInvite(record) || record.status !== 'pending'}
            onClick={() => setRevokingInvite(record)}
          >
            吊销
          </Button>
        </Space>
      ),
    },
  ];

  const submitInvite = async () => {
    const values = await inviteForm.validateFields();
    const { valid, invalid } = parseEmails(values.emailsText);
    if (invalid.length > 0) {
      message.error(`以下邮箱格式无效：${invalid.join(', ')}`);
      return;
    }
    if (valid.length === 0) {
      message.error('请至少输入一个有效邮箱');
      return;
    }
    if (valid.length > 50) {
      message.error(t.members.invitationBatchLimit);
      return;
    }
    createInvitesMutation.mutate({ emails: valid, role: values.role });
  };

  return (
    <div>
      <PageHeader
        title="成员与邀请"
        subtitle="每个活跃空间严格保持唯一 Owner；Owner 可管理 Admin/Editor/Viewer 并转让所有权；Admin 仅可邀请与管理 Editor/Viewer。"
        extra={
          <Space wrap>
            {actorIsOwner && (
              <Button
                icon={<CrownOutlined />}
                onClick={() => {
                  transferForm.resetFields();
                  setTransferSearch('');
                  setTransferOpen(true);
                }}
              >
                转让所有权
              </Button>
            )}
            {canWrite && (
              <Button
                type="primary"
                icon={<UserAddOutlined />}
                onClick={() => {
                  inviteForm.setFieldsValue({ emailsText: '', role: 'editor' });
                  setInviteOpen(true);
                }}
              >
                邀请成员
              </Button>
            )}
          </Space>
        }
      />

      {!caps?.features.invite_email && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          title="未配置系统外发邮件服务"
          description="创建或重发邀请后，系统会弹出一次性接受链接，请手动复制并发给受邀人。"
        />
      )}

      <Card styles={{ body: { paddingTop: 8 } }}>
        <Tabs
          activeKey={canWrite ? tab : 'members'}
          onChange={setTab}
          items={[
            {
              key: 'members',
              label: `成员列表${membersQuery.data?.total !== undefined ? ` (${membersQuery.data.total})` : ''}`,
              children: (
                <div>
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
                    <Select<SpaceRole>
                      allowClear
                      placeholder="按角色筛选"
                      style={{ width: 170 }}
                      value={roleFilter}
                      options={ALL_ROLES}
                      onChange={(val) => {
                        setCursorStack([]);
                        setRoleFilter(val);
                      }}
                    />
                    <Button
                      icon={<ReloadOutlined />}
                      onClick={() => void membersQuery.refetch()}
                      loading={membersQuery.isFetching}
                    >
                      刷新
                    </Button>
                  </Space>

                  {membersQuery.isError ? (
                    <ErrorState
                      error={membersQuery.error}
                      onRetry={() => void membersQuery.refetch()}
                    />
                  ) : (
                    <>
                      <Table<Member>
                        rowKey={(r) => r.user.id}
                        loading={membersQuery.isLoading}
                        dataSource={membersQuery.data?.items ?? []}
                        columns={memberColumns}
                        pagination={false}
                        locale={{ emptyText: <EmptyState description="暂无符合条件的成员" /> }}
                      />
                      <CursorPagination
                        hasPrev={cursorStack.length > 0}
                        hasNext={Boolean(membersQuery.data?.next_cursor)}
                        pageSize={pageSize}
                        total={membersQuery.data?.total}
                        loading={membersQuery.isFetching}
                        onPrev={() => setCursorStack((s) => s.slice(0, -1))}
                        onNext={() => {
                          const next = membersQuery.data?.next_cursor;
                          if (next) setCursorStack((s) => [...s, next]);
                        }}
                        onPageSizeChange={(size) => {
                          setCursorStack([]);
                          setPageSize(size);
                        }}
                      />
                    </>
                  )}
                </div>
              ),
            },
            {
              key: 'invitations',
              label: '邀请记录',
              disabled: !canWrite,
              children: (
                <div>
                  <Space style={{ marginBottom: 16 }} wrap>
                    <Select<Invitation['status']>
                      allowClear
                      placeholder="按状态筛选"
                      style={{ width: 160 }}
                      value={invStatusFilter}
                      options={[
                        { value: 'pending', label: '待接受' },
                        { value: 'accepted', label: '已接受' },
                        { value: 'revoked', label: '已吊销' },
                        { value: 'expired', label: '已过期' },
                      ]}
                      onChange={setInvStatusFilter}
                    />
                    <Button
                      icon={<ReloadOutlined />}
                      onClick={() => void invitationsQuery.refetch()}
                      loading={invitationsQuery.isFetching}
                    >
                      刷新
                    </Button>
                  </Space>

                  {invitationsQuery.isError ? (
                    <ErrorState
                      error={invitationsQuery.error}
                      onRetry={() => void invitationsQuery.refetch()}
                    />
                  ) : (
                    <Table<Invitation>
                      rowKey="id"
                      loading={invitationsQuery.isLoading}
                      dataSource={invitationsQuery.data ?? []}
                      columns={invitationColumns}
                      pagination={{ pageSize: 20, hideOnSinglePage: true }}
                      locale={{ emptyText: <EmptyState description="暂无邀请记录" /> }}
                    />
                  )}
                </div>
              ),
            },
          ]}
        />
      </Card>

      <Modal
        open={inviteOpen}
        title="邀请成员加入工作空间"
        okText="生成并发送邀请"
        cancelText="取消"
        confirmLoading={createInvitesMutation.isPending}
        onOk={() => void submitInvite()}
        onCancel={() => setInviteOpen(false)}
        destroyOnHidden
      >
        <Form form={inviteForm} layout="vertical">
          <Form.Item
            name="emailsText"
            label="受邀人邮箱（可一次输入多个，换行或逗号分隔）"
            rules={[{ required: true, message: '请输入至少一个邮箱' }]}
          >
            <Input.TextArea
              rows={4}
              placeholder={'alice@company.example\nbob@company.example'}
            />
          </Form.Item>
          <Form.Item
            name="role"
            label="空间角色"
            rules={[{ required: true, message: '请选择角色' }]}
          >
            <Select options={assignableRoles} />
          </Form.Item>
        </Form>
      </Modal>

      <ConfirmDangerModal
        open={Boolean(removingMember)}
        title="确认移除成员"
        description={
          removingMember
            ? t.members.removeDescription(removingMember.user.display_name, removingMember.user.email)
            : ''
        }
        confirmText="移除成员"
        loading={removeMutation.isPending}
        onConfirm={async () => {
          if (removingMember) await removeMutation.mutateAsync(removingMember.user.id);
        }}
        onCancel={() => setRemovingMember(null)}
      />

      <Modal
        open={transferOpen}
        title="转让空间所有权"
        okText="确认转让所有权"
        okButtonProps={{ danger: true }}
        cancelText="取消"
        confirmLoading={transferMutation.isPending}
        onOk={async () => {
          const vals = await transferForm.validateFields();
          transferMutation.mutate(vals.target_user_id);
        }}
        onCancel={() => setTransferOpen(false)}
        destroyOnHidden
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Alert
            type="warning"
            showIcon
            title="原子转让说明"
            description="转让后，目标成员将成为当前空间唯一的所有者（Owner），您本人将自动降级为空间管理员（Admin），并写入空间审计日志。"
          />
          <Form form={transferForm} layout="vertical">
            <Form.Item
              name="target_user_id"
              label="选择接收所有权的空间成员"
              rules={[{ required: true, message: '请选择目标成员' }]}
            >
              <Select
                placeholder={t.members.transferTargetPlaceholder}
                loading={transferCandidates.isFetching}
                notFoundContent={transferCandidates.isError ? t.members.transferSearchFailed : undefined}
                showSearch={{ onSearch: setTransferSearch, filterOption: false }}
                onPopupScroll={({ currentTarget }) => {
                  if (transferCandidates.hasNextPage && !transferCandidates.isFetching &&
                    currentTarget.scrollHeight - currentTarget.scrollTop - currentTarget.clientHeight < 24) {
                    void transferCandidates.fetchNextPage();
                  }
                }}
                options={(transferCandidates.data?.pages.flatMap((page) => page.items) ?? [])
                  .filter((m) => m.user.id !== currentUser?.id)
                  .map((m) => ({
                    value: m.user.id,
                    label: `${m.user.display_name} (${m.user.email}) · 当前角色 ${m.role}`,
                  }))}
              />
            </Form.Item>
          </Form>
        </Space>
      </Modal>

      <ConfirmDangerModal
        open={Boolean(revokingInvite)}
        title="确认吊销邀请"
        description={
          revokingInvite
            ? `吊销后，发给「${revokingInvite.email}」的邀请链接将立即失效。`
            : ''
        }
        confirmText="吊销邀请"
        loading={revokeMutation.isPending}
        onConfirm={async () => {
          if (revokingInvite) await revokeMutation.mutateAsync(revokingInvite.id);
        }}
        onCancel={() => setRevokingInvite(null)}
      />

      <SecretRevealModal
        open={Boolean(revealItems)}
        title="一次性邀请链接"
        warning="邀请链接仅包含一次性令牌，请立即复制并发送给受邀人，关闭后将不再显示完整链接。"
        items={revealItems ?? []}
        onClose={() => setRevealItems(null)}
      />
    </div>
  );
}
