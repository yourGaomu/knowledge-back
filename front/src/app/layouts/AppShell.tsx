import {
  ApiOutlined,
  AuditOutlined,
  BookOutlined,
  CloudServerOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  GlobalOutlined,
  HeartOutlined,
  KeyOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  QuestionCircleOutlined,
  ReloadOutlined,
  SearchOutlined,
  SettingOutlined,
  TeamOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { useQueryClient } from '@tanstack/react-query';
import {
  App as AntdApp,
  Avatar,
  Breadcrumb,
  Button,
  Divider,
  Drawer,
  Layout,
  Menu,
  Select,
  Space,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { MenuProps } from 'antd';
import { useCallback, useMemo, useState } from 'react';
import { Link, Outlet, useLocation, useNavigate } from 'react-router';
import { api, apiMode } from '@/api';
import type { Permission } from '@/api/types';
import { broadcastSessionLogout } from '@/app/providers';
import { BrandMark } from '@/components/brand/BrandMark';
import { HybridModeBanner } from '@/components/layout/HybridModeBanner';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { t } from '@/locales/zh-CN';
import { useSessionStore } from '@/stores/session';
import { useUiStore } from '@/stores/ui';

const { Header, Sider, Content } = Layout;

const LAST_SPACE_KEY = 'mk.lastSpaceId';

const SEGMENT_LABELS: Record<string, string> = {
  overview: '空间概览',
  kb: '知识库',
  documents: '文档管理',
  batches: '导入批次',
  search: '检索调试',
  graph: '知识图谱',
  entities: '实体详情',
  schema: '元数据字段',
  access: '访问授权',
  settings: '设置',
  members: '成员与邀请',
  'mcp-tokens': 'MCP 访问',
  models: '模型与凭证',
  audit: '审计日志',
};

const ADMIN_ROUTE_LABELS: Record<string, string> = {
  '/admin/spaces': t.nav.adminSpaces,
  '/admin/users': t.nav.adminUsers,
  '/admin/endpoints': t.nav.adminEndpoints,
  '/admin/runtime-config': t.nav.adminRuntimeConfig,
  '/admin/health': t.nav.adminHealth,
  '/admin/audit': t.nav.adminAudit,
};

function readLastSpaceId(): string | null {
  try {
    return localStorage.getItem(LAST_SPACE_KEY);
  } catch {
    return null;
  }
}

export function AppShell() {
  const navigate = useNavigate();
  const location = useLocation();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();

  const user = useSessionStore((s) => s.user);
  const memberships = useSessionStore((s) => s.memberships);
  const clearSession = useSessionStore((s) => s.clearSession);

  const siderCollapsed = useUiStore((s) => s.siderCollapsed);
  const toggleSider = useUiStore((s) => s.toggleSider);

  const { spaceId: routeSpaceId } = useCurrentSpace();
  const { data: caps } = useCapabilities();
  const [helpOpen, setHelpOpen] = useState(false);

  const activeSpaceId = useMemo(() => {
    if (routeSpaceId && memberships.some((m) => m.space.id === routeSpaceId)) {
      return routeSpaceId;
    }
    const saved = readLastSpaceId();
    if (saved && memberships.some((m) => m.space.id === saved)) {
      return saved;
    }
    return memberships[0]?.space.id ?? '';
  }, [memberships, routeSpaceId]);

  const activeMembership = useMemo(
    () => memberships.find((m) => m.space.id === activeSpaceId),
    [activeSpaceId, memberships],
  );

  const canInSpace = useCallback(
    (perm: Permission) => Boolean(activeMembership?.permissions.includes(perm)),
    [activeMembership],
  );

  const navItems: MenuProps['items'] = useMemo(() => {
    type MenuItem = NonNullable<MenuProps['items']>[number];
    const items: MenuItem[] = [];

    const pushSection = (groupKey: string, label: string, children: MenuItem[]) => {
      if (children.length === 0) return;
      if (siderCollapsed) {
        if (items.length > 0) items.push({ type: 'divider' });
        items.push(...children);
      } else {
        items.push({
          type: 'group',
          key: `group:${groupKey}`,
          label,
          children,
        });
      }
    };

    if (activeSpaceId) {
      const spaceChildren: MenuItem[] = [
        { key: `/s/${activeSpaceId}/overview`, icon: <DashboardOutlined />, label: t.nav.overview },
        { key: `/s/${activeSpaceId}/kb`, icon: <BookOutlined />, label: t.nav.kb },
      ];
      if (canInSpace('search.debug')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/search`,
          icon: <SearchOutlined />,
          label: t.nav.search,
        });
      }
      if (canInSpace('mcp.self_manage')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/mcp-tokens`,
          icon: <ApiOutlined />,
          label: t.nav.mcpTokens,
        });
      }
      if (canInSpace('model.view')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/models`,
          icon: <DatabaseOutlined />,
          label: t.nav.models,
        });
      }
      if (canInSpace('member.view')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/members`,
          icon: <TeamOutlined />,
          label: t.nav.members,
        });
      }
      if (canInSpace('audit.view')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/audit`,
          icon: <AuditOutlined />,
          label: t.nav.audit,
        });
      }
      if (canInSpace('space.update')) {
        spaceChildren.push({
          key: `/s/${activeSpaceId}/settings`,
          icon: <SettingOutlined />,
          label: t.nav.settings,
        });
      }
      pushSection('space', '工作空间', spaceChildren);
    }

    if (user?.platform_role === 'platform_admin') {
      const adminChildren: MenuItem[] = [
        { key: '/admin/spaces', icon: <CloudServerOutlined />, label: t.nav.adminSpaces },
      ];
      if (apiMode !== 'real') {
        adminChildren.push(
          { key: '/admin/users', icon: <TeamOutlined />, label: t.nav.adminUsers },
          { key: '/admin/endpoints', icon: <ApiOutlined />, label: t.nav.adminEndpoints },
          { key: '/admin/health', icon: <HeartOutlined />, label: t.nav.adminHealth },
          { key: '/admin/audit', icon: <AuditOutlined />, label: t.nav.adminAudit },
        );
      }
      adminChildren.push({ key: '/admin/runtime-config', icon: <SettingOutlined />, label: t.nav.adminRuntimeConfig });
      pushSection('admin', '平台管理', adminChildren);
    }

    const accountChildren: MenuItem[] = [
      { key: '/me', icon: <UserOutlined />, label: '个人中心' },
    ];
    if (apiMode !== 'real') {
      accountChildren.push({ key: '/me?tab=tokens', icon: <KeyOutlined />, label: '我的 API Token' });
    }
    pushSection('account', '个人与凭证', accountChildren);

    const sysChildren: MenuItem[] = [
      { key: 'action:home', icon: <GlobalOutlined />, label: '返回产品官网' },
    ];
    if (import.meta.env.VITE_API_MODE !== 'real') {
      sysChildren.push({
        key: 'action:reset-mock',
        icon: <ReloadOutlined />,
        label: '重置 Mock 数据',
      });
    }
    sysChildren.push({
      key: 'action:logout',
      icon: <LogoutOutlined />,
      label: '退出登录',
      danger: true,
    });
    pushSection('system', '系统与会话', sysChildren);

    return items;
  }, [activeSpaceId, canInSpace, siderCollapsed, user?.platform_role]);

  const selectedKey = useMemo(() => {
    const path = location.pathname;
    if (path === '/me') {
      const tab = new URLSearchParams(location.search).get('tab');
      return tab === 'tokens' ? '/me?tab=tokens' : '/me';
    }
    if (path.startsWith('/admin/')) {
      return path in ADMIN_ROUTE_LABELS ? path : '/admin/spaces';
    }
    if (activeSpaceId && path.includes(`/s/${activeSpaceId}/kb`)) {
      return `/s/${activeSpaceId}/kb`;
    }
    const candidates = [
      `/s/${activeSpaceId}/overview`,
      `/s/${activeSpaceId}/kb`,
      `/s/${activeSpaceId}/search`,
      `/s/${activeSpaceId}/mcp-tokens`,
      `/s/${activeSpaceId}/models`,
      `/s/${activeSpaceId}/members`,
      `/s/${activeSpaceId}/audit`,
      `/s/${activeSpaceId}/settings`,
    ];
    const matched = candidates.find((key) => path.startsWith(key));
    return matched ?? (activeSpaceId ? `/s/${activeSpaceId}/overview` : '/me');
  }, [activeSpaceId, location.pathname, location.search]);

  const breadcrumbItems = useMemo(() => {
    const path = location.pathname;
    if (path === '/me') {
      const tab = new URLSearchParams(location.search).get('tab');
      return [
        { title: '个人与凭证' },
        { title: tab === 'tokens' ? '我的 API Token' : '个人中心' },
      ];
    }
    if (path.startsWith('/admin/')) {
      return [
        { title: '平台管理' },
        { title: ADMIN_ROUTE_LABELS[path] ?? '平台管理' },
      ];
    }

    const parts = path.split('/').filter(Boolean).slice(2);
    const baseItems: Array<{ title: React.ReactNode }> = [
      {
        title: (
          <Link to={`/s/${activeSpaceId}/overview`}>
            {activeMembership?.space.name ?? activeSpaceId}
          </Link>
        ),
      },
    ];
    if (parts.length === 0) {
      baseItems.push({ title: '空间概览' });
      return baseItems;
    }

    parts.forEach((seg, idx) => {
      const label = SEGMENT_LABELS[seg] ?? seg;
      const isLast = idx === parts.length - 1;
      if (!isLast && seg === 'kb') {
        baseItems.push({ title: <Link to={`/s/${activeSpaceId}/kb`}>{label}</Link> });
      } else {
        baseItems.push({ title: label });
      }
    });
    return baseItems;
  }, [activeMembership?.space.name, activeSpaceId, location.pathname, location.search]);

  const transitionKey = useMemo(() => {
    const kbMatch = location.pathname.match(/^\/s\/[^/]+\/kb\/[^/]+/);
    if (kbMatch) return kbMatch[0];
    if (location.pathname === '/me') return `${location.pathname}${location.search}`;
    return location.pathname;
  }, [location.pathname, location.search]);

  const handleSpaceSwitch = (nextSpaceId: string) => {
    try {
      localStorage.setItem(LAST_SPACE_KEY, nextSpaceId);
    } catch {
      // ignore
    }
    if (activeSpaceId && nextSpaceId !== activeSpaceId) {
      queryClient.removeQueries({ queryKey: ['spaces', activeSpaceId] });
    }
    navigate(`/s/${nextSpaceId}/overview`);
  };

  const handleLogout = useCallback(async () => {
    try {
      await api.authApi.logout();
    } finally {
      clearSession();
      queryClient.clear();
      broadcastSessionLogout();
      navigate('/login', { replace: true });
    }
  }, [clearSession, navigate, queryClient]);

  const handleNavClick: MenuProps['onClick'] = async ({ key }) => {
    if (key === 'action:home') {
      navigate('/');
      return;
    }
    if (key === 'action:logout') {
      await handleLogout();
      return;
    }
    if (key === 'action:reset-mock' && import.meta.env.VITE_API_MODE !== 'real') {
      const { resetMockDb } = await import('@/mocks/db');
      resetMockDb({ keepUser: true });
      queryClient.clear();
      message.success('Mock 数据已重置');
      window.location.reload();
      return;
    }
    navigate(key);
  };

  const userInitial = (user?.display_name ?? user?.email ?? 'U').slice(0, 1).toUpperCase();
  const brandTarget = activeSpaceId ? `/s/${activeSpaceId}/overview` : '/me';

  return (
    <Layout hasSider style={{ minHeight: '100vh' }}>
      <Sider
        theme="dark"
        width={232}
        collapsedWidth={72}
        collapsed={siderCollapsed}
        className="mk-sider-dark"
      >
        <div className="mk-sider-inner">
          <Link
            to={brandTarget}
            className={`mk-sider-brand${siderCollapsed ? ' is-collapsed' : ''}`}
            style={{ textDecoration: 'none' }}
          >
            <BrandMark variant="light" size="sm" compact={siderCollapsed} />
          </Link>

          <div style={{ flex: 1, overflowY: 'auto' }}>
            <Menu
              theme="dark"
              mode="inline"
              selectedKeys={[selectedKey]}
              items={navItems}
              onClick={(info) => void handleNavClick(info)}
            />
          </div>

          <div className="mk-sider-footer">
            {!siderCollapsed && (
              <div className="mk-sider-status-pill">
                <Space size={8}>
                  <span className="mk-status-pulse is-green" />
                  <span>{apiMode === 'real' ? '真实接口模式' : `${apiMode.toUpperCase()} 模式`}</span>
                </Space>
                <Typography.Text style={{ fontSize: 11, color: '#94a3b8' }}>V1</Typography.Text>
              </div>
            )}
            <Button
              type="text"
              block
              className="mk-sider-collapse-btn"
              icon={siderCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={toggleSider}
              aria-label={siderCollapsed ? '展开侧栏' : '收起侧栏'}
            >
              {!siderCollapsed && '收起侧栏'}
            </Button>
          </div>
        </div>
      </Sider>

      <Layout style={{ minWidth: 0 }}>
        <Header className="mk-console-topbar">
          <Space size={12} align="center">
            {memberships.length > 0 && (
              <>
                <Select
                  aria-label="切换工作空间"
                  value={activeSpaceId}
                  onChange={handleSpaceSwitch}
                  showSearch={memberships.length > 8}
                  style={{ minWidth: 204 }}
                  options={memberships.map((m) => ({
                    value: m.space.id,
                    label: (
                      <Space size={6}>
                        <span>{m.space.name}</span>
                        <Tag color="blue" style={{ marginInlineEnd: 0, fontSize: 11 }}>
                          {m.role}
                        </Tag>
                      </Space>
                    ),
                  }))}
                />
                <Divider type="vertical" style={{ height: 18, margin: '0 2px' }} />
              </>
            )}
            <Breadcrumb items={breadcrumbItems} />
          </Space>

          <Space size={8}>
            {activeSpaceId && canInSpace('search.debug') && (
              <Tooltip title="打开空间检索调试">
                <Button
                  type="text"
                  icon={<SearchOutlined />}
                  onClick={() => navigate(`/s/${activeSpaceId}/search`)}
                >
                  检索调试
                </Button>
              </Tooltip>
            )}
            <Tooltip title="返回产品官网">
              <Link to="/">
                <Button type="text" icon={<GlobalOutlined />} aria-label="产品官网">
                  官网
                </Button>
              </Link>
            </Tooltip>
            <Tooltip title="使用说明与格式支持">
              <Button
                type="text"
                icon={<QuestionCircleOutlined />}
                aria-label="帮助文档"
                onClick={() => setHelpOpen(true)}
              />
            </Tooltip>
            <div className="mk-user-pill is-static" title={user?.email}>
              <Avatar
                size={24}
                shape="square"
                style={{ backgroundColor: '#1e1e1e', color: '#f386a1', fontSize: 12, fontWeight: 700 }}
              >
                {userInitial}
              </Avatar>
              <Typography.Text strong style={{ fontSize: 13 }}>
                {user?.display_name ?? '用户'}
              </Typography.Text>
            </div>
          </Space>
        </Header>

        <HybridModeBanner />

        <Content className="mk-console-stage">
          <div key={transitionKey} className="mk-page-enter">
            <Outlet />
          </div>
        </Content>
      </Layout>

      <Drawer
        title="使用说明与格式支持"
        open={helpOpen}
        onClose={() => setHelpOpen(false)}
        width={480}
      >
        <Typography.Paragraph>
          <strong>支持格式：</strong>
          {caps?.upload.allowed_extensions && caps.upload.allowed_extensions.length > 0
            ? caps.upload.allowed_extensions.map((ext) => ext.toUpperCase()).join('、')
            : 'PDF（含扫描件 OCR）、DOC/DOCX、XLS/XLSX、PPT/PPTX、Markdown、TXT、HTML'}
          。
        </Typography.Paragraph>
        {apiMode !== 'real' || caps?.features.mcp_tokens ? (
          <Typography.Paragraph>
            <strong>MCP 接入：</strong>管理端面向管理员与编辑者维护知识；外部客户端与 MyAI 请前往「MCP 访问」创建只读令牌，通过 Streamable HTTP 端点受控查询。
          </Typography.Paragraph>
        ) : (
          <Typography.Paragraph>
            <strong>检索与入库说明：</strong>当前已接入文档上传、解析切片、BM25 关键词检索及工作空间/知识库粒度权限控制。
          </Typography.Paragraph>
        )}
      </Drawer>
    </Layout>
  );
}
