import { Alert, Input, Modal, Space, Typography } from 'antd';
import { useState, type ReactNode } from 'react';

export interface ConfirmDangerModalProps {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmText?: string;
  requireText?: string;
  requireTextLabel?: string;
  requireReason?: boolean;
  reasonLabel?: string;
  reasonPlaceholder?: string;
  loading?: boolean;
  onConfirm: (payload: { reason?: string }) => Promise<void> | void;
  onCancel: () => void;
}

export function ConfirmDangerModal({
  open,
  title,
  description,
  confirmText = '确认',
  requireText,
  requireTextLabel = '请输入以下名称以确认：',
  requireReason = false,
  reasonLabel = '操作原因（2–200 字）',
  reasonPlaceholder = '请填写操作原因，将记入审计日志',
  loading = false,
  onConfirm,
  onCancel,
}: ConfirmDangerModalProps) {
  const [typedText, setTypedText] = useState('');
  const [reason, setReason] = useState('');

  const textMatched = !requireText || typedText.trim() === requireText;
  const trimmedReason = reason.trim();
  const reasonValid =
    !requireReason || (trimmedReason.length >= 2 && trimmedReason.length <= 200);
  const canSubmit = textMatched && reasonValid;

  const handleClose = () => {
    setTypedText('');
    setReason('');
    onCancel();
  };

  const handleOk = async () => {
    if (!canSubmit) return;
    await onConfirm(requireReason ? { reason: trimmedReason } : {});
    setTypedText('');
    setReason('');
  };

  return (
    <Modal
      open={open}
      title={title}
      okText={confirmText}
      cancelText="取消"
      okButtonProps={{ danger: true, disabled: !canSubmit, loading }}
      onOk={() => void handleOk()}
      onCancel={handleClose}
      destroyOnHidden
    >
      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        <Alert type="warning" showIcon title={description} />
        {requireText && (
          <div>
            <Typography.Paragraph style={{ marginBottom: 6 }}>
              {requireTextLabel} <Typography.Text code>{requireText}</Typography.Text>
            </Typography.Paragraph>
            <Input
              value={typedText}
              onChange={(e) => setTypedText(e.target.value)}
              placeholder={`请输入 ${requireText}`}
            />
          </div>
        )}
        {requireReason && (
          <div>
            <Typography.Paragraph style={{ marginBottom: 6 }}>
              {reasonLabel}
            </Typography.Paragraph>
            <Input.TextArea
              rows={3}
              maxLength={200}
              showCount
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={reasonPlaceholder}
            />
          </div>
        )}
      </Space>
    </Modal>
  );
}
