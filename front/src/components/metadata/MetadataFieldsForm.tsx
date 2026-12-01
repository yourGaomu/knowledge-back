import { DatePicker, Form, Input, InputNumber, Select, Switch, Typography } from 'antd';
import type { MetadataField, MetadataSchema } from '@/api/types';

export interface MetadataFieldsFormProps {
  schema?: MetadataSchema;
  availableTags?: string[];
  maxTags?: number;
  maxValueLength?: number;
  disabled?: boolean;
  showMetadataSchemaFields?: boolean;
}

function renderCustomControl(field: MetadataField, maxLen: number, disabled?: boolean) {
  switch (field.type) {
    case 'number':
      return <InputNumber style={{ width: '100%' }} disabled={disabled} placeholder={`输入 ${field.label}`} />;
    case 'date':
      return <DatePicker style={{ width: '100%' }} disabled={disabled} placeholder="选择日期" />;
    case 'boolean':
      return <Switch disabled={disabled} />;
    case 'keyword':
    default:
      if (field.enum_values && field.enum_values.length > 0) {
        return (
          <Select
            allowClear
            disabled={disabled}
            placeholder={`选择 ${field.label}`}
            options={field.enum_values.map((v) => ({ value: v, label: v }))}
          />
        );
      }
      return <Input maxLength={maxLen} disabled={disabled} placeholder={`输入 ${field.label}`} />;
  }
}

export function MetadataFieldsForm({
  schema,
  availableTags = [],
  maxTags = 10,
  maxValueLength = 256,
  disabled = false,
  showMetadataSchemaFields = true,
}: MetadataFieldsFormProps) {
  return (
    <>
      <Form.Item
        name="tags"
        label="文档标签"
        tooltip={`最多 ${maxTags} 个标签`}
        rules={[
          {
            validator: async (_, val: string[] | undefined) => {
              if (val && val.length > maxTags) {
                throw new Error(`最多允许 ${maxTags} 个标签`);
              }
            },
          },
        ]}
      >
        <Select
          mode="tags"
          disabled={disabled}
          placeholder="输入标签并回车"
          options={availableTags.map((tag) => ({ value: tag, label: tag }))}
        />
      </Form.Item>

      {showMetadataSchemaFields && (
        <>
          <Typography.Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>
            系统内置字段
          </Typography.Text>
          <Form.Item name={['builtin', 'doc_type']} label="文档类型">
            <Input maxLength={maxValueLength} disabled={disabled} placeholder="如：制度 / 手册 / RFC" />
          </Form.Item>
          <Form.Item name={['builtin', 'source']} label="来源">
            <Input maxLength={maxValueLength} disabled={disabled} placeholder="如：财务部 / 架构委员会" />
          </Form.Item>
          <Form.Item name={['builtin', 'created_date']} label="创建日期">
            <DatePicker style={{ width: '100%' }} disabled={disabled} />
          </Form.Item>
          <Form.Item name={['builtin', 'effective_date']} label="生效日期">
            <DatePicker style={{ width: '100%' }} disabled={disabled} />
          </Form.Item>

          {schema && schema.fields.length > 0 && (
            <>
              <Typography.Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>
                知识库自定义字段
              </Typography.Text>
              {schema.fields.map((field) => (
                <Form.Item
                  key={field.key}
                  name={['metadata', field.key]}
                  label={field.label}
                  valuePropName={field.type === 'boolean' ? 'checked' : 'value'}
                  rules={
                    field.required
                      ? [{ required: true, message: `请填写 ${field.label}` }]
                      : undefined
                  }
                >
                  {renderCustomControl(field, maxValueLength, disabled)}
                </Form.Item>
              ))}
            </>
          )}
        </>
      )}
    </>
  );
}
