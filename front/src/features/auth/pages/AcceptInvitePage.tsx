import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, App as AntdApp, Button, Card, Descriptions, Form, Input, Result, Space, Spin, Typography } from 'antd';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { api, ApiError, qk } from '@/api';
import { ErrorState, StatusTag, TimeText } from '@/components';
import { useSessionStore } from '@/stores/session';

export default function AcceptInvitePage() {
  const { token = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();
  const currentUser = useSessionStore((s) => s.user);
  const setSession = useSessionStore((s) => s.setSession);
  const clearSession = useSessionStore((s) => s.clearSession);

  const [submitting, setSubmitting] = useState(false);
  const [submitErr, setSubmitErr] = useState<string | null>(null);

  const invQuery = useQuery({
    queryKey: qk.invitation(token),
    queryFn: () => api.authApi.getInvitation(token),
    enabled: Boolean(token),
    retry: false,
  });

  const capsQuery = useQuery({
    queryKey: qk.capabilities,
    queryFn: () => api.systemApi.capabilities(),
    retry: false,
  });

  const accept = async (payload: { display_name?: string; password?: string }) => {
    setSubmitting(true);
    setSubmitErr(null);
    try {
      const me = await api.authApi.acceptInvitation(token, payload);
      queryClient.setQueryData(qk.me, me);
      setSession(me);
      message.success('已加入工作空间');
      const targetSpace = me.memberships[0]?.space.id;
      navigate(targetSpace ? `/s/${targetSpace}/overview` : '/workspace', { replace: true });
    } catch (err) {
      if (err instanceof ApiError) {
        setSubmitErr(err.message);
      } else {
        setSubmitErr('接受邀请失败');
      }
    } finally {
      setSubmitting(false);
    }
  };

  if (invQuery.isLoading) {
    return (
      <Card style={{ textAlign: 'center', padding: 32 }}>
        <Spin />
      </Card>
    );
  }

  if (invQuery.isError) {
    const err = invQuery.error;
    if (err instanceof ApiError && err.code === 'invitation_reissue_required') {
      return (
        <Card>
          <Result
            status="warning"
            title="需要重新发出邀请"
            subTitle={err.message}
            extra={
              <Link to="/login">
                <Button type="primary">前往登录</Button>
              </Link>
            }
          />
        </Card>
      );
    }
    if (err instanceof ApiError && (err.status === 404 || err.status === 410 || err.code === 'invitation_invalid')) {
      return (
        <Card>
          <Result
            status="warning"
            title="邀请链接无效或已过期"
            subTitle="该邀请链接无效、已被使用或已过期，请联系空间管理员重新发送。"
            extra={
              <Link to="/login">
                <Button type="primary">前往登录</Button>
              </Link>
            }
          />
        </Card>
      );
    }
    return (
      <Card>
        <ErrorState error={err} onRetry={() => void invQuery.refetch()} />
      </Card>
    );
  }

  const inv = invQuery.data!;
  const policy = capsQuery.data?.password_policy ?? { min_length: 10, require_classes: 3 };

  const validatePassword = (_: unknown, val: string | undefined) => {
    if (!val) return Promise.reject(new Error('请输入密码'));
    if (val.length < policy.min_length) {
      return Promise.reject(new Error(`密码长度至少 ${policy.min_length} 位`));
    }
    let classes = 0;
    if (/[a-z]/.test(val)) classes += 1;
    if (/[A-Z]/.test(val)) classes += 1;
    if (/[0-9]/.test(val)) classes += 1;
    if (/[^a-zA-Z0-9]/.test(val)) classes += 1;
    if (classes < policy.require_classes) {
      return Promise.reject(new Error(`需包含大写/小写/数字/符号中的至少 ${policy.require_classes} 类`));
    }
    return Promise.resolve();
  };

  return (
    <Card title="加入工作空间邀请">
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Descriptions size="small" column={1} bordered>
          <Descriptions.Item label="受邀邮箱">{inv.email}</Descriptions.Item>
          <Descriptions.Item label="工作空间">{inv.space_name}</Descriptions.Item>
          <Descriptions.Item label="授予角色">
            <StatusTag kind="role" value={inv.role} />
          </Descriptions.Item>
          <Descriptions.Item label="邀请人">{inv.inviter_name}</Descriptions.Item>
          <Descriptions.Item label="有效期">
            <TimeText value={inv.expires_at} />
          </Descriptions.Item>
        </Descriptions>

        {submitErr && <Alert type="error" showIcon title={submitErr} />}

        {inv.account_exists ? (
          currentUser ? (
            currentUser.email.toLowerCase() === inv.email.toLowerCase() ? (
              <Button type="primary" block loading={submitting} onClick={() => void accept({})}>
                确认以 {currentUser.email} 加入该空间
              </Button>
            ) : (
              <Space direction="vertical" size={10} style={{ width: '100%' }}>
                <Alert
                  type="warning"
                  showIcon
                  title={`当前已登录 ${currentUser.email}，与受邀邮箱不一致`}
                />
                <Button
                  block
                  onClick={async () => {
                    await api.authApi.logout().catch(() => undefined);
                    clearSession();
                    navigate(`/login?redirect=${encodeURIComponent(`/invite/${token}`)}`);
                  }}
                >
                  退出当前账号并用受邀邮箱登录
                </Button>
              </Space>
            )
          ) : (
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              <Typography.Text type="secondary">该邮箱已有账号，请先登录后接受邀请。</Typography.Text>
              <Link to={`/login?redirect=${encodeURIComponent(`/invite/${token}`)}`}>
                <Button type="primary" block>
                  去登录并接受邀请
                </Button>
              </Link>
            </Space>
          )
        ) : (
          <Form
            layout="vertical"
            onFinish={(vals: { display_name: string; password: string }) =>
              void accept({ display_name: vals.display_name, password: vals.password })
            }
          >
            <Form.Item
              name="display_name"
              label="显示名称"
              rules={[
                { required: true, message: '请输入显示名称' },
                { min: 2, max: 40, message: '长度为 2 到 40 个字符' },
              ]}
            >
              <Input placeholder="例如：张三" />
            </Form.Item>
            <Form.Item
              name="password"
              label="设置登录密码"
              extra={`至少 ${policy.min_length} 位，包含大写/小写/数字/符号中的 ${policy.require_classes} 类`}
              rules={[{ validator: validatePassword }]}
            >
              <Input.Password placeholder="设置密码" />
            </Form.Item>
            <Form.Item
              name="confirm"
              label="确认密码"
              dependencies={['password']}
              rules={[
                { required: true, message: '请再次输入密码' },
                ({ getFieldValue }) => ({
                  validator(_, val) {
                    if (!val || getFieldValue('password') === val) return Promise.resolve();
                    return Promise.reject(new Error('两次输入的密码不一致'));
                  },
                }),
              ]}
            >
              <Input.Password placeholder="再次输入密码" />
            </Form.Item>
            <Button type="primary" htmlType="submit" block loading={submitting}>
              创建账号并加入空间
            </Button>
          </Form>
        )}
      </Space>
    </Card>
  );
}
