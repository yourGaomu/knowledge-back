import { Alert, Button, Card, Form, Input, Result, Space } from 'antd';
import { useState } from 'react';
import { Link, useSearchParams } from 'react-router';
import { api, ApiError } from '@/api';

export default function ResetPasswordPage() {
  const [searchParams] = useSearchParams();
  const token = searchParams.get('token') ?? '';
  const [done, setDone] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errMsg, setErrMsg] = useState<string | null>(null);

  if (!token) {
    return (
      <Card>
        <Result
          status="error"
          title="缺少重置令牌"
          subTitle="请通过重置邮件中的完整链接访问。"
          extra={
            <Link to="/forgot-password">
              <Button type="primary">重新申请</Button>
            </Link>
          }
        />
      </Card>
    );
  }

  if (done) {
    return (
      <Card>
        <Result
          status="success"
          title="密码已重置"
          extra={
            <Link to="/login">
              <Button type="primary">去登录</Button>
            </Link>
          }
        />
      </Card>
    );
  }

  const onFinish = async (vals: { password: string }) => {
    setSubmitting(true);
    setErrMsg(null);
    try {
      await api.authApi.resetPassword({ token, password: vals.password });
      setDone(true);
    } catch (err) {
      setErrMsg(err instanceof ApiError ? err.message : '重置失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Card title="设置新密码">
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        {errMsg && <Alert type="error" showIcon title={errMsg} />}
        <Form layout="vertical" onFinish={(v: { password: string }) => void onFinish(v)}>
          <Form.Item
            name="password"
            label="新密码"
            rules={[
              { required: true, message: '请输入新密码' },
              { min: 10, message: '至少 10 位字符' },
            ]}
          >
            <Input.Password placeholder="输入新密码" />
          </Form.Item>
          <Form.Item
            name="confirm"
            label="确认新密码"
            dependencies={['password']}
            rules={[
              { required: true, message: '请再次输入新密码' },
              ({ getFieldValue }) => ({
                validator(_, val) {
                  if (!val || getFieldValue('password') === val) return Promise.resolve();
                  return Promise.reject(new Error('两次输入不一致'));
                },
              }),
            ]}
          >
            <Input.Password placeholder="再次输入新密码" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={submitting}>
            确认重置
          </Button>
        </Form>
      </Space>
    </Card>
  );
}
