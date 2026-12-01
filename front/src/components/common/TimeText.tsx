import { Tooltip, Typography } from 'antd';
import dayjs from 'dayjs';

export function TimeText({ value }: { value?: string | null }) {
  if (!value) {
    return <Typography.Text type="secondary">-</Typography.Text>;
  }
  const d = dayjs(value);
  if (!d.isValid()) {
    return <Typography.Text type="secondary">{value}</Typography.Text>;
  }
  return (
    <Tooltip title={d.format('YYYY-MM-DD HH:mm:ss')}>
      <span>{d.fromNow()}</span>
    </Tooltip>
  );
}
