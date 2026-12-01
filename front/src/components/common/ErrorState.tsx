import { App as AntdApp, Button, Result, Space, Typography } from 'antd';
import { ApiError } from '@/api';
import { t } from '@/locales/zh-CN';

export interface ErrorStateProps {
  error: unknown;
  onRetry?: () => void;
}

export function ErrorState({ error, onRetry }: ErrorStateProps) {
  const { message } = AntdApp.useApp();
  const msg = error instanceof Error ? error.message : '请求失败，请稍后重试';
  const requestId = error instanceof ApiError ? error.requestId : undefined;

  return (
    <Result
      status="error"
      title="加载失败"
      subTitle={
        <Space direction="vertical" size={4}>
          <Typography.Text>{msg}</Typography.Text>
          {requestId && (
            <Typography.Text
              code
              copyable={{
                text: requestId,
                onCopy: () => message.success('已复制请求 ID'),
              }}
            >
              request_id: {requestId}
            </Typography.Text>
          )}
        </Space>
      }
      extra={
        onRetry && (
          <Button type="primary" onClick={onRetry}>
            {t.common.retry}
          </Button>
        )
      }
    />
  );
}
