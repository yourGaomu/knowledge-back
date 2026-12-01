import { Card, Empty, Tag, Typography } from 'antd';

export interface PlaceholderPageProps {
  pageId: string;
  taskId: string;
  title: string;
  description?: string;
}

export function PlaceholderPage({ pageId, taskId, title, description }: PlaceholderPageProps) {
  return (
    <Card>
      <Empty
        description={
          <div>
            <Typography.Title level={4} style={{ marginBottom: 8 }}>
              {title} <Tag color="blue">{pageId}</Tag>
            </Typography.Title>
            <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
              {description ?? `该页面规划于任务 ${taskId} 实施，路由与权限守卫已就绪。`}
            </Typography.Paragraph>
          </div>
        }
      />
    </Card>
  );
}
