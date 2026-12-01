import { t } from '@/locales/zh-CN';

export interface BrandMarkProps {
  variant?: 'default' | 'light';
  size?: 'sm' | 'md' | 'lg';
  showTag?: boolean;
  tagText?: string;
  compact?: boolean;
}

const SIZE_MAP = {
  sm: { icon: 24, font: 15, gap: 8 },
  md: { icon: 28, font: 17, gap: 10 },
  lg: { icon: 34, font: 20, gap: 12 },
};

export function BrandMark({
  variant = 'default',
  size = 'md',
  showTag = false,
  tagText = 'V1.0',
  compact = false,
}: BrandMarkProps) {
  const dims = SIZE_MAP[size];
  const isLight = variant === 'light';
  const stroke = isLight ? '#fefefe' : '#1e1e1e';

  return (
    <span
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: dims.gap,
        userSelect: 'none',
        lineHeight: 1,
      }}
    >
      <svg
        width={dims.icon}
        height={dims.icon}
        viewBox="0 0 36 36"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        aria-hidden="true"
        style={{ flexShrink: 0 }}
      >
        <rect
          x="1"
          y="1"
          width="34"
          height="34"
          fill={isLight ? '#1e1e1e' : '#fefefe'}
          stroke={stroke}
          strokeWidth="2"
        />
        <polygon
          points="18,7 27.5,12.5 18,18 8.5,12.5"
          fill="#f386a1"
          stroke={stroke}
          strokeWidth="1.75"
          strokeLinejoin="miter"
        />
        <polygon
          points="8.5,12.5 18,18 18,29 8.5,23.5"
          fill={isLight ? 'rgba(255,255,255,0.08)' : '#dedede'}
          stroke={stroke}
          strokeWidth="1.75"
          strokeLinejoin="miter"
        />
        <polygon
          points="27.5,12.5 18,18 18,29 27.5,23.5"
          fill="none"
          stroke={stroke}
          strokeWidth="1.75"
          strokeLinejoin="miter"
        />
      </svg>

      {!compact && (
        <span
          style={{
            fontSize: dims.font,
            fontWeight: 600,
            letterSpacing: '-0.02em',
            color: isLight ? '#fefefe' : '#1e1e1e',
            whiteSpace: 'nowrap',
          }}
        >
          {t.app.name}
        </span>
      )}

      {showTag && !compact && (
        <span
          style={{
            display: 'inline-flex',
            alignItems: 'center',
            padding: '2px 7px',
            fontFamily: 'var(--mk-font-mono)',
            fontSize: 11,
            fontWeight: 400,
            letterSpacing: '0.04em',
            background: isLight ? '#f386a1' : '#1e1e1e',
            color: isLight ? '#1e1e1e' : '#fefefe',
            whiteSpace: 'nowrap',
          }}
        >
          {tagText}
        </span>
      )}
    </span>
  );
}
