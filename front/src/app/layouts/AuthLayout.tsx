import { ArrowLeftOutlined } from '@ant-design/icons';
import { Typography } from 'antd';
import { useEffect, useState } from 'react';
import { Link, Navigate, Outlet, useLocation } from 'react-router';
import { apiMode } from '@/api';
import { BrandMark } from '@/components/brand/BrandMark';
import { useSessionStore } from '@/stores/session';
import './AuthLayout.css';

export function AuthLayout({ redirectAuthenticated = false }: { redirectAuthenticated?: boolean }) {
  const user = useSessionStore((s) => s.user);
  const hydrated = useSessionStore((s) => s.hydrated);
  const location = useLocation();
  const [nowStr, setNowStr] = useState(() =>
    new Date().toLocaleTimeString('zh-CN', { hour12: false }),
  );

  useEffect(() => {
    const timer = window.setInterval(() => {
      setNowStr(new Date().toLocaleTimeString('zh-CN', { hour12: false }));
    }, 1000);
    return () => window.clearInterval(timer);
  }, []);

  if (redirectAuthenticated && hydrated && user) {
    return <Navigate to="/workspace" replace />;
  }

  return (
    <div className="mk-auth-shell">
      <aside className="mk-auth-showcase mk-brackets" aria-label="系统概览">
        <span className="mk-bracket tl" />
        <span className="mk-bracket tr" />
        <span className="mk-bracket bl" />
        <span className="mk-bracket br" />

        <div className="mk-auth-showcase-inner">
          <Link to="/" style={{ textDecoration: 'none', display: 'inline-block' }}>
            <BrandMark size="lg" showTag tagText="OS.V1" />
          </Link>

          <div style={{ marginTop: 40 }}>
            <div className="mk-inv-tag" style={{ marginBottom: 12 }}>
              SYSTEM ONE KNOWLEDGE BASE
            </div>
            <Typography.Title
              level={1}
              style={{
                color: '#1e1e1e',
                margin: '0 0 14px',
                fontSize: 36,
                lineHeight: 1.24,
                letterSpacing: '-0.02em',
                fontWeight: 700,
              }}
            >
              独立企业知识底座
              <br />
              与只读 MCP 控制台
            </Typography.Title>
            <Typography.Paragraph style={{ color: 'rgba(30, 30, 30, 0.85)', fontSize: 15.5, margin: 0 }}>
              多空间 RBAC 隔离管理、Document IR 结构化解析流水线、单切片人工校正与 BYOK 外发策略边界。
            </Typography.Paragraph>

            <div className="mk-auth-checks">
              <div className="mk-auth-check-row">PostgreSQL 16 权威状态与秒级撤下控制</div>
              <div className="mk-auth-check-row">OpenSearch BM25 + 向量双池融合诊断</div>
              <div className="mk-auth-check-row">Neo4j 溯源知识图谱与只读 MCP 令牌</div>
            </div>
          </div>
        </div>

        <div className="mk-os-window" style={{ position: 'relative', zIndex: 2 }}>
          <div className="mk-os-titlebar">
            <span>MK.CONSOLE.STATUS</span>
            <span className="mk-os-titlebar-stripes" />
            <span className="mk-tabular">{nowStr}</span>
          </div>
          <div style={{ padding: 14 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <span className="mk-mono" style={{ fontSize: 12 }}>
                KERNEL: READY
              </span>
              <span className="mk-inv-tag" style={{ background: '#03aa5c' }}>
                ONLINE
              </span>
            </div>

            <div className="mk-auth-kpi-grid">
              <div className="mk-auth-kpi-cell">
                <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a' }}>
                  CHANNELS
                </div>
                <div style={{ fontSize: 15, fontWeight: 700, marginTop: 2 }}>3 路 RRF</div>
              </div>
              <div className="mk-auth-kpi-cell">
                <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a' }}>
                  PROTOCOL
                </div>
                <div style={{ fontSize: 15, fontWeight: 700, marginTop: 2 }}>只读 MCP</div>
              </div>
              <div className="mk-auth-kpi-cell">
                <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a' }}>
                  EGRESS
                </div>
                <div style={{ fontSize: 15, fontWeight: 700, marginTop: 2 }}>默认关闭</div>
              </div>
            </div>
          </div>
        </div>
      </aside>

      <main className="mk-auth-panel">
        <div className="mk-auth-topbar">
          <Link to="/" className="mk-auth-back-link">
            <ArrowLeftOutlined />
            <span>返回产品官网</span>
          </Link>

          {apiMode !== 'real' && (
            <span className="mk-inv-tag">MODE: {apiMode.toUpperCase()}</span>
          )}
        </div>

        <div className="mk-auth-main">
          <div className="mk-auth-form-wrap">
            <div className="mk-auth-mobile-brand">
              <Link to="/" style={{ textDecoration: 'none' }}>
                <BrandMark size="md" showTag tagText="OS.V1" />
              </Link>
            </div>

            <div key={location.pathname} className="mk-page-enter">
              <Outlet />
            </div>
          </div>
        </div>
      </main>
    </div>
  );
}
