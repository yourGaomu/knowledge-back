import { Alert } from 'antd';
import { useState } from 'react';
import { apiMode } from '@/api';

const DISMISS_KEY = 'mk.hybrid.banner.dismissed';

export function HybridModeBanner() {
  const [dismissed, setDismissed] = useState(() => {
    try {
      return sessionStorage.getItem(DISMISS_KEY) === '1';
    } catch {
      return false;
    }
  });

  if (apiMode !== 'hybrid' || dismissed) {
    return null;
  }

  return (
    <Alert
      type="info"
      banner
      closable
      onClose={() => {
        setDismissed(true);
        try {
          sessionStorage.setItem(DISMISS_KEY, '1');
        } catch {
          // ignore
        }
      }}
      title="Hybrid 模式：仅文档入库链路连接真实 Go 后端，其余模块数据为本地模拟。"
    />
  );
}
