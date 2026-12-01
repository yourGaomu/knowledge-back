import { useQuery } from '@tanstack/react-query';
import { Alert, Button, Checkbox, List, Modal, Space, Spin, Tag, Typography } from 'antd';
import { useState } from 'react';
import { api, qk } from '@/api';
import { ErrorState } from '@/components/common/ErrorState';
import { TimeText } from '@/components/common/TimeText';

export interface ManualChangesConfirmModalProps {
  open: boolean;
  spaceId: string;
  kbId: string;
  documentId: string;
  versionId?: string;
  actionLabel: string;
  loading?: boolean;
  onConfirm: () => Promise<void> | void;
  onCancel: () => void;
}

export function ManualChangesConfirmModal({
  open,
  spaceId,
  kbId,
  documentId,
  versionId,
  actionLabel,
  loading = false,
  onConfirm,
  onCancel,
}: ManualChangesConfirmModalProps) {
  const [acknowledged, setAcknowledged] = useState(false);

  const query = useQuery({
    queryKey: qk.manualChanges(spaceId, kbId, documentId, versionId),
    queryFn: () => api.documentsApi.manualChanges(spaceId, kbId, documentId, versionId),
    enabled: open && Boolean(spaceId && kbId && documentId),
  });

  const handleCancel = () => {
    setAcknowledged(false);
    onCancel();
  };

  const handleConfirm = async () => {
    if (!acknowledged) return;
    await onConfirm();
    setAcknowledged(false);
  };

  return (
    <Modal
      open={open}
      title={`${actionLabel}前确认：原版本存在人工修改`}
      width={680}
      onCancel={handleCancel}
      footer={
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <Checkbox checked={acknowledged} onChange={(e) => setAcknowledged(e.target.checked)}>
            我已知晓，将从原件生成新版本
          </Checkbox>
          <Space>
            <Button onClick={handleCancel}>取消</Button>
            <Button
              type="primary"
              disabled={!acknowledged}
              loading={loading}
              onClick={() => void handleConfirm()}
            >
              继续{actionLabel}
            </Button>
          </Space>
        </div>
      }
      destroyOnHidden
    >
      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        <Alert
          type="warning"
          showIcon
          title="重新解析或上传新版将基于原件生成新版本并重新切片，不会自动继承以下人工修改；原版本的修订记录仍保留供对照查看。"
        />

        {query.isLoading ? (
          <div style={{ padding: 24, textAlign: 'center' }}>
            <Spin />
          </div>
        ) : query.isError ? (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        ) : (
          <List
            size="small"
            bordered
            dataSource={query.data?.items ?? []}
            locale={{ emptyText: '未检测到人工修订或停用记录' }}
            style={{ maxHeight: 320, overflowY: 'auto' }}
            renderItem={(item) => (
              <List.Item>
                <div style={{ width: '100%' }}>
                  <Space size={8} wrap>
                    <Tag color={item.kind === 'disabled' ? 'default' : 'blue'}>
                      #{item.ordinal} · {item.kind === 'disabled' ? '已停用' : `修订 v${item.revision ?? '-'}`}
                    </Tag>
                    {item.heading_path.length > 0 && (
                      <Typography.Text type="secondary">
                        {item.heading_path.join(' / ')}
                      </Typography.Text>
                    )}
                    <Typography.Text type="secondary">
                      {item.by.display_name} · <TimeText value={item.at} />
                    </Typography.Text>
                  </Space>
                  <Typography.Paragraph
                    ellipsis={{ rows: 2 }}
                    style={{ marginTop: 4, marginBottom: 0 }}
                  >
                    {item.excerpt}
                  </Typography.Paragraph>
                </div>
              </List.Item>
            )}
          />
        )}
      </Space>
    </Modal>
  );
}
