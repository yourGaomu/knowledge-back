import {
  CheckCircleOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  MinusCircleOutlined,
  SyncOutlined,
} from '@ant-design/icons';
import { Tag, Tooltip, Typography } from 'antd';
import type { StageName } from '@/api/types';
import { t } from '@/locales/zh-CN';
import { STAGE_LABELS, STATUS_MAPS, type StatusKind } from './statusMaps';

export interface StatusTagProps {
  kind: StatusKind;
  value: string;
  stage?: StageName | null;
  progress?: { done: number; total: number } | null;
  hybridPending?: boolean;
  size?: 'default' | 'small';
}

export function StatusTag({
  kind,
  value,
  stage,
  progress,
  hybridPending = false,
  size = 'default',
}: StatusTagProps) {
  if (kind === 'sync' && value === 'n/a') {
    return <Typography.Text type="secondary">-</Typography.Text>;
  }

  const meta = STATUS_MAPS[kind]?.[value] ?? { label: value, color: 'default' };
  let label = meta.label;
  let color = meta.color;

  if (kind === 'processing' && (value === 'processing' || value === 'indexing') && stage) {
    label = STAGE_LABELS[stage] ?? label;
  }

  if (kind === 'publish' && value === 'pending' && hybridPending) {
    label = t.status.publish.hybridPending;
    color = 'blue';
  }

  let iconNode: React.ReactNode = undefined;
  if (meta.icon === 'clock') iconNode = <ClockCircleOutlined />;
  if (meta.icon === 'sync') iconNode = <SyncOutlined spin />;
  if (meta.icon === 'check') iconNode = <CheckCircleOutlined />;
  if (meta.icon === 'close') iconNode = <CloseCircleOutlined />;
  if (meta.icon === 'minus') iconNode = <MinusCircleOutlined />;

  const tag = (
    <Tag
      color={color}
      icon={iconNode}
      style={{
        marginInlineEnd: 0,
        ...(size === 'small' ? { fontSize: 12, lineHeight: '18px', paddingInline: 6 } : {}),
      }}
    >
      {label}
    </Tag>
  );

  if (progress && progress.total > 0) {
    return (
      <Tooltip title={`进度：${progress.done} / ${progress.total}`}>
        <span>{tag}</span>
      </Tooltip>
    );
  }
  return tag;
}
