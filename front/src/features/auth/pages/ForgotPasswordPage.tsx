import { Alert, Button, Card, Form, Input, Result, Space } from 'antd';
import { useEffect, useState } from 'react';
import { Link } from 'react-router';
import { api, ApiError } from '@/api';
import { useCapabilities } from '@/hooks/useCapabilities';

export default function ForgotPasswordPage() {
  const { data: caps } = useCapabilities();
  const [submitted, setSubmitted] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [cooldown, setCooldown] = useState(0);
  const [errMsg, setErrMsg] = useState<string | null>(null);

  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = setTimeout(() => setCooldown((c) => Math.max(0, c - 1)), 1000);
    return () => clearTimeout(timer);
  }, [cooldown]);

  if (caps && !caps.features.password_reset) {
    return (
      <Card>
        <Result
          status="info"
          title="未开启自助找回密码"
          subTitle="当前实例未启用邮件找回功能，请联系平台管理员协助重置。"
          extra={
            <Link to="/login">
              <Button type="primary">返回登录</Button>
            </Link>
          }
        />
      </Card>
    );
  }

  const onFinish = async (vals: { email: string }) => {
    setSubmitting(true);
    setErrMsg(null);
    try {
      await api.authApi.forgotPassword(vals);
      setSubmitted(true);
      setCooldown(60);
    } catch (err) {
      setErrMsg(err instanceof ApiError ? err.message : '请求失败，请稍后重试');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Card title="找回密码">
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        {submitted && (
          <Alert
            type="success"
            showIcon
            title="如果该邮箱已登记账号，重置链接已发送至您的邮箱，请注意查收。"
          />
        )}
        {errMsg && <Alert type="error" showIcon title={errMsg} />}

        <Form layout="vertical" onFinish={(v: { email: string }) => void onFinish(v)}>
          <Form.Item
            name="email"
            label="工作邮箱"
            rules={[
              { required: true, message: '请输入工作邮箱' },
              { type: 'email', message: '邮箱格式不正确' },
            ]}
          >
            <Input placeholder="name@company.com" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={submitting} disabled={cooldown > 0}>
            {cooldown > 0 ? `重新发送（${cooldown}s）` : '发送重置邮件'}
          </Button>
        </Form>

        <Link to="/login">返回登录</Link>
      </Space>
    </Card>
  );
}
