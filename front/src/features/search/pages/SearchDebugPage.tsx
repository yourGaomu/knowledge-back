import { ClearOutlined, SearchOutlined } from '@ant-design/icons';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  Alert,
  App as AntdApp,
  Button,
  Card,
  Checkbox,
  Col,
  Collapse,
  Descriptions,
  Empty,
  Input,
  InputNumber,
  Radio,
  Row,
  Select,
  Space,
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { Link, useParams } from 'react-router';
import { api, apiMode, qk } from '@/api';
import type { MetadataFilter, SearchHit, SearchRequest, SearchResponse } from '@/api/types';
import { ErrorState, LocatorBadge, MetadataFilterBuilder, PageHeader } from '@/components';
import { ChunkDrawer } from '@/features/chunks/components/ChunkDrawer';
import { PreviewDrawer } from '@/features/preview/components/PreviewDrawer';
import { useCapabilities } from '@/hooks/useCapabilities';
import { useCurrentSpace } from '@/hooks/useCurrentSpace';
import { t } from '@/locales/zh-CN';
import { formatDurationMs } from '@/utils/format';

const bm25Only = apiMode === 'real';

function renderHighlightedText(text: string, highlights: Array<[number, number]>): ReactNode {
  if (!highlights || highlights.length === 0) {
    return text;
  }
  const sorted = [...highlights]
    .filter(([s, e]) => s >= 0 && e > s && s < text.length)
    .sort((a, b) => a[0] - b[0]);

  const nodes: ReactNode[] = [];
  let cursor = 0;
  sorted.forEach(([start, end], idx) => {
    const safeStart = Math.max(cursor, start);
    const safeEnd = Math.min(text.length, end);
    if (safeStart >= safeEnd) return;
    if (safeStart > cursor) {
      nodes.push(text.slice(cursor, safeStart));
    }
    nodes.push(
      <mark key={`${idx}-${safeStart}`} className="mk-search-mark">
        {text.slice(safeStart, safeEnd)}
      </mark>,
    );
    cursor = safeEnd;
  });
  if (cursor < text.length) {
    nodes.push(text.slice(cursor));
  }
  return nodes;
}

export default function SearchDebugPage() {
  const { spaceId } = useCurrentSpace();
  const { kbId: routeKbId } = useParams();
  return (
    <ScopedSearch key={`${spaceId}:${routeKbId ?? ''}`} spaceId={spaceId} routeKbId={routeKbId} />
  );
}

