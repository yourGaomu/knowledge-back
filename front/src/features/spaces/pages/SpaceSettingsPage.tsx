import { ReloadOutlined, SaveOutlined } from '@ant-design/icons';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Col,
  Form,
  Input,
  InputNumber,
  Row,
  Space,
  Spin,
  Typography,
} from 'antd';
import { useEffect, useState } from 'react';
import { ApiError, api, qk } from '@/api';
import { ErrorState, IdCopy, PageHeader } from '@/components';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { usePermission } from '@/hooks/usePermission';

interface BasicFormValues {
  name: string;
  description: string;
}

interface BudgetFormValues {
  tokens_per_day: number;
  calls_per_minute: number;
  concurrency: number;
}

export default function SpaceSettingsPage() {
  const { message } = AntdApp.useApp();
  const queryClient = useQueryClient();
  const { spaceId } = useCurrentSpace();
  const can = usePermission();
  const canWrite = can('space.update');

  const [basicForm] = Form.useForm<BasicFormValues>();
  const [budgetForm] = Form.useForm<BudgetFormValues>();
  const [staleConflict, setStaleConflict] = useState(false);

  const spaceQuery = useQuery({
    queryKey: qk.space(spaceId),
    queryFn: () => api.spacesApi.get(spaceId),
    enabled: Boolean(spaceId),
  });

  const settingsQuery = useQuery({
    queryKey: qk.spaceSettings(spaceId),
    queryFn: () => api.spacesApi.getSettings(spaceId),
    enabled: Boolean(spaceId),
  });

  useEffect(() => {
    if (spaceQuery.data) {
      basicForm.setFieldsValue({
        name: spaceQuery.data.name,
        description: spaceQuery.data.description ?? '',
      });
    }
  }, [basicForm, spaceQuery.data]);

  useEffect(() => {
    if (settingsQuery.data) {
      budgetForm.setFieldsValue(settingsQuery.data.graph_budget);
    }
  }, [budgetForm, settingsQuery.data]);

  const updateBasicMutation = useMutation({
    mutationFn: (values: BasicFormValues) =>
      api.spacesApi.update(spaceId, {
        name: values.name.trim(),
        description: values.description.trim(),
      }),
    onSuccess: async () => {
      message.success('空间基本信息已保存');
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: qk.space(spaceId) }),
        queryClient.invalidateQueries({ queryKey: qk.me }),
      ]);
    },
    onError: (err) => {
      message.error(err instanceof Error ? err.message : '保存基本信息失败');
    },
  });

  const updateBudgetMutation = useMutation({
    mutationFn: (values: BudgetFormValues) => {
      const version = settingsQuery.data?.version ?? 1;
      return api.spacesApi.updateSettings(spaceId, {
        expected_version: version,
        graph_budget: {
          tokens_per_day: values.tokens_per_day,
          calls_per_minute: values.calls_per_minute,
          concurrency: values.concurrency,
        },
      });
    },
    onSuccess: async () => {
      setStaleConflict(false);
      message.success('图谱预算配额已保存');
      await queryClient.invalidateQueries({ queryKey: qk.spaceSettings(spaceId) });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === 'stale_settings_version') {
        setStaleConflict(true);
        message.warning('空间设置已被其他成员修改，请重新加载后再提交');
        return;
      }
      message.error(err instanceof Error ? err.message : '保存图谱预算失败');
    },
  });

  if (spaceQuery.isError) {
    return <ErrorState error={spaceQuery.error} onRetry={() => void spaceQuery.refetch()} />;
  }
  if (settingsQuery.isError) {
    return <ErrorState error={settingsQuery.error} onRetry={() => void settingsQuery.refetch()} />;
  }

  const loading = spaceQuery.isLoading || settingsQuery.isLoading;

  return (
    <div>
      <PageHeader
        title="空间设置"
        subtitle="配置当前工作空间名称、描述与图谱抽取预算配额。"
        tags={spaceId ? <IdCopy value={spaceId} /> : undefined}
      />

      {loading ? (
        <div style={{ padding: 48, textAlign: 'center' }}>
          <Spin />
        </div>
      ) : (
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          {!canWrite && (
            <Alert
              type="info"
              showIcon
              title="当前角色仅支持查看空间设置"
              description="如需修改空间名称或图谱预算，请联系空间管理员或所有者。"
            />
          )}

          <Card title="基本信息">
            <Form
              form={basicForm}
              layout="vertical"
              style={{ maxWidth: 640 }}
              disabled={!canWrite}
              onFinish={(values) => updateBasicMutation.mutate(values)}
            >
              <Form.Item
                name="name"
                label="空间名称"
                rules={[
                  { required: true, message: '请输入空间名称' },
                  { min: 2, max: 60, message: '名称长度需在 2–60 字之间' },
                ]}
              >
                <Input maxLength={60} showCount />
              </Form.Item>
              <Form.Item name="description" label="空间说明">
                <Input.TextArea rows={3} maxLength={300} showCount />
              </Form.Item>
              {canWrite && (
                <Button
                  type="primary"
                  htmlType="submit"
                  icon={<SaveOutlined />}
                  loading={updateBasicMutation.isPending}
                >
                  保存基本信息
                </Button>
              )}
            </Form>
          </Card>

          <Card
            title="知识图谱抽取预算"
            extra={
              <Typography.Text type="secondary">
                配置版本 v{settingsQuery.data?.version ?? 1}
              </Typography.Text>
            }
          >
            {staleConflict && (
              <Alert
                type="warning"
                showIcon
                style={{ marginBottom: 16 }}
                title="检测到设置版本冲突"
                description="其他成员已更新过图谱预算配置，请刷新获取最新版本后再保存。"
                action={
                  <Button
                    size="small"
                    icon={<ReloadOutlined />}
                    onClick={() => {
                      setStaleConflict(false);
                      void settingsQuery.refetch();
                    }}
                  >
                    重新加载
                  </Button>
                }
              />
            )}

            <Form
              form={budgetForm}
              layout="vertical"
              style={{ maxWidth: 720 }}
              disabled={!canWrite}
              onFinish={(values) => updateBudgetMutation.mutate(values)}
            >
              <Row gutter={16}>
                <Col xs={24} sm={8}>
                  <Form.Item
                    name="tokens_per_day"
                    label="每日 Token 上限"
                    tooltip="超出后图谱抽取任务将自动进入 budget_exceeded 等待次日或人工调整配额"
                    rules={[{ required: true, message: '请填写每日 Token 上限' }]}
                  >
                    <InputNumber min={0} step={50000} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={24} sm={8}>
                  <Form.Item
                    name="calls_per_minute"
                    label="每分钟调用上限"
                    rules={[{ required: true, message: '请填写每分钟调用上限' }]}
                  >
                    <InputNumber min={1} max={1000} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={24} sm={8}>
                  <Form.Item
                    name="concurrency"
                    label="最大并发任务数"
                    rules={[{ required: true, message: '请填写并发上限' }]}
                  >
                    <InputNumber min={1} max={32} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>

              {canWrite && (
                <Button
                  type="primary"
                  htmlType="submit"
                  icon={<SaveOutlined />}
                  loading={updateBudgetMutation.isPending}
                >
                  保存图谱预算
                </Button>
              )}
            </Form>
          </Card>
        </Space>
      )}
    </div>
  );
}
