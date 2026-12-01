import { Button, Result, Space } from 'antd';
import { useNavigate } from 'react-router';

export default function NotFoundPage() {
  const navigate = useNavigate();
  return (
    <Result
      status="404"
      title="404"
      subTitle="抱歉，您访问的页面不存在。"
      extra={
        <Space>
          <Button onClick={() => navigate('/')}>返回官网</Button>
          <Button type="primary" onClick={() => navigate('/workspace')}>
            进入工作台
          </Button>
        </Space>
      }
    />
  );
}
