import { Button, Result, Space } from 'antd';
import { useNavigate } from 'react-router';
import { api } from '@/api';
import { broadcastSessionLogout } from '@/app/providers';
import { useSessionStore } from '@/stores/session';

export default function NoSpacePage() {
  const navigate = useNavigate();
  const user = useSessionStore((s) => s.user);
  const clearSession = useSessionStore((s) => s.clearSession);

  const handleLogout = async () => {
    try {
      await api.authApi.logout();
    } finally {
      clearSession();
      broadcastSessionLogout();
      navigate('/login', { replace: true });
    }
  };

  return (
    <div style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
      <Result
        status="info"
        title="暂未加入任何工作空间"
        subTitle="请联系空间或平台管理员向您的邮箱发送空间邀请。"
        extra={
          <Space>
            {user?.platform_role === 'platform_admin' && (
              <Button type="primary" onClick={() => navigate('/admin/spaces')}>
                前往平台管理创建空间
              </Button>
            )}
            <Button onClick={() => void handleLogout()}>退出登录</Button>
          </Space>
        }
      />
    </div>
  );
}
