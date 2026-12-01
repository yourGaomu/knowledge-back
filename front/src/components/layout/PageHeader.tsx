import { ArrowLeftOutlined, SyncOutlined } from '@ant-design/icons';
import { Button, Space, Typography } from 'antd';
import type { ReactNode } from 'react';
import { useNavigate } from 'react-router';

export interface PageHeaderProps {
  title: ReactNode;
  subtitle?: ReactNode;
  backTo?: string | (() => void);
  tags?: ReactNode;
  extra?: ReactNode;
  polling?: boolean;
}

export function PageHeader({
  title,
  subtitle,
  backTo,
  tags,
  extra,
  polling = false,
}: PageHeaderProps) {
  const navigate = useNavigate();

  const handleBack = () => {
    if (!backTo) return;
    if (typeof backTo === 'function') {
      backTo();
    } else {
      navigate(backTo);
    }
  };

  return (
    <div
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        justifyContent: 'space-between',
        gap: 16,
        marginBottom: 20,
        paddingBottom: 14,
        borderBottom: '1px solid rgba(30, 30, 30, 0.16)',
        flexWrap: 'wrap',
      }}
    >
      <div>
        <Space align="center" size={10} wrap>
          {backTo && (
            <Button
              type="text"
              icon={<ArrowLeftOutlined />}
              aria-label="返回"
              onClick={handleBack}
            />
          )}
          <Typography.Title
            level={4}
            style={{
              margin: 0,
              fontSize: 22,
              fontWeight: 600,
              letterSpacing: '-0.02em',
              color: '#1e1e1e',
            }}
          >
            {title}
          </Typography.Title>
          {tags}
          {polling && (
            <span className="mk-polling-pill">
              <SyncOutlined spin style={{ fontSize: 12 }} />
              POLLING LIVE
            </span>
          )}
        </Space>
        {subtitle && (
          <div style={{ marginTop: 6 }}>
            <Typography.Text type="secondary" style={{ fontSize: 13.5 }}>
              {subtitle}
            </Typography.Text>
          </div>
        )}
      </div>
      {extra && <Space wrap>{extra}</Space>}
    </div>
  );
}
