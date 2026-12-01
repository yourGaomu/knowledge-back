import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { App as AntdApp, Button, Card, Col, Progress, Row, Skeleton, Space, Statistic, Table, Tabs, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { api, qk } from '@/api';
import { t } from '@/locales/zh-CN';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { useSessionStore } from '@/stores/session';
import type { BatchItem, BatchItemStatus } from '@/api/types';
import {
  Can,
  CursorPagination,
  ErrorState,
  IdCopy,
  PageHeader,
  StatusTag,
  TimeText,
} from '@/components';

export default function BatchDetailPage() {
  const { spaceId = '', kbId = '', batchId = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { message, modal } = AntdApp.useApp();
  const userId = useSessionStore((s) => s.user?.id);
  const { data: kb } = useCurrentKb();

  const [itemStatus, setItemStatus] = useState<BatchItemStatus | 'all'>('all');
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const batchQuery = useQuery({
    queryKey: qk.batch(spaceId, kbId, batchId),
    queryFn: () => api.batchesApi.get(spaceId, kbId, batchId),
    enabled: Boolean(batchId),
    refetchInterval: (q) => {
      const s = q.state.data?.status;
      return s === 'open' || s === 'running' ? 3000 : false;
    },
  });

  const currentCursor = cursorStack[cursorStack.length - 1];
  const itemParams = {
    status: itemStatus === 'all' ? undefined : itemStatus,
    cursor: currentCursor,
    page_size: pageSize,
  };

  const itemsQuery = useQuery({
    queryKey: qk.batchItems(spaceId, kbId, batchId, itemParams),
    queryFn: () => api.batchesApi.items(spaceId, kbId, batchId, itemParams),
    enabled: Boolean(batchId),
    refetchInterval: () => {
      const s = batchQuery.data?.status;
      return s === 'open' || s === 'running' ? 3000 : false;
    },
  });

  const retryFailedMutation = useMutation({
    mutationFn: () => api.batchesApi.retryFailed(spaceId, kbId, batchId),
    onSuccess: (nextBatch) => {
      message.success('已发起仅重试失败项的新批次');
      void queryClient.invalidateQueries({ queryKey: ['spaces', spaceId, 'kb', kbId, 'batches'] });
      navigate(`/s/${spaceId}/kb/${kbId}/batches/${nextBatch.id}`);
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '操作失败');
      void queryClient.invalidateQueries({ queryKey: qk.batch(spaceId, kbId, batchId) });
    },
  });

  const closeMutation = useMutation({
    mutationFn: () => api.batchesApi.close(spaceId, kbId, batchId),
    onSuccess: (batch) => {
      queryClient.setQueryData(qk.batch(spaceId, kbId, batchId), batch);
      void queryClient.invalidateQueries({ queryKey: [...qk.kb(spaceId, kbId), 'batches'] });
    },
    onError: (err) => message.error(t.documentBatch.closeFailed(err instanceof Error ? err.message : '')),
  });

  if (batchQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 6 }} />;
  }
  if (batchQuery.isError || !batchQuery.data) {
    return <ErrorState error={batchQuery.error} onRetry={() => void batchQuery.refetch()} />;
  }

  const batch = batchQuery.data;
  const retryable = batch.counts.retryable ?? batch.counts.failed;
  const settled = batch.counts.succeeded + batch.counts.failed + batch.counts.skipped + (batch.counts.unsubmitted ?? 0);
  const pct =
    batch.counts.total > 0 ? Math.round((settled / batch.counts.total) * 100) : 0;

  const columns: ColumnsType<BatchItem> = [
    {
      title: '文件名',
      dataIndex: 'filename',
      render: (name: string, rec) =>
        rec.document_id ? (
          <Link to={`/s/${spaceId}/kb/${kbId}/documents/${rec.document_id}`}>
            <strong>{name}</strong>
          </Link>
        ) : (
          name
        ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 130,
      render: (val: BatchItemStatus) => <StatusTag kind="batch_item" value={val} />,
    },
    {
      title: '版本 ID',
      dataIndex: 'version_id',
      width: 140,
      render: (v: string | null | undefined) => (v ? <IdCopy value={v} /> : '-'),
    },
    {
      title: '失败原因',
      render: (_, rec) =>
        rec.error ? (
          <Typography.Text type="danger">{rec.error.message}</Typography.Text>
        ) : (
          '-'
        ),
    },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      width: 130,
      render: (v: string) => <TimeText value={v} />,
    },
  ];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <PageHeader
        title={
          <Space>
            <span>批次详情</span>
            <IdCopy value={batch.id} />
          </Space>
        }
        backTo={`/s/${spaceId}/kb/${kbId}/batches`}
        polling={batch.status === 'open' || batch.status === 'running'}
        tags={<StatusTag kind="batch" value={batch.status} />}
        subtitle={
          batch.parent_batch_id ? (
            <Link to={`/s/${spaceId}/kb/${kbId}/batches/${batch.parent_batch_id}`}>
              重试自父批次 #{batch.parent_batch_id.slice(0, 8)}
            </Link>
          ) : undefined
        }
        extra={
          kb?.status !== 'archived' && batch.type === 'upload' && batch.status === 'open' && batch.created_by.id === userId ? (
            <Can perm="batch.manage">
              <Button loading={closeMutation.isPending} onClick={() => modal.confirm({
                title: t.documentBatch.closeTitle,
                content: t.documentBatch.closeBody,
                onOk: () => closeMutation.mutateAsync(),
              })}>{t.documentBatch.closeAction}</Button>
            </Can>
          ) : kb?.status !== 'archived' && batch.status === 'completed_with_errors' && retryable > 0 && (
            <Can perm="batch.manage">
              <Button
                type="primary"
                danger
                loading={retryFailedMutation.isPending}
                onClick={() => {
                  modal.confirm({
                    title: t.documentBatch.retryTitle(retryable),
                    content: '系统将只对当前批次中失败的条目创建一个新的重试批次，成功项不受影响。',
                    onOk: () => retryFailedMutation.mutateAsync(),
                  });
                }}
              >
                {t.documentBatch.retryAction(retryable)}
              </Button>
            </Can>
          )
        }
      />

      <Card>
        <Row gutter={[16, 12]}>
          <Col span={4}>
            <Statistic title="总数" value={batch.counts.total} />
          </Col>
          <Col span={4}>
            <Statistic title="等待" value={batch.counts.pending} />
          </Col>
          <Col span={4}>
            <Statistic title="处理中" value={batch.counts.running} />
          </Col>
          <Col span={4}>
            <Statistic title={t.documentBatch.parsed} value={batch.counts.succeeded} valueStyle={{ color: '#389e0d' }} />
          </Col>
          <Col span={4}>
            <Statistic
              title="失败"
              value={batch.counts.failed}
              valueStyle={batch.counts.failed > 0 ? { color: '#cf1322' } : undefined}
            />
          </Col>
          <Col span={4}>
            <Statistic title="重复跳过" value={batch.counts.skipped} />
          </Col>
        </Row>
        {Boolean(batch.counts.unsubmitted) && (
          <Typography.Text type="warning">{t.documentBatch.unsubmitted(batch.counts.unsubmitted ?? 0)}</Typography.Text>
        )}
        <Progress
          percent={pct}
          style={{ marginTop: 12 }}
          status={batch.counts.failed > 0 ? 'exception' : undefined}
        />
      </Card>

      <Card>
        <Tabs
          activeKey={itemStatus}
          onChange={(k) => {
            setItemStatus(k as BatchItemStatus | 'all');
            setCursorStack([]);
          }}
          items={[
            { key: 'all', label: '全部条目' },
            { key: 'failed', label: `失败 (${batch.counts.failed})` },
            { key: 'processing', label: '处理中' },
            { key: 'succeeded', label: `成功 (${batch.counts.succeeded})` },
            { key: 'skipped_duplicate', label: `重复跳过 (${batch.counts.skipped})` },
          ]}
        />

        <Table<BatchItem>
          rowKey="id"
          size="middle"
          loading={itemsQuery.isLoading}
          dataSource={itemsQuery.data?.items ?? []}
          columns={columns}
          pagination={false}
        />

        <CursorPagination
          hasPrev={cursorStack.length > 0}
          hasNext={Boolean(itemsQuery.data?.next_cursor)}
          pageSize={pageSize}
          total={itemsQuery.data?.total}
          loading={itemsQuery.isFetching}
          onPrev={() => setCursorStack((s) => s.slice(0, -1))}
          onNext={() => {
            const next = itemsQuery.data?.next_cursor;
            if (next) setCursorStack((s) => [...s, next]);
          }}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setCursorStack([]);
          }}
        />
      </Card>
    </Space>
  );
}
