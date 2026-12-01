import { useQuery } from '@tanstack/react-query';
import { Alert, Card, Descriptions, Space, Spin, Tag, Typography } from 'antd';
import type { ReactElement } from 'react';
import { api, qk } from '@/api';
import { ErrorState, PageHeader } from '@/components';
import { formatBytes } from '@/utils/format';

function enabledTag(enabled: boolean): ReactElement {
  return <Tag color={enabled ? 'success' : 'default'}>{enabled ? '已启用' : '未启用'}</Tag>;
}

function valueOrDash(value: string | number | undefined): string | number {
  return value === undefined || value === '' ? '—' : value;
}

export default function AdminRuntimeConfigPage() {
  const configQuery = useQuery({
    queryKey: qk.admin.runtimeConfig,
    queryFn: () => api.adminApi.runtimeConfig(),
    staleTime: 60_000,
  });

  if (configQuery.isError) {
    return <ErrorState error={configQuery.error} onRetry={() => void configQuery.refetch()} />;
  }

  if (configQuery.isLoading || !configQuery.data) {
    return (
      <div style={{ padding: 48, textAlign: 'center' }}>
        <Spin />
      </div>
    );
  }

  const config = configQuery.data;

  return (
    <div>
      <PageHeader
        title="实例运行配置"
        subtitle="仅展示平台管理员可见的脱敏配置快照；修改环境变量后需要重启后端服务才能生效。"
      />

      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Alert
          type="info"
          showIcon
          title="安全说明"
          description="密码、Token、API Key、私有镜像凭证和完整内部连接串不会通过接口返回。"
        />

        <Card title="上传策略">
          <Descriptions bordered size="small" column={{ xs: 1, md: 2 }}>
            <Descriptions.Item label="正式单文件上限">
              {formatBytes(config.upload.max_file_bytes)}
            </Descriptions.Item>
            <Descriptions.Item label="旧单请求上限">
              {formatBytes(config.upload.legacy_max_file_bytes)}
            </Descriptions.Item>
            <Descriptions.Item label="断点续传">
              {enabledTag(config.upload.resumable)}
            </Descriptions.Item>
            <Descriptions.Item label="分片大小">
              {formatBytes(config.upload.part_bytes)}
            </Descriptions.Item>
            <Descriptions.Item label="单文件并行分片数">
              {config.upload.parallel_parts}
            </Descriptions.Item>
            <Descriptions.Item label="上传会话有效期">
              {config.upload.session_ttl_hours} 小时
            </Descriptions.Item>
            <Descriptions.Item label="单批文件数上限">
              {config.upload.max_files_per_batch}
            </Descriptions.Item>
            <Descriptions.Item label="同时处理上传数">
              {config.upload.max_concurrent_uploads}
            </Descriptions.Item>
          </Descriptions>
        </Card>

        <Card title="URL 导入安全策略">
          <Descriptions bordered size="small" column={{ xs: 1, md: 2 }}>
            <Descriptions.Item label="URL 导入">
              {enabledTag(config.url_import.enabled)}
            </Descriptions.Item>
            <Descriptions.Item label="SSRF 防护">
              {enabledTag(config.url_import.ssrf_protection)}
            </Descriptions.Item>
            <Descriptions.Item label="文件直链上限">
              {formatBytes(config.url_import.max_file_bytes)}
            </Descriptions.Item>
            <Descriptions.Item label="网页响应上限">
              {formatBytes(config.url_import.max_html_bytes)}
            </Descriptions.Item>
            <Descriptions.Item label="URL 最大长度">
              {config.url_import.max_url_length} 字节
            </Descriptions.Item>
            <Descriptions.Item label="抓取超时">
              {config.url_import.fetch_timeout_seconds} 秒
            </Descriptions.Item>
            <Descriptions.Item label="最大重定向次数">
              {config.url_import.max_redirects}
            </Descriptions.Item>
            <Descriptions.Item label="允许端口">
              {config.url_import.allowed_ports.join('、')}
            </Descriptions.Item>
          </Descriptions>
        </Card>

        <Card title="解析资源策略">
          <Descriptions bordered size="small" column={{ xs: 1, md: 2 }}>
            <Descriptions.Item label="Python gRPC 解析">
              {enabledTag(config.parser.grpc_enabled)}
            </Descriptions.Item>
            <Descriptions.Item label="OpenSandbox 沙盒解析">
              {enabledTag(config.parser.opensandbox_configured)}
            </Descriptions.Item>
            <Descriptions.Item label="沙盒协议">
              {valueOrDash(config.parser.opensandbox_protocol)}
            </Descriptions.Item>
            <Descriptions.Item label="解析镜像">
              <Typography.Text code>{valueOrDash(config.parser.opensandbox_image)}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="沙盒任务入口">
              <Typography.Text code>{valueOrDash(config.parser.opensandbox_task)}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="任务超时">
              {config.parser.opensandbox_timeout_seconds === undefined
                ? '—'
                : `${config.parser.opensandbox_timeout_seconds} 秒`}
            </Descriptions.Item>
            <Descriptions.Item label="沙盒内存">
              {config.parser.opensandbox_memory_mb === undefined
                ? '—'
                : `${config.parser.opensandbox_memory_mb} MB`}
            </Descriptions.Item>
            <Descriptions.Item label="沙盒 CPU">
              {valueOrDash(config.parser.opensandbox_cpu_count)}
            </Descriptions.Item>
          </Descriptions>
        </Card>

        <Card title="检索、存储与队列">
          <Descriptions bordered size="small" column={{ xs: 1, md: 2 }}>
            <Descriptions.Item label="BM25 检索">
              {enabledTag(config.search.bm25_enabled)}
            </Descriptions.Item>
            <Descriptions.Item label="BM25 物理索引">
              <Typography.Text code>{valueOrDash(config.search.bm25_index)}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="向量检索">
              {enabledTag(config.search.vector_enabled)}
            </Descriptions.Item>
            <Descriptions.Item label="知识图谱检索">
              {enabledTag(config.search.graph_enabled)}
            </Descriptions.Item>
            <Descriptions.Item label="对象存储客户端">
              {enabledTag(config.object_storage.configured)}
            </Descriptions.Item>
            <Descriptions.Item label="对象存储 TLS">
              {enabledTag(config.object_storage.tls)}
            </Descriptions.Item>
            <Descriptions.Item label="对象存储 Bucket">
              {valueOrDash(config.object_storage.bucket)}
            </Descriptions.Item>
            <Descriptions.Item label="对象存储区域">
              {valueOrDash(config.object_storage.region)}
            </Descriptions.Item>
            <Descriptions.Item label="Worker 并发数">
              {config.queue.concurrency}
            </Descriptions.Item>
            <Descriptions.Item label="已注册队列">
              {config.queue.names.length > 0 ? config.queue.names.join('、') : '—'}
            </Descriptions.Item>
          </Descriptions>
        </Card>
      </Space>
    </div>
  );
}
