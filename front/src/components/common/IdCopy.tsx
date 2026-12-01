import { CopyOutlined } from '@ant-design/icons';
import { App as AntdApp, Button, Space, Tooltip, Typography } from 'antd';
import { t } from '@/locales/zh-CN';

export function IdCopy({ value, full = false }: { value: string; full?: boolean }) {
  const { message } = AntdApp.useApp();
  const display = full || value.length <= 10 ? value : value.slice(0, 8);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      message.success(t.common.copySuccess);
    } catch {
      message.error('复制失败');
    }
  };

  return (
    <Space size={4}>
      <Tooltip title={value}>
        <Typography.Text className="mk-mono" style={{ fontSize: 12 }}>
          {display}
        </Typography.Text>
      </Tooltip>
      <Button
        type="text"
        size="small"
        icon={<CopyOutlined />}
        aria-label={`复制 ${value}`}
        onClick={() => void handleCopy()}
      />
    </Space>
  );
}
