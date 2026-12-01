import { useQuery } from '@tanstack/react-query';
import { Alert, Card, Checkbox, List, Skeleton, Space, Table, Tag, Typography } from 'antd';
import { useMemo, useState } from 'react';
import { Link, useParams } from 'react-router';
import { api, qk } from '@/api';
import type { Entity, Evidence, Relation } from '@/api/types';
import { ErrorState, LocatorBadge, PageHeader } from '@/components';
import { PreviewDrawer } from '@/features/preview/components/PreviewDrawer';
import { KnowledgeGraphCanvas } from '../components/KnowledgeGraphCanvas';

export default function EntityDetailPage() {
  const { spaceId = '', kbId = '', entityId = '' } = useParams();
  const [showInvalid, setShowInvalid] = useState(false);
  const [previewState, setPreviewState] = useState<{
    open: boolean;
    versionId: string;
    title: string;
    locator: Evidence['locator'];
  } | null>(null);

  const entityQuery = useQuery({
    queryKey: qk.entity(spaceId, kbId, entityId),
    queryFn: () => api.graphApi.entity(spaceId, kbId, entityId),
    enabled: Boolean(spaceId && kbId && entityId),
  });

  const egoEntities = useMemo<Entity[]>(() => {
    const ent = entityQuery.data;
    if (!ent) return [];
    const map = new Map<string, Entity>();
    map.set(ent.id, ent);
    for (const rel of ent.top_relations) {
      const peer = rel.source.id === ent.id ? rel.target : rel.source;
      if (!map.has(peer.id)) {
        map.set(peer.id, {
          id: peer.id,
          kb_id: kbId,
          name: peer.name,
          type: peer.type,
          normalized_name: peer.name.toLowerCase(),
          aliases: [],
          degree: Math.max(1, rel.evidence_count),
          evidence_count: rel.evidence_count,
          is_hub: false,
          updated_at: ent.updated_at,
        });
      }
    }
    return Array.from(map.values());
  }, [entityQuery.data, kbId]);

  if (entityQuery.isLoading) {
    return <Skeleton active paragraph={{ rows: 6 }} />;
  }
  if (entityQuery.isError || !entityQuery.data) {
    return <ErrorState error={entityQuery.error} onRetry={() => void entityQuery.refetch()} />;
  }

  const ent = entityQuery.data;
  const evidenceList = showInvalid ? ent.evidence : ent.evidence.filter((e) => e.valid);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <PageHeader
        title={ent.name}
        backTo={`/s/${spaceId}/kb/${kbId}/graph`}
        tags={
          <Space>
            <Tag color="blue">{ent.type}</Tag>
            {ent.is_hub && <Tag color="error">Hub 高连接度节点</Tag>}
          </Space>
        }
        subtitle={
          <Space wrap>
            <span>
              规范名：<span className="mk-mono">{ent.normalized_name}</span>
            </span>
            {ent.aliases.length > 0 && <span>别名：{ent.aliases.join('、')}</span>}
          </Space>
        }
      />

      {ent.is_hub && (
        <Alert
          type="warning"
          showIcon
          title={`该实体度数（${ent.degree}）较高，检索扩展若超过知识库最大度数上限将自动跳过以防止全图扩散。`}
        />
      )}

      {egoEntities.length > 0 && (
        <KnowledgeGraphCanvas
          spaceId={spaceId}
          kbId={kbId}
          entities={egoEntities}
          relations={ent.top_relations}
          compact
          initialFocusEntityId={ent.id}
          onOpenPreview={(payload) => setPreviewState({ open: true, ...payload })}
        />
      )}

      <Card title="关联关系">
        <Table<Relation>
          rowKey="id"
          size="small"
          pagination={false}
          dataSource={ent.top_relations}
          columns={[
            {
              title: '源实体',
              render: (_, r) => (
                <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${r.source.id}`}>
                  {r.source.name}
                </Link>
              ),
            },
            { title: '关系', dataIndex: 'type', render: (typeStr: string) => <Tag color="blue">{typeStr}</Tag> },
            {
              title: '目标实体',
              render: (_, r) => (
                <Link to={`/s/${spaceId}/kb/${kbId}/graph/entities/${r.target.id}`}>
                  {r.target.name}
                </Link>
              ),
            },
            { title: '证据数', dataIndex: 'evidence_count' },
          ]}
        />
      </Card>

      <Card
        title="来源原文证据"
        extra={
          <Checkbox checked={showInvalid} onChange={(e) => setShowInvalid(e.target.checked)}>
            显示已失效历史证据（仅供诊断）
          </Checkbox>
        }
      >
        <List
          dataSource={evidenceList}
          locale={{ emptyText: '暂无有效来源证据' }}
          renderItem={(ev) => (
            <List.Item className="mk-list-row" style={{ opacity: ev.valid ? 1 : 0.55 }}>
              <Space direction="vertical" size={6} style={{ width: '100%' }}>
                <Space wrap>
                  <Link to={`/s/${spaceId}/kb/${kbId}/documents/${ev.document_id}`}>
                    <strong>{ev.document_title}</strong>
                  </Link>
                  <LocatorBadge
                    locator={ev.locator}
                    onClick={() =>
                      setPreviewState({
                        open: true,
                        versionId: ev.version_id,
                        title: ev.document_title,
                        locator: ev.locator,
                      })
                    }
                  />
                  <Tag>{ev.extractor.kind === 'llm' ? `LLM (${ev.extractor.model_id ?? ''})` : '规则抽取'}</Tag>
                  {!ev.valid && <Tag>已失效（原切片停用或已换版）</Tag>}
                </Space>
                <Typography.Paragraph style={{ marginBottom: 0 }}>{ev.text}</Typography.Paragraph>
              </Space>
            </List.Item>
          )}
        />
      </Card>

      {previewState && (
        <PreviewDrawer
          open={previewState.open}
          spaceId={spaceId}
          kbId={kbId}
          versionId={previewState.versionId}
          documentTitle={previewState.title}
          locator={previewState.locator}
          onClose={() => setPreviewState(null)}
        />
      )}
    </Space>
  );
}
