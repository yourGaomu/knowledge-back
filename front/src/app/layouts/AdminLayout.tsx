import {
  ApiOutlined,
  AuditOutlined,
  CloudServerOutlined,
  GlobalOutlined,
  HeartOutlined,
  HomeOutlined,
  SettingOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { Breadcrumb, Button, Layout, Menu, Space } from 'antd';
import type { MenuProps } from 'antd';
import { Link, Outlet, useLocation, useNavigate } from 'react-router';
import { BrandMark } from '@/components/brand/BrandMark';
import { t } from '@/locales/zh-CN';

const { Header, Sider, Content } = Layout;

const ADMIN_ROUTE_LABELS: Record<string, string> = {
  '/admin/spaces': t.nav.adminSpaces,
  '/admin/users': t.nav.adminUsers,
  '/admin/endpoints': t.nav.adminEndpoints,
  '/admin/runtime-config': t.nav.adminRuntimeConfig,
  '/admin/health': t.nav.adminHealth,
  '/admin/audit': t.nav.adminAudit,
};

export function AdminLayout() {
  const navigate = useNavigate();
  const location = useLocation();

  const items: MenuProps['items'] = [
    { key: '/admin/spaces', icon: <CloudServerOutlined />, label: t.nav.adminSpaces },
    { key: '/admin/users', icon: <UserOutlined />, label: t.nav.adminUsers },
    { key: '/admin/endpoints', icon: <ApiOutlined />, label: t.nav.adminEndpoints },
    { key: '/admin/runtime-config', icon: <SettingOutlined />, label: t.nav.adminRuntimeConfig },
    { key: '/admin/health', icon: <HeartOutlined />, label: t.nav.adminHealth },
    { key: '/admin/audit', icon: <AuditOutlined />, label: t.nav.adminAudit },
  ];

  const currentLabel = ADMIN_ROUTE_LABELS[location.pathname] ?? '平台管理';

  return (
    <Layout hasSider style={{ minHeight: '100vh' }}>
      <Sider theme="dark" width={232} className="mk-sider-dark">
        <div className="mk-sider-inner">
          <Link to="/admin/spaces" className="mk-sider-brand" style={{ textDecoration: 'none' }}>
            <BrandMark variant="light" size="sm" showTag tagText="平台" />
          </Link>

          <div style={{ flex: 1, overflowY: 'auto' }}>
            <Menu
              theme="dark"
              mode="inline"
              selectedKeys={[location.pathname]}
              items={items}
              onClick={({ key }) => navigate(key)}
            />
          </div>

          <div className="mk-sider-footer">
            <div className="mk-sider-status-pill">
              <Space size={8}>
                <span className="mk-status-pulse is-blue" />
                <span>Platform Admin</span>
              </Space>
            </div>
          </div>
        </div>
      </Sider>

      <Layout style={{ minWidth: 0 }}>
        <Header className="mk-console-topbar">
          <Breadcrumb
            items={[
              { title: '平台管理中心' },
              { title: currentLabel },
            ]}
          />

          <Space size={8}>
            <Link to="/">
              <Button type="text" icon={<GlobalOutlined />}>
                产品官网
              </Button>
            </Link>
            <Button type="primary" ghost icon={<HomeOutlined />} onClick={() => navigate('/workspace')}>
              返回工作空间
            </Button>
          </Space>
        </Header>

        <Content className="mk-console-stage">
          <div key={location.pathname} className="mk-page-enter">
            <Outlet />
          </div>
        </Content>
      </Layout>
    </Layout>
  );
}
