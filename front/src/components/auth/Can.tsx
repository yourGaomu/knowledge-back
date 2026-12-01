import { Tooltip } from 'antd';
import type { ReactElement, ReactNode } from 'react';
import type { FeatureFlag, Permission } from '@/api/types';
import { useCapabilities } from '@/hooks/useCapabilities';
import { usePermission } from '@/hooks/usePermission';
import { t } from '@/locales/zh-CN';

export interface CanProps {
  perm?: Permission | Permission[];
  mode?: 'any' | 'all';
  feature?: FeatureFlag;
  fallback?: ReactNode;
  children: ReactNode;
}

export function Can({ perm, mode = 'any', feature, fallback = null, children }: CanProps) {
  const can = usePermission();
  const { data: caps } = useCapabilities();

  let permAllowed = true;
  if (perm) {
    const list = Array.isArray(perm) ? perm : [perm];
    permAllowed = mode === 'all' ? list.every((p) => can(p)) : list.some((p) => can(p));
  }

  let featureAllowed = true;
  if (feature) {
    featureAllowed = caps ? caps.features[feature] : false;
  }

  if (!permAllowed || !featureAllowed) {
    return <>{fallback}</>;
  }
  return <>{children}</>;
}

export interface DisabledWithTipProps {
  disabled: boolean;
  reason?: string;
  children: ReactElement;
}

export function DisabledWithTip({ disabled, reason, children }: DisabledWithTipProps) {
  if (!disabled) return children;
  return (
    <Tooltip title={reason ?? t.common.noPermission}>
      <span style={{ display: 'inline-block' }}>{children}</span>
    </Tooltip>
  );
}
