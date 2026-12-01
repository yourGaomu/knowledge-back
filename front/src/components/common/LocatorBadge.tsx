import { EnvironmentOutlined } from '@ant-design/icons';
import { Tag, Tooltip } from 'antd';
import type { Locator } from '@/api/types';
import { formatLocator } from '@/utils/locator';

export interface LocatorBadgeProps {
  locator: Locator;
  headingPath?: string[];
  onClick?: () => void;
  maxWidth?: number;
}

export function LocatorBadge({
  locator,
  headingPath,
  onClick,
  maxWidth = 220,
}: LocatorBadgeProps) {
  const label = formatLocator(locator, headingPath);
  const isUnknown = label === '未定位';

  const tag = (
    <Tag
      icon={<EnvironmentOutlined />}
      color={isUnknown ? 'default' : onClick ? 'blue' : 'default'}
      onClick={onClick}
      style={{
        cursor: onClick ? 'pointer' : 'default',
        maxWidth,
        overflow: 'hidden',
        textOverflow: 'ellipsis',
        whiteSpace: 'nowrap',
        verticalAlign: 'middle',
        marginInlineEnd: 0,
      }}
    >
      {label}
    </Tag>
  );

  const tooltip =
    locator.kind === 'pdf' && locator.bbox
      ? `${label}（含区域坐标，点击预览原文）`
      : onClick
        ? `${label}（点击预览定位）`
        : label;

  return <Tooltip title={tooltip}>{tag}</Tooltip>;
}
