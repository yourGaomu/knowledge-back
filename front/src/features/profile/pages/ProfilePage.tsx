import { PlusOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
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
} from 'antd';
import { useState } from 'react';
import { api, ApiError, apiMode, qk } from '@/api';
import type { ApiToken, ApiTokenSecret } from '@/api/types';
import {
  ConfirmDangerModal,
  PageHeader,
  SecretRevealModal,
  StatusTag,
  TimeText,
} from '@/components';
import { useUrlState } from '@/hooks/useUrlState';
import { useSessionStore } from '@/stores/session';

export default function ProfilePage() {
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const user = useSessionStore((s) => s.user);
  const memberships = useSessionStore((s) => s.memberships);
  const isReal = apiMode === 'real';

  const [tab, setTab] = useUrlState('tab', 'profile');
  const [createOpen, setCreateOpen] = useState(false);
  const [revealed, setRevealed] = useState<ApiTokenSecret | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<ApiToken | null>(null);
  const [pwdForm] = Form.useForm();

  const tokensQuery = useQuery({
    queryKey: qk.myApiTokens,
    queryFn: () => api.authApi.listApiTokens(),
    enabled: !isReal && tab === 'tokens',
  });

  const updateProfileMutation = useMutation({
    mutationFn: (vals: { display_name: string }) => api.authApi.updateProfile(vals),
    onSuccess: () => {
      message.success('个人资料已更新');
      void queryClient.invalidateQueries({ queryKey: qk.me });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '更新失败'),
  });

  const changePwdMutation = useMutation({
    mutationFn: (vals: { current_password: string; new_password: string }) =>
      api.authApi.changePassword(vals),
    onSuccess: () => {
      message.success('密码已修改');
      pwdForm.resetFields();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'invalid_credentials') {
        pwdForm.setFields([{ name: 'current_password', errors: ['当前密码不正确'] }]);
      } else {
        message.error(err instanceof Error ? err.message : '修改失败');
      }
    },
  });

  const createTokenMutation = useMutation({
    mutationFn: (vals: { name: string; expires_in_days: number | null }) =>
      api.authApi.createApiToken(vals),
    onSuccess: (res) => {
      setCreateOpen(false);
      setRevealed(res);
      void queryClient.invalidateQueries({ queryKey: qk.myApiTokens });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '创建失败'),
  });

  const revokeMutation = useMutation({
    mutationFn: (id: string) => api.authApi.revokeApiToken(id),
    onSuccess: () => {
      setRevokeTarget(null);
      message.success('令牌已吊销');
      void queryClient.invalidateQueries({ queryKey: qk.myApiTokens });
    },
  });

  if (isReal) {
    return (
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <PageHeader
          title="个人中心"
          subtitle="查看当前账号信息与所属工作空间权限概览。"
        />
        <Card>
          <Space direction="vertical" size={16} style={{ width: '100%' }}>
            <Descriptions bordered size="small" column={2}>
              <Descriptions.Item label="显示名称">{user?.display_name || '-'}</Descriptions.Item>
              <Descriptions.Item label="工作邮箱">{user?.email || '-'}</Descriptions.Item>
              <Descriptions.Item label="平台角色">
                {user?.platform_role === 'platform_admin' ? (
                  <Tag color="geekblue">平台管理员</Tag>
                ) : (
                  '普通用户'
                )}
              </Descriptions.Item>
              <Descriptions.Item label="账号状态">
                <Tag color={user?.status === 'active' ? 'success' : 'default'}>
                  {user?.status === 'active' ? '正常' : (user?.status ?? '-')}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label="所属空间" span={2}>
                {memberships.length > 0 ? (
                  <Space wrap>
                    {memberships.map((m) => (
                      <Tag key={m.space.id} color="blue">
                        {m.space.name}（{m.role}）
                      </Tag>
                    ))}
                  </Space>
                ) : (
                  '暂未加入任何工作空间'
                )}
              </Descriptions.Item>
            </Descriptions>
            <Alert
              type="info"
              showIcon
              title="当前版本暂未开放个人资料编辑、在线改密及个人管理 API Token 管理接口。"
            />
          </Space>
        </Card>
      </Space>
    );
  }

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <PageHeader
        title={tab === 'tokens' ? '我的 API Token' : '个人中心'}
        subtitle={
          tab === 'tokens'
            ? '管理用于脚本与 CI 自动化调用管理端 REST API 的个人接口令牌（只读知识检索请使用 MCP 令牌）。'
            : '查看账号信息、所属工作空间，更新显示名称或修改登录密码。'
        }
      />

      <Card>
        <Tabs
          activeKey={tab}
          onChange={setTab}
          items={[
            {
              key: 'profile',
              label: '个人资料',
              children: (
                <Space direction="vertical" size={20} style={{ width: '100%' }}>
                  <Descriptions bordered size="small" column={2}>
                    <Descriptions.Item label="工作邮箱">{user?.email}</Descriptions.Item>
                    <Descriptions.Item label="平台角色">
                      {user?.platform_role === 'platform_admin' ? (
                        <Tag color="geekblue">平台管理员</Tag>
                      ) : (
                        '普通用户'
                      )}
                    </Descriptions.Item>
                    <Descriptions.Item label="所属空间" span={2}>
                      <Space wrap>
                        {memberships.map((m) => (
                          <Tag key={m.space.id} color="blue">
                            {m.space.name}（{m.role}）
                          </Tag>
                        ))}
                      </Space>
                    </Descriptions.Item>
                  </Descriptions>

                  <Form
                    layout="vertical"
                    style={{ maxWidth: 400 }}
                    initialValues={{ display_name: user?.display_name }}
                    onFinish={(v: { display_name: string }) => updateProfileMutation.mutate(v)}
                  >
                    <Form.Item
                      name="display_name"
                      label="显示名称"
                      rules={[{ required: true, message: '请输入显示名称' }]}
                    >
                      <Input />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" loading={updateProfileMutation.isPending}>
                      保存资料
                    </Button>
                  </Form>
                </Space>
              ),
            },
            {
              key: 'password',
              label: '修改密码',
              children: (
                <Form
                  form={pwdForm}
                  layout="vertical"
                  style={{ maxWidth: 400 }}
                  onFinish={(v: { current_password: string; new_password: string }) =>
                    changePwdMutation.mutate(v)
                  }
                >
                  <Form.Item
                    name="current_password"
                    label="当前密码"
                    rules={[{ required: true, message: '请输入当前密码' }]}
                  >
                    <Input.Password />
                  </Form.Item>
                  <Form.Item
                    name="new_password"
                    label="新密码"
                    rules={[
                      { required: true, message: '请输入新密码' },
                      { min: 10, message: '至少 10 位字符' },
                    ]}
                  >
                    <Input.Password />
                  </Form.Item>
                  <Form.Item
                    name="confirm"
                    label="确认新密码"
                    dependencies={['new_password']}
                    rules={[
                      { required: true, message: '请再次输入新密码' },
                      ({ getFieldValue }) => ({
                        validator(_, val) {
                          if (!val || getFieldValue('new_password') === val) return Promise.resolve();
                          return Promise.reject(new Error('两次输入不一致'));
                        },
                      }),
                    ]}
                  >
                    <Input.Password />
                  </Form.Item>
                  <Button type="primary" htmlType="submit" loading={changePwdMutation.isPending}>
                    修改密码
                  </Button>
                </Form>
              ),
            },
            {
              key: 'tokens',
              label: '个人管理 API Token',
              children: (
                <Space direction="vertical" size={14} style={{ width: '100%' }}>
                  <Alert
                    type="info"
                    showIcon
                    title="个人管理 API Token 仅供脚本调用管理 REST API 使用，不能用于客户端 MCP 知识检索（MCP 请前往对应空间的「MCP 访问」页配置）。"
                  />
                  <div>
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>
                      新建管理令牌
                    </Button>
                  </div>
                  <Table<ApiToken>
                    rowKey="id"
                    size="middle"
                    loading={tokensQuery.isLoading}
                    dataSource={tokensQuery.data ?? []}
                    pagination={false}
                    columns={[
                      { title: '名称', dataIndex: 'name' },
                      {
                        title: '前缀',
                        dataIndex: 'prefix',
                        render: (p: string) => <span className="mk-mono">{p}****</span>,
                      },
                      {
                        title: '状态',
                        dataIndex: 'status',
                        render: (s: string) => <StatusTag kind="mcp" value={s} />,
                      },
                      {
                        title: '创建时间',
                        dataIndex: 'created_at',
                        render: (v: string) => <TimeText value={v} />,
                      },
                      {
                        title: '过期时间',
                        dataIndex: 'expires_at',
                        render: (v: string | null) => (v ? <TimeText value={v} /> : '永不过期'),
                      },
                      {
                        title: '最后使用',
                        dataIndex: 'last_used_at',
                        render: (v: string | null | undefined) => <TimeText value={v} />,
                      },
                      {
                        title: '操作',
                        render: (_, rec) =>
                          rec.status === 'active' ? (
                            <Button danger size="small" onClick={() => setRevokeTarget(rec)}>
                              吊销
                            </Button>
                          ) : null,
                      },
                    ]}
                  />
                </Space>
              ),
            },
          ]}
        />
      </Card>

      <Modal
        open={createOpen}
        title="新建个人管理 API Token"
        onCancel={() => setCreateOpen(false)}
        footer={null}
        destroyOnHidden
      >
        <Form
          layout="vertical"
          initialValues={{ expires_in_days: 90 }}
          onFinish={(v: { name: string; expires_in_days: number | null }) =>
            createTokenMutation.mutate(v)
          }
        >
          <Form.Item name="name" label="令牌名称" rules={[{ required: true, message: '请输入名称' }]}>
            <Input placeholder="例如：每日备份脚本" />
          </Form.Item>
          <Form.Item name="expires_in_days" label="有效期">
            <Select
              options={[
                { value: 30, label: '30 天' },
                { value: 90, label: '90 天' },
                { value: 365, label: '365 天' },
                { value: null, label: '永不过期' },
              ]}
            />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={createTokenMutation.isPending}>
            生成令牌
          </Button>
        </Form>
      </Modal>

      <SecretRevealModal
        open={Boolean(revealed)}
        title="管理 API Token 已创建"
        items={revealed ? [{ label: 'Bearer Token', value: revealed.secret }] : []}
        onClose={() => setRevealed(null)}
      />

      <ConfirmDangerModal
        open={Boolean(revokeTarget)}
        title="吊销管理 API Token"
        description={`吊销「${revokeTarget?.name ?? ''}」后，使用该令牌的脚本将立即失去访问权限。`}
        loading={revokeMutation.isPending}
        onConfirm={() => {
          if (revokeTarget) revokeMutation.mutate(revokeTarget.id);
        }}
        onCancel={() => setRevokeTarget(null)}
      />
    </Space>
  );
}
