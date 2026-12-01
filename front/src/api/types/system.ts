import type { McpTool } from './mcp';

export type FeatureFlag =
  | 'auth'
  | 'spaces'
  | 'members'
  | 'kb_crud'
  | 'upload'
  | 'text_import'
  | 'url_import'
  | 'versions'
  | 'reparse'
  | 'withdraw'
  | 'restore'
  | 'retry'
  | 'cancel'
  | 'chunk_edit'
  | 'chunk_toggle'
  | 'ir_preview'
  | 'pdf_preview'
  | 'batches'
  | 'metadata_schema'
  | 'search'
  | 'rerank'
  | 'graph'
  | 'mcp_tokens'
  | 'byok'
  | 'audit'
  | 'platform_admin'
  | 'password_reset'
  | 'invite_email';

export interface McpToolDef {
  name: McpTool;
  title: string;
  description: string;
  requires_graph?: boolean;
}

export interface Capabilities {
  upload: {
    max_file_bytes: number;
    resumable?: boolean; // 实例是否提供并行分片及断点续传。
    part_bytes?: number; // 上传分片的固定字节数。
    parallel_parts?: number; // 单文件可同时发送的分片数。
    allowed_extensions: string[];
    max_files_per_batch: number;
    max_concurrent_uploads: number;
  };
  text_import: { max_chars: number };
  url_import: {
    enabled: boolean; // 正式服务是否已开放 URL 导入。
    max_bytes: number; // 文件直链响应体字节上限。
    max_html_bytes?: number; // 静态网页响应体字节上限。
    max_url_length?: number; // 提交地址的 UTF-8 字节数上限。
  };
  metadata: {
    max_fields_per_kb: number;
    max_attrs_per_doc: number;
    max_value_length: number;
    max_tags_per_doc: number;
  };
  invitation: { expires_in_hours: number };
  password_policy: { min_length: number; require_classes: number };
  features: Record<FeatureFlag, boolean>;
  mcp: {
    tools: McpToolDef[];
    endpoint_url: string;
    max_rate_limit_per_minute: number;
    max_response_tokens: number;
  };
}
