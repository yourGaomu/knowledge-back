import { Button, Empty } from 'antd';
import type { ReactNode } from 'react';
import { t } from '@/locales/zh-CN';

export interface EmptyStateProps {
  variant?: 'empty' | 'filtered';
  description?: string;
  action?: ReactNode;
  onResetFilters?: () => void;
}

export function EmptyState({
  variant = 'empty',
  description,
  action,
  onResetFilters,
}: EmptyStateProps) {
  const desc =
    description ?? (variant === 'filtered' ? t.common.filteredEmpty : t.common.empty);

  return (
    <Empty description={desc} style={{ padding: '32px 0' }}>
      {variant === 'filtered' && onResetFilters ? (
        <Button onClick={onResetFilters}>{t.common.resetFilters}</Button>
      ) : (
        action
      )}
    </Empty>
  );
}
