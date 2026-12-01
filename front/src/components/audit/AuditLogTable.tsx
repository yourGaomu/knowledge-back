import { useQuery } from '@tanstack/react-query';
import { DatePicker, Descriptions, Select, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useMemo, useState } from 'react';
import { api, qk } from '@/api';
import type { AuditLog, AuditQuery, KnowledgeBase } from '@/api/types';
import { CursorPagination } from '@/components/common/CursorPagination';
import { EmptyState } from '@/components/common/EmptyState';
import { ErrorState } from '@/components/common/ErrorState';
import { TimeText } from '@/components/common/TimeText';
import { StatusTag } from '@/components/status/StatusTag';

export interface AuditLogTableProps {
  spaceId?: string;
  kbs?: KnowledgeBase[];
}

export function AuditLogTable({ spaceId, kbs }: AuditLogTableProps) {
  const [cursorStack, setCursorStack] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState(20);
  const [actions, setActions] = useState<string[]>([]);
  const [results, setResults] = useState<Array<AuditLog['result']>>([]);
  const [actorType, setActorType] = useState<AuditLog['actor']['type'] | undefined>();
  const [kbId, setKbId] = useState<string | undefined>();
  const [dateRange, setDateRange] = useState<[string, string] | undefined>();

  const currentCursor = cursorStack[cursorStack.length - 1];

  const params: AuditQuery = useMemo(
    () => ({
      cursor: currentCursor,
      page_size: pageSize,
      action: actions.length > 0 ? actions : undefined,
      result: results.length > 0 ? results : undefined,
      actor_type: actorType,
      kb_id: kbId,
      from: dateRange?.[0],
      to: dateRange?.[1],
    }),
    [actions, actorType, currentCursor, dateRange, kbId, pageSize, results],
  );

  const actionsQuery = useQuery({
    queryKey: qk.auditActions,
    queryFn: () => api.auditApi.listActions(),
    staleTime: 10 * 60_000,
  });

  const actionLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const def of actionsQuery.data ?? []) {
      map.set(def.action, def.label);
    }
    return map;
  }, [actionsQuery.data]);

  const logsQuery = useQuery({
    queryKey: spaceId ? qk.audit(spaceId, params) : qk.admin.audit(params),
    queryFn: () =>
      spaceId
        ? api.auditApi.listSpaceLogs(spaceId, params)
        : api.auditApi.listAdminLogs(params),
  });

  const resetFilters = () => {
    setCursorStack([]);
    setActions([]);
    setResults([]);
    setActorType(undefined);
    setKbId(undefined);
    setDateRange(undefined);
  };

  const columns: ColumnsType<AuditLog> = [
    {
      title: '时间',
      dataIndex: 'at',
      width: 140,
      render: (val: string) => <TimeText value={val} />,
    },
    {
      title: '操作者',
      width: 190,
      render: (_, record) => (
        <Space size={4}>
          <Tag>{record.actor.type}</Tag>
          <span>{record.actor.name}</span>
        </Space>
      ),
    },
    {
      title: '动作',
      dataIndex: 'action',
      width: 170,
      render: (action: string) => (
        <Space direction="vertical" size={0}>
          <span>{actionLabelMap.get(action) ?? action}</span>
          <Typography.Text type="secondary" className="mk-mono" style={{ fontSize: 11 }}>
            {action}
          </Typography.Text>
        </Space>
      ),
    },
    {
      title: '资源对象',
      render: (_, record) => (
        <Space size={4}>
          <Tag>{record.resource.type}</Tag>
          <span>{record.resource.name ?? record.resource.id ?? '-'}</span>
        </Space>
      ),
    },
    {
      title: '结果',
      dataIndex: 'result',
      width: 100,
      render: (val: string) => <StatusTag kind="audit_result" value={val} />,
    },
    {
      title: '来源 IP',
      dataIndex: 'ip',
      width: 140,
      render: (ip: string | null | undefined) => (
        <Typography.Text className="mk-mono" style={{ fontSize: 12 }}>
          {ip ?? '-'}
        </Typography.Text>
      ),
    },
  ];

  if (logsQuery.isError) {
    return <ErrorState error={logsQuery.error} onRetry={() => void logsQuery.refetch()} />;
  }

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Space wrap>
        <DatePicker.RangePicker
          showTime
          onChange={(dates) => {
            setCursorStack([]);
            if (dates && dates[0] && dates[1]) {
              setDateRange([dates[0].toISOString(), dates[1].toISOString()]);
            } else {
              setDateRange(undefined);
            }
          }}
        />
        <Select
          allowClear
          placeholder="操作者类型"
          style={{ width: 140 }}
          value={actorType}
          onChange={(v) => {
            setCursorStack([]);
            setActorType(v);
          }}
          options={[
            { value: 'user', label: '用户' },
            { value: 'mcp_token', label: 'MCP 令牌' },
            { value: 'api_token', label: 'API 令牌' },
            { value: 'system', label: '系统' },
          ]}
        />
        <Select
          mode="multiple"
          allowClear
          placeholder="筛选动作"
          style={{ minWidth: 200 }}
          value={actions}
          onChange={(v) => {
            setCursorStack([]);
            setActions(v);
          }}
          options={(actionsQuery.data ?? []).map((a) => ({
            value: a.action,
            label: `${a.label} (${a.action})`,
          }))}
        />
        <Select
          mode="multiple"
          allowClear
          placeholder="结果"
          style={{ minWidth: 160 }}
          value={results}
          onChange={(v) => {
            setCursorStack([]);
            setResults(v);
          }}
          options={[
            { value: 'success', label: '成功' },
            { value: 'denied', label: '拒绝' },
            { value: 'failed', label: '失败' },
          ]}
        />
        {kbs && kbs.length > 0 && (
          <Select
            allowClear
            placeholder="筛选知识库"
            style={{ width: 180 }}
            value={kbId}
            onChange={(v) => {
              setCursorStack([]);
              setKbId(v);
            }}
            options={kbs.map((k) => ({ value: k.id, label: k.name }))}
          />
        )}
      </Space>

      <Table<AuditLog>
        rowKey="id"
        size="middle"
        loading={logsQuery.isLoading}
        dataSource={logsQuery.data?.items ?? []}
        columns={columns}
        pagination={false}
        locale={{
          emptyText: (
            <EmptyState
              variant={actions.length > 0 || results.length > 0 || actorType || kbId ? 'filtered' : 'empty'}
              onResetFilters={resetFilters}
            />
          ),
        }}
        expandable={{
          expandedRowRender: (record) => (
            <Descriptions size="small" column={2}>
              <Descriptions.Item label="日志 ID">{record.id}</Descriptions.Item>
              <Descriptions.Item label="User Agent">
                {record.user_agent ?? '-'}
              </Descriptions.Item>
              <Descriptions.Item label="脱敏细节" span={2}>
                <Typography.Text className="mk-mono" style={{ fontSize: 12 }}>
                  {record.details ? JSON.stringify(record.details) : '-'}
                </Typography.Text>
              </Descriptions.Item>
            </Descriptions>
          ),
        }}
      />

      <CursorPagination
        hasPrev={cursorStack.length > 0}
        hasNext={Boolean(logsQuery.data?.next_cursor)}
        pageSize={pageSize}
        total={logsQuery.data?.total}
        loading={logsQuery.isFetching}
        onPrev={() => setCursorStack((s) => s.slice(0, -1))}
        onNext={() => {
          const next = logsQuery.data?.next_cursor;
          if (next) setCursorStack((s) => [...s, next]);
        }}
        onPageSizeChange={(size) => {
          setPageSize(size);
          setCursorStack([]);
        }}
      />
    </Space>
  );
}
