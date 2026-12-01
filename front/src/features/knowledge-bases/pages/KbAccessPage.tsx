import {
  ExclamationCircleOutlined,
  LockOutlined,
  ReloadOutlined,
  UnlockOutlined,
} from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Modal,
  Radio,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { ApiError, api, qk } from '@/api';
import type { KbAccessGrant, KbGrantUpdate, KbVisibility } from '@/api/types';
import { CursorPagination, EmptyState, ErrorState, StatusTag, TimeText } from '@/components';
import { useCurrentKbManagement } from '@/hooks/useCurrentKb';
import { useSessionStore } from '@/stores/session';

export default function KbAccessPage() {
  const { message } = AntdApp.useApp();
  const queryClient = useQueryClient();
  const { spaceId, kbId, data: kb } = useCurrentKbManagement();
  const currentUser = useSessionStore((s) => s.user);
  const [selfGrantTarget, setSelfGrantTarget] = useState<KbAccessGrant | null>(null);
  const [cursors, setCursors] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const accessQuery = useQuery({
    queryKey: qk.kbAccess(spaceId, kbId),
    queryFn: () => api.kbApi.listAccess(spaceId, kbId),
    enabled: Boolean(spaceId && kbId),
  });
  const memberParams = { cursor: cursors.at(-1), page_size: pageSize };
  const members = useQuery({
    queryKey: qk.members(spaceId, memberParams),
    queryFn: () => api.membersApi.list(spaceId, memberParams),
    enabled: Boolean(spaceId),
  });
  // 1. 成员分页与显式名单分开，未授权成员也能在名单页被选中。
  const grants = new Map(accessQuery.data?.map((grant) => [grant.user.id, grant]));
  const rows = (members.data?.items ?? []).map(({ user, role }) => ({
    ...grants.get(user.id),
    user,
    role,
    content_access: grants.get(user.id)?.content_access ?? false,
    download_original: grants.get(user.id)?.download_original ?? false,
  }));

  const invalidateAll = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: qk.kb(spaceId, kbId) }),
      queryClient.invalidateQueries({ queryKey: qk.kbAccess(spaceId, kbId) }),
      queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kbs'] }),
      queryClient.invalidateQueries({ queryKey: qk.spaceOverview(spaceId) }),
    ]);
  };

  const visibilityMutation = useMutation({
    mutationFn: (visibility: KbVisibility) => api.kbApi.update(spaceId, kbId, { visibility }),
    onSuccess: async (updated) => {
      message.success(
        updated.visibility === 'restricted'
          ? '已切换为受限知识库（仅显式授权成员可访问内容）'
          : '已切换为空间成员按角色可见',
      );
      await invalidateAll();
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '变更可见性失败');
    },
  });

  const grantMutation = useMutation({
    mutationFn: ({ userId, ...body }: KbGrantUpdate & { userId: string }) =>
      api.kbApi.upsertAccess(spaceId, kbId, userId, body),
    onSuccess: async () => {
      message.success('访问授权已更新');
      setSelfGrantTarget(null);
      await invalidateAll();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'self_grant_confirmation_required') {
        const selfRecord = rows.find((g) => g.user.id === currentUser?.id);
        if (selfRecord) setSelfGrantTarget(selfRecord);
        return;
      }
      message.error(err instanceof Error ? err.message : '更新授权失败');
    },
  });

  const visibility = kb?.visibility;

  const columns: ColumnsType<KbAccessGrant> = [
    {
      title: '空间成员',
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
      title: '空间角色',
      dataIndex: 'role',
      width: 120,
      render: (role: KbAccessGrant['role']) => <StatusTag kind="role" value={role} />,
    },
    {
      title: '知识库内容访问',
      key: 'content_access',
      width: 210,
      render: (_, record) => {
        if (visibility === 'space_members') {
          return <Tag color="success">空间成员按角色可读</Tag>;
        }
        const isSelf = record.user.id === currentUser?.id;
        return (
          <Space size={8}>
            <Switch
              aria-label={`${record.user.display_name}的内容访问授权`}
              checked={record.content_access}
              loading={grantMutation.isPending}
              checkedChildren="允许访问"
              unCheckedChildren="未授权"
              onChange={(checked) => {
                if (isSelf && checked && !record.content_access) {
                  setSelfGrantTarget(record);
                  return;
                }
                grantMutation.mutate({
                  userId: record.user.id,
                  content_access: checked,
                  download_original:
                    checked && record.role === 'viewer' && record.download_original,
                });
              }}
            />
            {isSelf && !record.content_access && <Tag color="warning">高敏自授</Tag>}
          </Space>
        );
      },
    },
    {
      title: '原件下载授权',
      key: 'download_original',
      width: 220,
      render: (_, record) => {
        if (visibility === 'restricted' && !record.content_access) {
          return <Typography.Text type="secondary">需先开通内容访问</Typography.Text>;
        }
        if (record.role !== 'viewer') {
          return <Tag color="blue">角色默认允许下载</Tag>;
        }
        return (
          <Space size={8}>
            <Switch
              aria-label={`${record.user.display_name}的原件下载授权`}
              checked={record.download_original}
              loading={grantMutation.isPending}
              checkedChildren="允许下载"
              unCheckedChildren="仅预览"
              onChange={(checked) => {
                grantMutation.mutate({
                  userId: record.user.id,
                  content_access: record.content_access,
                  download_original: checked,
                });
              }}
            />
          </Space>
        );
      },
    },
    {
      title: '最近授权记录',
      key: 'granted_by',
      width: 220,
      render: (_, record) =>
        record.granted_by && record.granted_at ? (
          <Space direction="vertical" size={0}>
            <Typography.Text style={{ fontSize: 12 }}>
              授权人：{record.granted_by.display_name}
            </Typography.Text>
            <TimeText value={record.granted_at} />
          </Space>
        ) : (
          <Typography.Text type="secondary">—</Typography.Text>
        ),
    },
  ];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card
        title={
          <Space size={8}>
            {visibility === 'restricted' ? <LockOutlined /> : <UnlockOutlined />}
            <span>知识库可见性策略</span>
          </Space>
        }
        extra={
          <Button
            icon={<ReloadOutlined />}
            onClick={() => void accessQuery.refetch()}
            loading={accessQuery.isFetching}
          >
            刷新
          </Button>
        }
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Radio.Group
            value={visibility}
            disabled={visibilityMutation.isPending}
            onChange={(e) => visibilityMutation.mutate(e.target.value as KbVisibility)}
          >
            <Space direction="vertical" size={10}>
              <Radio value="space_members">
                <strong>空间成员可见（space_members）</strong>
                <Typography.Text type="secondary" style={{ marginLeft: 8 }}>
                  当前空间内所有活跃成员均可按空间角色读写或检索；Viewer 默认仅可在线预览。
                </Typography.Text>
              </Radio>
              <Radio value="restricted">
                <strong>受限知识库（restricted）</strong>
                <Typography.Text type="secondary" style={{ marginLeft: 8 }}>
                  仅下方显式授权清单中的空间成员可读取文档、切片、检索、图谱及将其纳入个人 MCP
                  令牌。
                </Typography.Text>
              </Radio>
            </Space>
          </Radio.Group>

          <Alert
            type="info"
            showIcon
            title="权限基线说明"
            description="空间所有者（Owner）与管理员（Admin）虽可查看受限库的管理信息与成员清单，但在未被列入授权清单前不能读取该受限库的内容；若将自己加入授权清单，将强制记录一条高敏感审计事件（kb.access.self_grant）。"
          />
        </Space>
      </Card>

      <Card title="成员内容访问与原件下载授权清单">
        {accessQuery.isError ? (
          <ErrorState error={accessQuery.error} onRetry={() => void accessQuery.refetch()} />
        ) : members.isError ? (
          <ErrorState error={members.error} onRetry={() => void members.refetch()} />
        ) : (
          <>
            <Table<KbAccessGrant>
              rowKey={(r) => r.user.id}
              loading={accessQuery.isFetching || members.isFetching}
              dataSource={accessQuery.data ? rows : []}
              columns={columns}
              scroll={{ x: 820 }}
              pagination={false}
              locale={{ emptyText: <EmptyState description="当前空间暂无成员" /> }}
            />
            <CursorPagination
              hasPrev={cursors.length > 0}
              hasNext={Boolean(members.data?.next_cursor)}
              loading={members.isFetching}
              pageSize={pageSize}
              onPrev={() => setCursors((previous) => previous.slice(0, -1))}
              onNext={() => {
                const next = members.data?.next_cursor;
                if (next) setCursors((previous) => [...previous, next]);
              }}
              onPageSizeChange={(size) => {
                setPageSize(size);
                setCursors([]);
              }}
            />
          </>
        )}
      </Card>

      <Modal
        open={Boolean(selfGrantTarget)}
        title={
          <Space size={8}>
            <ExclamationCircleOutlined style={{ color: '#fa8c16' }} />
            <span>高敏感操作确认：自授受限知识库访问权限</span>
          </Space>
        }
        okText="确认自授访问（记录高敏审计）"
        okButtonProps={{ danger: true, loading: grantMutation.isPending }}
        cancelText="取消"
        onCancel={() => setSelfGrantTarget(null)}
        onOk={() => {
          if (!selfGrantTarget) return;
          grantMutation.mutate({
            userId: selfGrantTarget.user.id,
            content_access: true,
            download_original: false,
            confirm_self_grant: true,
          });
        }}
        destroyOnHidden
      >
        <Space direction="vertical" size={10}>
          <Typography.Paragraph style={{ marginBottom: 0 }}>
            您当前正在为自己（<strong>{selfGrantTarget?.user.display_name}</strong>
            ）开通受限知识库「
            <strong>{kb?.name ?? kbId}</strong>」的内容访问权限。
          </Typography.Paragraph>
          <Alert
            type="warning"
            showIcon
            title="安全审计提示"
            description="确认后将记录 kb.access.self_grant 高敏审计。"
          />
        </Space>
      </Modal>
    </Space>
  );
}
