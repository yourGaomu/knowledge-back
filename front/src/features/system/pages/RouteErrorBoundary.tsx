import { App as AntdApp, Button, Result, Space, Typography } from 'antd';
import { isRouteErrorResponse, useNavigate, useRouteError } from 'react-router';
import { ApiError } from '@/api';

export function RouteErrorBoundary() {
  const error = useRouteError();
  const navigate = useNavigate();
  const { message } = AntdApp.useApp();

  let title = '页面发生异常';
  let subtitle = '请尝试刷新页面或返回首页。';
  let requestId: string | undefined;

  if (error instanceof ApiError) {
    title = error.message;
    requestId = error.requestId;
  } else if (isRouteErrorResponse(error)) {
    title = `${error.status} ${error.statusText}`;
  } else if (error instanceof Error) {
    subtitle = error.message;
  }

  return (
    <Result
      status="error"
      title={title}
      subTitle={
        <Space direction="vertical" size={4}>
          <Typography.Text type="secondary">{subtitle}</Typography.Text>
          {requestId && (
            <Typography.Text
              copyable={{
                text: requestId,
                onCopy: () => message.success('已复制请求 ID'),
              }}
              code
            >
              request_id: {requestId}
            </Typography.Text>
          )}
        </Space>
      }
      extra={
        <Space>
          <Button onClick={() => window.location.reload()}>刷新重试</Button>
          <Button type="primary" onClick={() => navigate('/')}>
            返回首页
          </Button>
        </Space>
      }
    />
  );
}
