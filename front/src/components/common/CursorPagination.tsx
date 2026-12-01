import { LeftOutlined, RightOutlined } from '@ant-design/icons';
import { Button, Select, Space, Typography } from 'antd';

export interface CursorPaginationProps {
  hasPrev: boolean;
  hasNext: boolean;
  pageSize: number;
  total?: number;
  loading?: boolean;
  onPrev: () => void;
  onNext: () => void;
  onPageSizeChange: (size: number) => void;
}

export function CursorPagination({
  hasPrev,
  hasNext,
  pageSize,
  total,
  loading = false,
  onPrev,
  onNext,
  onPageSizeChange,
}: CursorPaginationProps) {
  return (
    <div
      style={{
        display: 'flex',
        justifyContent: 'space-between',
        alignItems: 'center',
        marginTop: 16,
        flexWrap: 'wrap',
        gap: 12,
      }}
    >
      <Typography.Text type="secondary">
        {total !== undefined ? `共 ${total} 条记录` : '游标分页'}
      </Typography.Text>
      <Space size={8}>
        <Select
          aria-label="每页条数"
          value={pageSize}
          size="small"
          style={{ width: 105 }}
          onChange={onPageSizeChange}
          options={[
            { value: 20, label: '20 条/页' },
            { value: 50, label: '50 条/页' },
            { value: 100, label: '100 条/页' },
          ]}
        />
        <Button
          size="small"
          icon={<LeftOutlined />}
          disabled={!hasPrev || loading}
          onClick={onPrev}
        >
          上一页
        </Button>
        <Button
          size="small"
          icon={<RightOutlined />}
          iconPlacement="end"
          disabled={!hasNext || loading}
          onClick={onNext}
        >
          下一页
        </Button>
      </Space>
    </div>
  );
}
