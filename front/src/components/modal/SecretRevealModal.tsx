import { CopyOutlined } from '@ant-design/icons';
import { Alert, App as AntdApp, Button, Checkbox, Modal, Space, Typography } from 'antd';
import { useState } from 'react';
import { t } from '@/locales/zh-CN';

export interface SecretRevealModalProps {
  open: boolean;
  title: string;
  warning?: string;
  items: Array<{ label: string; value: string; mono?: boolean }>;
  snippet?: { title: string; language: 'json' | 'text'; content: string };
  onClose: () => void;
}

export function SecretRevealModal({
  open,
  title,
  warning = '请立即复制并妥善保存，关闭弹窗后将无法再次查看。',
  items,
  snippet,
  onClose,
}: SecretRevealModalProps) {
  const { message } = AntdApp.useApp();
  const [saved, setSaved] = useState(false);

  const copyText = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      message.success(t.common.copySuccess);
    } catch {
      message.error('复制失败，请手动选中复制');
    }
  };

  const handleClose = () => {
    if (!saved) return;
    setSaved(false);
    onClose();
  };

  return (
    <Modal
      open={open}
      title={title}
      closable={false}
      maskClosable={false}
      keyboard={false}
      width={620}
      footer={
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <Checkbox checked={saved} onChange={(e) => setSaved(e.target.checked)}>
            我已复制并妥善保存上述凭据
          </Checkbox>
          <Button type="primary" disabled={!saved} onClick={handleClose}>
            完成关闭
          </Button>
        </div>
      }
      destroyOnHidden
    >
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        <Alert type="warning" showIcon title={warning} />

        {items.map((item) => (
          <div
            key={item.label}
            style={{
              padding: '10px 12px',
              background: '#fafafa',
              border: '1px solid #f0f0f0',
              borderRadius: 6,
            }}
          >
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                marginBottom: 4,
              }}
            >
              <Typography.Text type="secondary">{item.label}</Typography.Text>
              <Button
                size="small"
                icon={<CopyOutlined />}
                onClick={() => void copyText(item.value)}
              >
                复制
              </Button>
            </div>
            <Typography.Text
              className={item.mono === false ? undefined : 'mk-mono'}
              style={{ wordBreak: 'break-all' }}
            >
              {item.value}
            </Typography.Text>
          </div>
        ))}

        {snippet && (
          <div>
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                marginBottom: 6,
              }}
            >
              <Typography.Text strong>{snippet.title}</Typography.Text>
              <Button
                size="small"
                icon={<CopyOutlined />}
                onClick={() => void copyText(snippet.content)}
              >
                复制配置
              </Button>
            </div>
            <pre
              className="mk-mono"
              style={{
                margin: 0,
                padding: 12,
                background: '#141414',
                color: '#f5f5f5',
                borderRadius: 6,
                fontSize: 12,
                overflowX: 'auto',
              }}
            >
              {snippet.content}
            </pre>
          </div>
        )}
      </Space>
    </Modal>
  );
}
