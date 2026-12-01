import { DeleteOutlined, PlusOutlined } from '@ant-design/icons';
import { Button, DatePicker, Input, InputNumber, Select, Space, Typography } from 'antd';
import dayjs from 'dayjs';
import { useMemo } from 'react';
import type { MetadataField, MetadataFilter, MetadataSchema } from '@/api/types';

export interface MetadataFilterBuilderProps {
  schema: MetadataSchema;
  value: MetadataFilter[];
  onChange: (next: MetadataFilter[]) => void;
  onlyFilterable?: boolean;
}

export function MetadataFilterBuilder({
  schema,
  value,
  onChange,
  onlyFilterable = true,
}: MetadataFilterBuilderProps) {
  const availableFields = useMemo(() => {
    const builtins: MetadataField[] = schema.builtin.map((b) => ({
      key: b.key,
      label: b.label,
      type: b.type,
      required: false,
      filterable: true,
      created_at: '',
    }));
    const customs = onlyFilterable ? schema.fields.filter((f) => f.filterable) : schema.fields;
    return [...builtins, ...customs];
  }, [onlyFilterable, schema]);

  const fieldMap = useMemo(
    () => new Map(availableFields.map((f) => [f.key, f])),
    [availableFields],
  );

  const handleAdd = () => {
    const first = availableFields[0];
    if (!first) return;
    const op = first.type === 'number' || first.type === 'date' ? 'range' : 'eq';
    onChange([...value, { key: first.key, op }]);
  };

  const updateRow = (index: number, patch: Partial<MetadataFilter>) => {
    const next = value.map((item, i) => (i === index ? { ...item, ...patch } : item));
    onChange(next);
  };

  const removeRow = (index: number) => {
    onChange(value.filter((_, i) => i !== index));
  };

  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      {value.map((filter, index) => {
        const field = fieldMap.get(filter.key);
        const type = field?.type ?? 'keyword';

        return (
          <Space key={`${filter.key}-${index}`} wrap align="center">
            <Select
              aria-label="过滤字段"
              value={filter.key}
              style={{ width: 150 }}
              onChange={(newKey) => {
                const nf = fieldMap.get(newKey);
                const nextOp =
                  nf?.type === 'number' || nf?.type === 'date' ? 'range' : 'eq';
                updateRow(index, { key: newKey, op: nextOp, value: undefined, gte: undefined, lte: undefined });
              }}
              options={availableFields.map((f) => ({ value: f.key, label: f.label }))}
            />

            <Select
              aria-label="操作符"
              value={filter.op}
              style={{ width: 110 }}
              onChange={(op) => updateRow(index, { op, value: undefined, gte: undefined, lte: undefined })}
              options={
                type === 'number' || type === 'date'
                  ? [
                      { value: 'range', label: '区间' },
                      { value: 'eq', label: '等于' },
                      { value: 'exists', label: '有值' },
                    ]
                  : type === 'boolean'
                    ? [
                        { value: 'eq', label: '等于' },
                        { value: 'exists', label: '有值' },
                      ]
                    : [
                        { value: 'eq', label: '等于' },
                        { value: 'in', label: '属于' },
                        { value: 'exists', label: '有值' },
                      ]
              }
            />

            {filter.op === 'exists' ? (
              <Typography.Text type="secondary">字段非空</Typography.Text>
            ) : type === 'boolean' ? (
              <Select
                style={{ width: 120 }}
                placeholder="选择布尔值"
                value={typeof filter.value === 'boolean' ? filter.value : undefined}
                onChange={(v) => updateRow(index, { value: v })}
                options={[
                  { value: true, label: '是' },
                  { value: false, label: '否' },
                ]}
              />
            ) : type === 'number' && filter.op === 'range' ? (
              <Space size={4}>
                <InputNumber
                  placeholder="最小值"
                  value={typeof filter.gte === 'number' ? filter.gte : undefined}
                  onChange={(v) => updateRow(index, { gte: v ?? undefined })}
                />
                <span>~</span>
                <InputNumber
                  placeholder="最大值"
                  value={typeof filter.lte === 'number' ? filter.lte : undefined}
                  onChange={(v) => updateRow(index, { lte: v ?? undefined })}
                />
              </Space>
            ) : type === 'number' ? (
              <InputNumber
                placeholder="数值"
                value={typeof filter.value === 'number' ? filter.value : undefined}
                onChange={(v) => updateRow(index, { value: v ?? undefined })}
              />
            ) : type === 'date' && filter.op === 'range' ? (
              <DatePicker.RangePicker
                value={[
                  typeof filter.gte === 'string' && filter.gte ? dayjs(filter.gte) : null,
                  typeof filter.lte === 'string' && filter.lte ? dayjs(filter.lte) : null,
                ]}
                onChange={(dates) =>
                  updateRow(index, {
                    gte: dates?.[0] ? dates[0].format('YYYY-MM-DD') : undefined,
                    lte: dates?.[1] ? dates[1].format('YYYY-MM-DD') : undefined,
                  })
                }
              />
            ) : type === 'date' ? (
              <DatePicker
                value={typeof filter.value === 'string' && filter.value ? dayjs(filter.value) : null}
                onChange={(d) => updateRow(index, { value: d ? d.format('YYYY-MM-DD') : undefined })}
              />
            ) : field?.enum_values && field.enum_values.length > 0 ? (
              <Select
                mode={filter.op === 'in' ? 'multiple' : undefined}
                style={{ minWidth: 180 }}
                placeholder="选择值"
                value={filter.value as string | string[] | undefined}
                onChange={(v) => updateRow(index, { value: v })}
                options={field.enum_values.map((ev) => ({ value: ev, label: ev }))}
              />
            ) : filter.op === 'in' ? (
              <Select
                mode="tags"
                style={{ minWidth: 200 }}
                placeholder="输入多个值回车"
                value={Array.isArray(filter.value) ? (filter.value as string[]) : []}
                onChange={(v) => updateRow(index, { value: v })}
              />
            ) : (
              <Input
                style={{ width: 180 }}
                placeholder="输入过滤值"
                value={typeof filter.value === 'string' ? filter.value : ''}
                onChange={(e) => updateRow(index, { value: e.target.value })}
              />
            )}

            <Button
              type="text"
              danger
              icon={<DeleteOutlined />}
              aria-label="删除过滤条件"
              onClick={() => removeRow(index)}
            />
          </Space>
        );
      })}

      <Button
        size="small"
        type="dashed"
        icon={<PlusOutlined />}
        disabled={availableFields.length === 0}
        onClick={handleAdd}
      >
        添加过滤条件
      </Button>
    </Space>
  );
}
