import { t } from '@/locales/zh-CN';
import type { StageName } from '@/api/types';

export interface StatusMeta {
  label: string;
  color: string;
  icon?: 'clock' | 'sync' | 'check' | 'close' | 'minus';
}

export type StatusKind =
  | 'processing'
  | 'publish'
  | 'graph'
  | 'sync'
  | 'kb'
  | 'batch'
  | 'batch_item'
  | 'role'
  | 'mcp'
  | 'credential'
  | 'endpoint_category'
  | 'audit_result'
  | 'health'
  | 'invitation'
  | 'chunk';

export const STATUS_MAPS: Record<StatusKind, Record<string, StatusMeta>> = {
  processing: {
    queued: { label: t.status.processing.queued, color: 'default', icon: 'clock' },
    processing: { label: t.status.processing.processing, color: 'processing', icon: 'sync' },
    indexing: { label: t.status.processing.indexing, color: 'processing', icon: 'sync' },
    completed: { label: t.status.processing.completed, color: 'success', icon: 'check' },
    failed: { label: t.status.processing.failed, color: 'error', icon: 'close' },
    cancelled: { label: t.status.processing.cancelled, color: 'default', icon: 'minus' },
  },
  publish: {
    pending: { label: t.status.publish.pending, color: 'default' },
    publishing: { label: t.status.publish.publishing, color: 'processing', icon: 'sync' },
    published: { label: t.status.publish.published, color: 'success', icon: 'check' },
    superseded: { label: t.status.publish.superseded, color: 'default' },
    withdrawn: { label: t.status.publish.withdrawn, color: 'warning' },
    discarded: { label: t.status.publish.discarded, color: 'default' },
  },
  graph: {
    disabled: { label: t.status.graph.disabled, color: 'default' },
    pending: { label: t.status.graph.pending, color: 'default' },
    running: { label: t.status.graph.running, color: 'processing', icon: 'sync' },
    ready: { label: t.status.graph.ready, color: 'success', icon: 'check' },
    failed: { label: t.status.graph.failed, color: 'error', icon: 'close' },
    budget_exceeded: { label: t.status.graph.budget_exceeded, color: 'warning' },
  },
  sync: {
    synced: { label: t.status.sync.synced, color: 'success' },
    pending: { label: t.status.sync.pending, color: 'processing', icon: 'sync' },
    failed: { label: t.status.sync.failed, color: 'error' },
    'n/a': { label: t.status.sync['n/a'], color: 'default' },
  },
  kb: {
    active: { label: '正常', color: 'success' },
    archived: { label: '已归档', color: 'default' },
    deleting: { label: '删除中', color: 'warning' },
  },
  batch: {
    open: { label: '提交中', color: 'processing', icon: 'sync' },
    running: { label: '处理中', color: 'processing', icon: 'sync' },
    completed: { label: '已完成', color: 'success', icon: 'check' },
    completed_with_errors: { label: '部分失败', color: 'warning' },
    cancelled: { label: '已取消', color: 'default' },
  },
  batch_item: {
    pending: { label: '等待', color: 'default' },
    queued: { label: '排队中', color: 'default' },
    processing: { label: '处理中', color: 'processing', icon: 'sync' },
    succeeded: { label: '成功', color: 'success' },
    failed: { label: '失败', color: 'error' },
    skipped_duplicate: { label: '重复已跳过', color: 'warning' },
    cancelled: { label: '已取消', color: 'default' },
  },
  role: {
    owner: { label: '所有者', color: 'gold' },
    admin: { label: '管理员', color: 'blue' },
    editor: { label: '编辑者', color: 'green' },
    viewer: { label: '查看者', color: 'default' },
  },
  mcp: {
    active: { label: '有效', color: 'success' },
    revoked: { label: '已吊销', color: 'default' },
    expired: { label: '已过期', color: 'warning' },
  },
  credential: {
    active: { label: '可用', color: 'success' },
    invalid: { label: '验证失败', color: 'error' },
    revoked: { label: '已吊销', color: 'default' },
  },
  endpoint_category: {
    external: { label: '外部', color: 'orange' },
    internal: { label: '企业内网', color: 'cyan' },
  },
  audit_result: {
    success: { label: '成功', color: 'success' },
    denied: { label: '拒绝', color: 'warning' },
    failed: { label: '失败', color: 'error' },
  },
  health: {
    ok: { label: '正常', color: 'success' },
    degraded: { label: '降级', color: 'warning' },
    down: { label: '不可用', color: 'error' },
    unknown: { label: '未知', color: 'default' },
  },
  invitation: {
    pending: { label: '待接受', color: 'processing' },
    accepted: { label: '已接受', color: 'success' },
    revoked: { label: '已吊销', color: 'default' },
    expired: { label: '已过期', color: 'warning' },
  },
  chunk: {
    enabled: { label: '启用', color: 'success' },
    disabled: { label: '已停用', color: 'default' },
  },
};

export const STAGE_LABELS: Record<StageName, string> = t.status.stage;
