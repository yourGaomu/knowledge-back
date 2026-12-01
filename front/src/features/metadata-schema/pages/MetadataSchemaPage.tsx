import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Descriptions,
  Form,
  Input,
  Modal,
  Select,
  Skeleton,
  Space,
  Switch,
  Table,
  Tag,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { api, qk } from '@/api';
import type { MetadataField, MetadataFieldInput, MetadataFieldType } from '@/api/types';
import { Can, EmptyState, ErrorState } from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentKb } from '@/hooks/useCurrentKb';
import { usePermission } from '@/hooks/usePermission';

export default function MetadataSchemaPage() {
  const { spaceId, kbId } = useCurrentKb();
  const { data: caps } = useCapabilities();
  const can = usePermission();
  const queryClient = useQueryClient();
  const { message } = AntdApp.useApp();

  const [modalOpen, setModalOpen] = useState(false);
  const [editingField, setEditingField] = useState<MetadataField | null>(null);
  const [form] = Form.useForm<MetadataFieldInput>();
  const watchType = Form.useWatch('type', form);

  const schemaQuery = useQuery({
    queryKey: qk.metadataFields(spaceId, kbId),
    queryFn: () => api.metadataApi.getSchema(spaceId, kbId),
    enabled: Boolean(spaceId && kbId && caps?.features.metadata_schema),
  });

  const saveMutation = useMutation({
    mutationFn: (fields: MetadataFieldInput[]) =>
      api.metadataApi.updateSchema(spaceId, kbId, {
        fields,
        expected_schema_version: schemaQuery.data!.version,
      }),
    onSuccess: () => {
      setModalOpen(false);
      setEditingField(null);
      message.success('元数据字段定义已保存');
      void queryClient.invalidateQueries({ queryKey: qk.metadataFields(spaceId, kbId) });
    },
    onError: (err) => message.error(err instanceof Error ? err.message : '保存失败'),
  });

  if (caps && !caps.features.metadata_schema) {
    return (
      <Card>
        <EmptyState description="当前后端模式未开放自定义元数据字段配置" />
      </Card>
    );
  }

  if (schemaQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 5 }} />;
  }
  if (schemaQuery.isError || !schemaQuery.data) {
    return <ErrorState error={schemaQuery.error} onRetry={() => void schemaQuery.refetch()} />;
  }

  const schema = schemaQuery.data;
  const maxFields = caps?.metadata.max_fields_per_kb ?? 20;
  const canEdit = can('schema.manage');

  const openCreate = () => {
    setEditingField(null);
    form.resetFields();
    form.setFieldsValue({ type: 'keyword', required: false, filterable: true });
    setModalOpen(true);
  };

  const openEdit = (field: MetadataField) => {
    setEditingField(field);
    form.setFieldsValue({
      key: field.key,
      label: field.label,
      type: field.type,
      required: field.required,
      filterable: field.filterable,
      description: field.description,
      enum_values: field.enum_values,
    });
    setModalOpen(true);
  };

  const handleSaveModal = (vals: MetadataFieldInput) => {
    const existing = schema.fields.map(({ created_at: _c, ...rest }) => rest);
    const next = editingField
      ? existing.map((f) => (f.key === editingField.key ? { ...f, ...vals } : f))
      : [...existing, vals];
    saveMutation.mutate(next);
  };

  const handleDelete = (key: string) => {
    const next = schema.fields
      .filter((f) => f.key !== key)
      .map(({ created_at: _c, ...rest }) => rest);
    saveMutation.mutate(next);
  };

  const columns: ColumnsType<MetadataField> = [
    {
      title: '字段键（key）',
      dataIndex: 'key',
      render: (k: string) => <span className="mk-mono">{k}</span>,
    },
    { title: '显示名', dataIndex: 'label' },
    {
      title: '类型',
      dataIndex: 'type',
      render: (tp: MetadataFieldType) => <Tag color="blue">{tp}</Tag>,
    },
    {
      title: '必填',
      dataIndex: 'required',
      render: (r: boolean) => (r ? <Tag color="orange">必填</Tag> : '否'),
    },
    {
      title: '检索过滤投影',
      dataIndex: 'filterable',
      render: (f: boolean) => (f ? <Tag color="success">已开启</Tag> : '仅存储'),
    },
    {
      title: '枚举值',
      dataIndex: 'enum_values',
      render: (vals?: string[]) =>
        vals && vals.length > 0 ? vals.map((v) => <Tag key={v}>{v}</Tag>) : '-',
    },
    ...(canEdit
      ? [
          {
            title: '操作',
            width: 120,
            render: (_: unknown, rec: MetadataField) => (
              <Space>
                <Button size="small" icon={<EditOutlined />} onClick={() => openEdit(rec)} />
                <Button
                  size="small"
                  danger
                  icon={<DeleteOutlined />}
                  onClick={() => handleDelete(rec.key)}
                />
              </Space>
            ),
          },
        ]
      : []),
  ];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Alert
        type="info"
        showIcon
        title="所有可过滤自定义字段均投影到 OpenSearch 受限 nested 类型化槽位，不会动态扩展顶层索引 mapping。"
      />

      <Card title="系统内置字段（只读）">
        <Descriptions size="small" column={2} bordered>
          {schema.builtin.map((b) => (
            <Descriptions.Item key={b.key} label={`${b.label} (${b.key})`}>
              <Tag>{b.type}</Tag>
            </Descriptions.Item>
          ))}
        </Descriptions>
      </Card>

      <Card
        title={`自定义元数据字段（${schema.fields.length} / ${maxFields}）`}
        extra={
          <Can perm="schema.manage">
            <Button
              type="primary"
              icon={<PlusOutlined />}
              disabled={schema.fields.length >= maxFields}
              onClick={openCreate}
            >
              新增字段
            </Button>
          </Can>
        }
      >
        <Table<MetadataField>
          rowKey="key"
          size="middle"
          dataSource={schema.fields}
          columns={columns}
          pagination={false}
          locale={{ emptyText: <EmptyState description="尚未定义自定义字段" /> }}
        />
      </Card>

      <Modal
        open={modalOpen}
        title={editingField ? `编辑字段：${editingField.key}` : '新增元数据字段'}
        onCancel={() => setModalOpen(false)}
        footer={null}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" onFinish={handleSaveModal}>
          <Form.Item
            name="key"
            label="字段标识（key，创建后不可修改）"
            rules={[
              { required: true, message: '请输入字段标识' },
              {
                pattern: /^[a-z][a-z0-9_]{0,39}$/,
                message: '小写字母开头，仅含小写字母、数字或下划线（≤40位）',
              },
              {
                validator: async (_, val: string | undefined) => {
                  if (!val || editingField) return;
                  if (schema.builtin.some((b) => b.key === val) || schema.fields.some((f) => f.key === val)) {
                    throw new Error('字段 key 与内置或已有字段重复');
                  }
                },
              },
            ]}
          >
            <Input disabled={Boolean(editingField)} placeholder="例如：department" />
          </Form.Item>
          <Form.Item name="label" label="显示名称" rules={[{ required: true, message: '请输入显示名称' }]}>
            <Input maxLength={50} placeholder="例如：适用部门" />
          </Form.Item>
          <Form.Item name="type" label="数据类型（创建后不可修改）">
            <Select
              disabled={Boolean(editingField)}
              options={[
                { value: 'keyword', label: 'keyword（文本/枚举）' },
                { value: 'number', label: 'number（数值）' },
                { value: 'date', label: 'date（YYYY-MM-DD）' },
                { value: 'boolean', label: 'boolean（布尔）' },
              ]}
            />
          </Form.Item>
          {watchType === 'keyword' && (
            <Form.Item name="enum_values" label="可选枚举值（留空表示自由文本）">
              <Select mode="tags" placeholder="输入选项后回车" />
            </Form.Item>
          )}
          <Form.Item name="required" label="必填" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="filterable" label="加入检索过滤投影" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={saveMutation.isPending}>
            保存
          </Button>
        </Form>
      </Modal>
    </Space>
  );
}