function ScopedSearch({ spaceId, routeKbId }: { spaceId: string; routeKbId?: string }) {
  const { message } = AntdApp.useApp();
  const { data: caps } = useCapabilities();

  const [selectedKbs, setSelectedKbs] = useState<string[]>(routeKbId ? [routeKbId] : []);
  const [queryText, setQueryText] = useState('');
  const [topK, setTopK] = useState(10);
  const [channels, setChannels] = useState({ bm25: true, vector: true, graph: true });
  const [rerank, setRerank] = useState<'auto' | 'off'>('auto');
  const [tagsAny, setTagsAny] = useState<string[]>([]);
  const [metaFilters, setMetaFilters] = useState<MetadataFilter[]>([]);
  const [history, setHistory] = useState<string[]>([]);
  const [chunkDrawerState, setChunkDrawerState] = useState<{
    open: boolean;
    kbId: string;
    chunkId: string;
  } | null>(null);
  const [previewState, setPreviewState] = useState<{
    open: boolean;
    kbId: string;
    versionId: string;
    title: string;
    locator: SearchHit['locator'];
  } | null>(null);

  useEffect(() => {
    if (routeKbId) {
      setSelectedKbs([routeKbId]);
    }
  }, [routeKbId]);

  const kbsQuery = useQuery({
    queryKey: qk.kbs(spaceId, { status: 'active', page_size: 100 }),
    queryFn: () => api.kbApi.list(spaceId, { status: 'active', page_size: 100 }),
    enabled: Boolean(spaceId && !(bm25Only && routeKbId)),
  });
  const routeKbQuery = useQuery({
    queryKey: qk.kb(spaceId, routeKbId ?? ''),
    queryFn: () => api.kbApi.get(spaceId, routeKbId!),
    enabled: Boolean(bm25Only && spaceId && routeKbId),
  });

  const activeKbs = useMemo(
    () =>
      (bm25Only && routeKbId
        ? routeKbQuery.data
          ? [routeKbQuery.data]
          : []
        : (kbsQuery.data?.items ?? [])
      ).filter(
        (kb) =>
          kb.access.can_read_content &&
          (!bm25Only || (kb.status === 'active' && kb.channels.bm25 && !kb.channels.vector)),
      ),
    [kbsQuery.data?.items, routeKbId, routeKbQuery.data],
  );

  useEffect(() => {
    if (!routeKbId && selectedKbs.length === 0 && activeKbs.length > 0) {
      setSelectedKbs([activeKbs[0]!.id]);
    }
  }, [activeKbs, routeKbId, selectedKbs.length]);

  const singleKbId = selectedKbs.length === 1 ? selectedKbs[0] : undefined;
  const schemaQuery = useQuery({
    queryKey: qk.metadataFields(spaceId, singleKbId ?? ''),
    queryFn: () => api.metadataApi.getSchema(spaceId, singleKbId!),
    enabled: Boolean(singleKbId && caps?.features.metadata_schema),
  });

  const selectedKbObjs = activeKbs.filter((k) => selectedKbs.includes(k.id));
  const anyGraphEnabled = selectedKbObjs.some((k) => k.channels.graph);

  const searchMutation = useMutation({
    mutationFn: (req: SearchRequest) => api.searchApi.debug(spaceId, req),
    onError: (err) => message.error(err instanceof Error ? err.message : '检索失败'),
    gcTime: 0,
  });
  const selectionValid =
    selectedKbs.length > 0 &&
    selectedKbs.length <= 20 &&
    selectedKbs.every((id) => activeKbs.some((kb) => kb.id === id));
  const lastResult: SearchResponse | undefined = selectionValid ? searchMutation.data : undefined;

  const handleSearch = (overrideQuery?: string) => {
    const q = (overrideQuery ?? queryText).trim();
    if (!q) {
      message.warning('请输入查询语句');
      return;
    }
    if (selectedKbs.length === 0) {
      message.warning('请至少选择一个知识库');
      return;
    }
    if (bm25Only && !selectionValid) {
      message.warning(t.search.invalidKB);
      return;
    }
    if (!bm25Only && !channels.bm25 && !channels.vector && !channels.graph) {
      message.warning('请至少开启一个召回通道');
      return;
    }
    const nextHistory = [q, ...history.filter((h) => h !== q)].slice(0, 20);
    setHistory(nextHistory);

    searchMutation.mutate({
      kb_ids: selectedKbs,
      query: q,
      top_k: topK,
      channels: bm25Only ? { bm25: true, vector: false, graph: false } : channels,
      rerank: bm25Only ? 'off' : rerank,
      filters:
        !bm25Only && (tagsAny.length > 0 || metaFilters.length > 0)
          ? {
              tags_any: tagsAny.length > 0 ? tagsAny : undefined,
              metadata: singleKbId && metaFilters.length > 0 ? metaFilters : undefined,
            }
          : undefined,
      debug: true,
    });
  };

  const diag = lastResult?.diagnostics;

  const channelCompareRows = useMemo(() => {
    if (!diag?.channel_results) return [];
    const map = new Map<
      string,
      { chunk_id: string; bm25?: number; vector?: number; graph?: number }
    >();
    const fill = (ch: 'bm25' | 'vector' | 'graph') => {
      for (const item of diag.channel_results?.[ch] ?? []) {
        const row = map.get(item.chunk_id) ?? { chunk_id: item.chunk_id };
        row[ch] = item.rank;
        map.set(item.chunk_id, row);
      }
    };
    fill('bm25');
    fill('vector');
    fill('graph');
    return Array.from(map.values());
  }, [diag]);

  if (caps && !caps.features.search) {
    return (
      <Card>
        <Empty description={t.search.unavailable} />
      </Card>
    );
  }

  const hitsNode = (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      {diag?.degraded && diag.degraded.length > 0 && (
        <Alert
          type="warning"
          showIcon
          title="检测到检索通道降级"
          description={diag.degraded.map((d) => `${d.channel}: ${d.message}`).join('；')}
        />
      )}
      {diag?.truncated && (
        <Alert type="info" showIcon title="结果受响应大小上限截断，部分低分片段未完整返回。" />
      )}
      {diag?.retried_due_to_publish_switch && (
        <Alert
          type="info"
          showIcon
          title="检索期间检测到知识库版本发布切换，已自动以最新已发布版本重试。"
        />
      )}

      {searchMutation.isError && (
        <ErrorState error={searchMutation.error} onRetry={() => handleSearch()} />
      )}

      {!lastResult ? (
        <Card>
          <Empty description="输入查询语句并按 Ctrl/⌘ + Enter 调试多通道混合召回效果" />
        </Card>
      ) : lastResult.hits.length === 0 ? (
        <Card>
          <Empty description="未命中任何符合条件的切片" />
        </Card>
      ) : (
        <div className="mk-stagger" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {lastResult.hits.slice(0, 50).map((hit) => (
            <Card key={hit.chunk_id} size="small" className="mk-hit-card">
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    flexWrap: 'wrap',
                    gap: 8,
                  }}
                >
                  <Space wrap>
                    <Tag color="geekblue">#{hit.rank}</Tag>
                    <Link to={`/s/${spaceId}/kb/${hit.kb_id}/documents/${hit.document_id}`}>
                      <strong>{hit.document_title}</strong>
                    </Link>
                    <Tag>v{hit.version_number}</Tag>
                    <LocatorBadge
                      locator={hit.locator}
                      headingPath={hit.heading_path}
                      onClick={() =>
                        setPreviewState({
                          open: true,
                          kbId: hit.kb_id,
                          versionId: hit.version_id,
                          title: hit.document_title,
                          locator: hit.locator,
                        })
                      }
                    />
                  </Space>
                  <Space>
                    <Tag color="blue">
                      {bm25Only ? t.search.keywordScore : '融合分'} {hit.score.fused.toFixed(4)}
                    </Tag>
                    {hit.score.rerank !== null && hit.score.rerank !== undefined && (
                      <Tag color="purple">重排分 {hit.score.rerank.toFixed(4)}</Tag>
                    )}
                  </Space>
                </div>

                <Space size={6} wrap>
                  {hit.channels.bm25 && (
                    <Tag>
                      BM25 #{hit.channels.bm25.rank} ({hit.channels.bm25.score})
                    </Tag>
                  )}
                  {hit.channels.vector && (
                    <Tag>
                      向量 #{hit.channels.vector.rank} ({hit.channels.vector.score})
                    </Tag>
                  )}
                  {hit.channels.graph && (
                    <Tag color="cyan">图谱 (via: {hit.channels.graph.via_entities.join('、')})</Tag>
                  )}
                </Space>

                <Typography.Paragraph style={{ marginBottom: 0, whiteSpace: 'pre-wrap' }}>
                  {renderHighlightedText(hit.text, hit.highlights)}
                </Typography.Paragraph>

                <Space size={8}>
                  {!bm25Only && (
                    <Button
                      size="small"
                      onClick={() =>
                        setChunkDrawerState({ open: true, kbId: hit.kb_id, chunkId: hit.chunk_id })
                      }
                    >
                      查看邻接上下文
                    </Button>
                  )}
                  <Button
                    size="small"
                    type="link"
                    onClick={() =>
                      setPreviewState({
                        open: true,
                        kbId: hit.kb_id,
                        versionId: hit.version_id,
                        title: hit.document_title,
                        locator: hit.locator,
                      })
                    }
                  >
                    打开原文定位
                  </Button>
                </Space>
              </Space>
            </Card>
          ))}
        </div>
      )}
    </Space>
  );

  const diagnosticsNode = !diag ? (
    <Empty description="运行一次检索后展示详细通道诊断" />
  ) : (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions size="small" column={1} bordered>
        <Descriptions.Item label="Request ID">
          <span className="mk-mono">{lastResult?.request_id}</span>
        </Descriptions.Item>
        <Descriptions.Item label="读取发布序号">
          {Object.entries(diag.published_seq)
            .map(([k, seq]) => `${k}: #${seq}`)
            .join(', ')}
        </Descriptions.Item>
        <Descriptions.Item label="总耗时">
          {formatDurationMs(diag.timings_ms.total)}
        </Descriptions.Item>
        <Descriptions.Item label="候选漏斗">
          {bm25Only
            ? t.search.keywordCandidates(diag.candidates.bm25 ?? 0, diag.candidates.returned)
            : `BM25(${diag.candidates.bm25 ?? 0}) / 向量(${diag.candidates.vector ?? 0}) / 图谱(${diag.candidates.graph ?? 0}) → 融合(${diag.candidates.after_fusion}) → 返回(${diag.candidates.returned})`}
        </Descriptions.Item>
        <Descriptions.Item label="Rerank 状态">
          {diag.rerank?.status ?? 'not_configured'}
        </Descriptions.Item>
      </Descriptions>

      {diag.graph && (
        <Card size="small" title="图谱匹配与 Hub 拦截">
          <Space direction="vertical" size={6} style={{ width: '100%' }}>
            <div>
              <Typography.Text type="secondary">命中实体：</Typography.Text>
              {diag.graph.matched_entities.length === 0 ? (
                '无'
              ) : (
                <Space wrap size={4}>
                  {diag.graph.matched_entities.map((e) => (
                    <Tag key={e.id} color="cyan">
                      {e.matched_text} → {e.name} ({e.type})
                    </Tag>
                  ))}
                </Space>
              )}
            </div>
            {diag.graph.skipped_hubs.length > 0 && (
              <Alert
                type="warning"
                showIcon
                title={`已跳过 ${diag.graph.skipped_hubs.length} 个高连接度 Hub 节点：${diag.graph.skipped_hubs.map((h) => `${h.name}(度${h.degree})`).join('、')}`}
              />
            )}
          </Space>
        </Card>
      )}

      {channelCompareRows.length > 0 && (
        <Table
          size="small"
          rowKey="chunk_id"
          pagination={false}
          dataSource={channelCompareRows}
          columns={[
            {
              title: 'Chunk ID',
              dataIndex: 'chunk_id',
              render: (v: string) => <span className="mk-mono">{v.slice(-10)}</span>,
            },
            { title: 'BM25', dataIndex: 'bm25', render: (v?: number) => (v ? `#${v}` : '-') },
            { title: '向量', dataIndex: 'vector', render: (v?: number) => (v ? `#${v}` : '-') },
            { title: '图谱', dataIndex: 'graph', render: (v?: number) => (v ? `#${v}` : '-') },
          ]}
        />
      )}
    </Space>
  );

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {!routeKbId && (
        <PageHeader
          title="空间检索调试"
          subtitle={
            bm25Only
              ? undefined
              : '并行测试 BM25 关键词、向量召回与有界知识图谱扩展的 Go-RRF 融合结果'
          }
        />
      )}

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={7}>
          <Card title="查询参数">
            <Space direction="vertical" size={12} style={{ width: '100%' }}>
              <div>
                <Typography.Text strong>目标知识库</Typography.Text>
                <Select
                  mode="multiple"
                  style={{ width: '100%', marginTop: 4 }}
                  disabled={Boolean(routeKbId)}
                  value={selectedKbs}
                  maxCount={20}
                  notFoundContent={bm25Only ? t.search.noEligibleKB : undefined}
                  onChange={(ids) => {
                    setSelectedKbs(ids);
                    setPreviewState(null);
                    setChunkDrawerState(null);
                    searchMutation.reset();
                  }}
                  options={activeKbs.map((k) => ({ value: k.id, label: k.name }))}
                />
              </div>

              <div>
                <Typography.Text strong>查询语句（Ctrl/⌘ + Enter 提交）</Typography.Text>
                <Input.TextArea
                  rows={4}
                  maxLength={1000}
                  style={{ marginTop: 4 }}
                  placeholder={t.search.queryPlaceholder}
                  value={queryText}
                  onChange={(e) => setQueryText(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                      e.preventDefault();
                      handleSearch();
                    }
                  }}
                />
              </div>

              {bm25Only ? (
                <Typography.Text type="secondary">{t.search.keywords}</Typography.Text>
              ) : (
                <div>
                  <Typography.Text strong>召回通道</Typography.Text>
                  <div style={{ marginTop: 6 }}>
                    <Space direction="vertical" size={4}>
                      <Checkbox
                        checked={channels.bm25}
                        onChange={(e) => setChannels((c) => ({ ...c, bm25: e.target.checked }))}
                      >
                        BM25 关键词
                      </Checkbox>
                      <Checkbox
                        checked={channels.vector}
                        onChange={(e) => setChannels((c) => ({ ...c, vector: e.target.checked }))}
                      >
                        向量检索
                      </Checkbox>
                      <Checkbox
                        checked={channels.graph}
                        onChange={(e) => setChannels((c) => ({ ...c, graph: e.target.checked }))}
                      >
                        图谱扩展{' '}
                        {!anyGraphEnabled && (
                          <Typography.Text type="secondary">（所选库未开启）</Typography.Text>
                        )}
                      </Checkbox>
                    </Space>
                  </div>
                </div>
              )}

              <Space>
                <span>Top-K：</span>
                <InputNumber min={1} max={50} value={topK} onChange={(v) => setTopK(v ?? 10)} />
                {!bm25Only && (
                  <>
                    <span>Rerank：</span>
                    <Radio.Group
                      size="small"
                      value={rerank}
                      onChange={(e) => setRerank(e.target.value)}
                    >
                      <Radio.Button value="auto">自动</Radio.Button>
                      <Radio.Button value="off">关闭</Radio.Button>
                    </Radio.Group>
                  </>
                )}
              </Space>

              {!bm25Only && (
                <Collapse
                  size="small"
                  items={[
                    {
                      key: 'filters',
                      label: '标签与元数据过滤',
                      children: (
                        <Space direction="vertical" size={10} style={{ width: '100%' }}>
                          <Select
                            mode="tags"
                            style={{ width: '100%' }}
                            placeholder="按标签过滤（回车）"
                            value={tagsAny}
                            onChange={setTagsAny}
                          />
                          {singleKbId && schemaQuery.data ? (
                            <MetadataFilterBuilder
                              schema={schemaQuery.data}
                              value={metaFilters}
                              onChange={setMetaFilters}
                            />
                          ) : (
                            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                              仅选中单个知识库时支持自定义元数据字段过滤
                            </Typography.Text>
                          )}
                        </Space>
                      ),
                    },
                  ]}
                />
              )}

              <Button
                type="primary"
                icon={<SearchOutlined />}
                block
                disabled={bm25Only && !selectionValid}
                loading={searchMutation.isPending}
                onClick={() => handleSearch()}
              >
                执行检索调试
              </Button>

              {history.length > 0 && (
                <div>
                  <div
                    style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}
                  >
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      最近查询（当前会话）
                    </Typography.Text>
                    <Button
                      size="small"
                      type="text"
                      icon={<ClearOutlined />}
                      onClick={() => {
                        setHistory([]);
                      }}
                    >
                      清空
                    </Button>
                  </div>
                  <Space size={4} wrap>
                    {history.map((item) => (
                      <Tag
                        key={item}
                        style={{ cursor: 'pointer' }}
                        onClick={() => {
                          setQueryText(item);
                          handleSearch(item);
                        }}
                      >
                        {item.slice(0, 18)}
                      </Tag>
                    ))}
                  </Space>
                </div>
              )}
            </Space>
          </Card>
        </Col>

        <Col xs={24} lg={17}>
          <Card>
            <Tabs
              defaultActiveKey="hits"
              items={[
                {
                  key: 'hits',
                  label: `命中结果（${lastResult?.hits.length ?? 0}）`,
                  children: hitsNode,
                },
                {
                  key: 'diag',
                  label: '召回通道诊断',
                  children: diagnosticsNode,
                },
              ]}
            />
          </Card>
        </Col>
      </Row>

      {chunkDrawerState && (
        <ChunkDrawer
          open={chunkDrawerState.open}
          spaceId={spaceId}
          kbId={chunkDrawerState.kbId}
          chunkId={chunkDrawerState.chunkId}
          initialTab="context"
          onClose={() => setChunkDrawerState(null)}
        />
      )}

      {previewState && selectionValid && (
        <PreviewDrawer
          open={previewState.open}
          spaceId={spaceId}
          kbId={previewState.kbId}
          versionId={previewState.versionId}
          documentTitle={previewState.title}
          locator={previewState.locator}
          onClose={() => setPreviewState(null)}
        />
      )}
    </Space>
  );
}
