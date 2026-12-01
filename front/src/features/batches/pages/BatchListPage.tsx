import { useQuery } from '@tanstack/react-query';
import { Card, Progress, Select, Space, Table } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link } from 'react-router';
import { api, qk } from '@/api';
import type { Batch, BatchStatus, BatchType } from '@/api/types';
import {
  CursorPagination,
  EmptyState,
  ErrorState,
  IdCopy,
  StatusTag,
  TimeText,
} from '@/components';
import { useCurrentKb } from '@/hooks/useCurrentKb';

export default function BatchListPage() {
  const { spaceId, kbId } = useCurrentKb();
  const [type, setType] = useState<BatchType | undefined>();
  const [status, setStatus] = useState<BatchStatus | undefined>();
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);

  const currentCursor = cursorStack[cursorStack.length - 1];
  const params = { type, status, cursor: currentCursor, page_size: pageSize };

  const query = useQuery({
    queryKey: qk.batches(spaceId, kbId, params),
    queryFn: () => api.batchesApi.list(spaceId, kbId, params),
    enabled: Boolean(spaceId && kbId),
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      return items.some((b) => b.status === 'open' || b.status === 'running') ? 3000 : false;
    },
  });

  if (query.isError) {
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }

  const columns: ColumnsType<Batch> = [
    {
      title: '批次 ID',
      width: 150,
      render: (_, b) => (
        <Space direction="vertical" size={0}>
          <Link to={`/s/${spaceId}/kb/${kbId}/batches/${b.id}`}>
            <IdCopy value={b.id} />
          </Link>
          {b.parent_batch_id && (
            <Link
              to={`/s/${spaceId}/kb/${kbId}/batches/${b.parent_batch_id}`}
              style={{ fontSize: 12 }}
            >
              重试源自 #{b.parent_batch_id.slice(0, 8)}
            </Link>
          )}
        </Space>
      ),
    },
    {
      title: '类型',
      dataIndex: 'type',
      width: 130,
      render: (val: BatchType) =>
        val === 'upload' ? '批量上传' : val === 'reparse' ? '批量重解析' : '重试失败项',
    },
    {
      title: '状态',
      dataIndex: 'status',
      width: 120,
      render: (val: BatchStatus) => <StatusTag kind="batch" value={val} />,
    },
    {
      title: '进度',
      render: (_, b) => {
        const settled = b.counts.succeeded + b.counts.failed + b.counts.skipped + (b.counts.unsubmitted ?? 0);
        const pct = b.counts.total > 0 ? Math.round((settled / b.counts.total) * 100) : 0;
        return (
          <div style={{ minWidth: 180 }}>
            <Progress
              percent={pct}
              size="small"
              status={b.counts.failed > 0 ? 'exception' : undefined}
              format={() =>
                `${settled}/${b.counts.total}` +
                (b.counts.failed > 0 ? `（失败 ${b.counts.failed}）` : '')
              }
            />
          </div>
        );
      },
    },
    {
      title: '发起人',
      render: (_, b) => b.created_by.display_name,
    },
    {
      title: '创建时间',
      dataIndex: 'created_at',
      render: (v: string) => <TimeText value={v} />,
    },
    {
      title: '操作',
      render: (_, b) => (
        <Link to={`/s/${spaceId}/kb/${kbId}/batches/${b.id}`}>查看明细</Link>
      ),
    },
  ];

  return (
    <Card title="批量操作与任务批次">
      <Space wrap style={{ marginBottom: 16 }}>
        <Select
          allowClear
          placeholder="批次类型"
          style={{ width: 150 }}
          value={type}
          onChange={(v) => {
            setType(v);
            setCursorStack([]);
          }}
          options={[
            { value: 'upload', label: '批量上传' },
            { value: 'reparse', label: '批量重解析' },
            { value: 'retry_failed', label: '重试失败项' },
          ]}
        />
        <Select
          allowClear
          placeholder="批次状态"
          style={{ width: 150 }}
          value={status}
          onChange={(v) => {
            setStatus(v);
            setCursorStack([]);
          }}
          options={[
            { value: 'open', label: '提交中' },
            { value: 'running', label: '处理中' },
            { value: 'completed', label: '已完成' },
            { value: 'completed_with_errors', label: '部分失败' },
            { value: 'cancelled', label: '已取消' },
          ]}
        />
      </Space>

      <Table<Batch>
        rowKey="id"
        size="middle"
        loading={query.isLoading}
        dataSource={query.data?.items ?? []}
        columns={columns}
        pagination={false}
        locale={{
          emptyText: (
            <EmptyState
              variant={type || status ? 'filtered' : 'empty'}
              onResetFilters={() => {
                setType(undefined);
                setStatus(undefined);
              }}
            />
          ),
        }}
      />

      <CursorPagination
        hasPrev={cursorStack.length > 0}
        hasNext={Boolean(query.data?.next_cursor)}
        pageSize={pageSize}
        total={query.data?.total}
        loading={query.isFetching}
        onPrev={() => setCursorStack((s) => s.slice(0, -1))}
        onNext={() => {
          const next = query.data?.next_cursor;
          if (next) setCursorStack((s) => [...s, next]);
        }}
        onPageSizeChange={(size) => {
          setPageSize(size);
          setCursorStack([]);
        }}
      />
    </Card>
  );
}
