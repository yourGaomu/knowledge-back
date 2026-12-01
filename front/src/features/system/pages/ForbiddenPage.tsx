import { Button, Result } from 'antd';
import { useNavigate } from 'react-router';

export default function ForbiddenPage() {
  const navigate = useNavigate();
  return (
    <Result
      status="403"
      title="403"
      subTitle="您没有访问该空间或执行此操作的权限。"
      extra={
        <Button type="primary" onClick={() => navigate('/workspace')}>
          返回默认空间
        </Button>
      }
    />
  );
}
