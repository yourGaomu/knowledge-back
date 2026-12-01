import { ArrowRightOutlined } from '@ant-design/icons';
import { Space, Typography } from 'antd';
import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router';

export type MetricAccent = 'blue' | 'cyan' | 'purple' | 'green' | 'amber' | 'red';

export interface MetricCardProps {
  title: string;
  value: number | string;
  prefix?: ReactNode;
  suffix?: ReactNode;
  subtitle?: ReactNode;
  icon: ReactNode;
  accent?: MetricAccent;
  to?: string;
  badge?: ReactNode;
}

function useAnimatedNumber(target: number | string): number | string {
  const isNum = typeof target === 'number' && Number.isFinite(target);
  const [display, setDisplay] = useState<number>(isNum ? target : 0);

  useEffect(() => {
    if (!isNum) return;
    if (
      typeof window === 'undefined' ||
      typeof window.requestAnimationFrame !== 'function' ||
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    ) {
      setDisplay(target);
      return;
    }

    const duration = 480;
    const start = performance.now();
    let rafId = 0;

    const tick = (now: number) => {
      const progress = Math.min(1, (now - start) / duration);
      const eased = 1 - Math.pow(1 - progress, 3);
      setDisplay(Math.round(target * eased));
      if (progress < 1) {
        rafId = window.requestAnimationFrame(tick);
      }
    };

    rafId = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(rafId);
  }, [isNum, target]);

  return isNum ? display : target;
}

export function MetricCard({
  title,
  value,
  prefix,
  suffix,
  subtitle,
  icon,
  accent = 'blue',
  to,
  badge,
}: MetricCardProps) {
  const animatedValue = useAnimatedNumber(value);

  const cardBody = (
    <div className={`mk-metric-card accent-${accent}`}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 10,
          marginBottom: 14,
        }}
      >
        <Space size={10}>
          <span className={`mk-metric-icon accent-${accent}`}>{icon}</span>
          <Typography.Text style={{ fontSize: 13, fontWeight: 600, color: '#1e1e1e' }}>
            {title}
          </Typography.Text>
        </Space>
        {badge}
      </div>

      <div
        className="mk-tabular"
        style={{
          display: 'flex',
          alignItems: 'baseline',
          gap: 6,
          flexWrap: 'wrap',
          color: '#1e1e1e',
        }}
      >
        {prefix && <span style={{ fontSize: 18, fontWeight: 600, color: '#5a5a5a' }}>{prefix}</span>}
        <span style={{ fontSize: 30, fontWeight: 700, lineHeight: 1.1, letterSpacing: '-0.02em' }}>
          {typeof animatedValue === 'number'
            ? animatedValue.toLocaleString('zh-CN')
            : animatedValue}
        </span>
        {suffix && <span style={{ fontSize: 13, color: '#5a5a5a' }}>{suffix}</span>}
      </div>

      {(subtitle || to) && (
        <div
          style={{
            marginTop: 12,
            paddingTop: 10,
            borderTop: '1px solid #e4e4e4',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
            fontSize: 12.5,
            color: '#5a5a5a',
          }}
        >
          <span>{subtitle}</span>
          {to && (
            <span className="mk-mono" style={{ color: '#1e1e1e', fontWeight: 600, whiteSpace: 'nowrap' }}>
              VIEW <ArrowRightOutlined className="mk-metric-arrow" />
            </span>
          )}
        </div>
      )}
    </div>
  );

  if (to) {
    return (
      <Link to={to} style={{ display: 'block', height: '100%', textDecoration: 'none' }}>
        {cardBody}
      </Link>
    );
  }

  return cardBody;
}
