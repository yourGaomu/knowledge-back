import {
  ArrowRightOutlined,
  CloudServerOutlined,
  CopyOutlined,
  DownOutlined,
  LockOutlined,
  PlayCircleFilled,
  ReloadOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons';
import { App as AntdApp, Col, Row, Space, Typography } from 'antd';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { BrandMark } from '@/components/brand/BrandMark';
import { t } from '@/locales/zh-CN';
import { useSessionStore } from '@/stores/session';
import { RetroDesktopShowcase } from '../components/RetroDesktopShowcase';
import { WireframeCubeCanvas } from '../components/WireframeCubeCanvas';
import './LandingPage.css';

const STREAM_LINES = [
  '$ mcp call search_knowledge --kb "制度库"',
  'Connecting Streamable HTTP -> /mcp [seq #18]',
  '{',
  '  "published_seq": 18,',
  '  "latency_ms": 42,',
  '  "hit_1": {',
  '    "doc": "员工差旅与报销制度.pdf",',
  '    "locator": "v2 · 第 1 页 (bbox 120,410)",',
  '    "channels": ["bm25#1", "vec#2", "kg#1"],',
  '    "rrf": 0.0482',
  '  }',
  '}',
];

const MCP_CONFIG = `{
  "mcpServers": {
    "myai-knowledge": {
      "transport": "streamable-http",
      "url": "https://knowledge.example.internal/mcp",
      "headers": {
        "Authorization": "Bearer mk_mcp_live_xxxxxxxx"
      }
    }
  }
}`;

const MCP_TOOLS = [
  {
    name: 'search_knowledge',
    desc: 'OpenSearch 双索引 + 有界图谱混合召回，带页/行精准定位与降级标识',
    payload: `// POST /mcp (search_knowledge)\n{\n  "kb_ids": ["kb-employee-handbook"],\n  "query": "差旅费报销超过 3000 元需要谁审批",\n  "channels": ["bm25", "vector", "graph"],\n  "rerank": true\n}`,
  },
  {
    name: 'list_knowledge_bases',
    desc: '列出令牌授权范围内的知识库及可过滤元数据字段 Schema',
    payload: `// POST /mcp (list_knowledge_bases)\n{\n  "space_scope": "bound_to_token"\n}\n// => 返回 authorized KBs, published_seq 与 schema`,
  },
  {
    name: 'read_source',
    desc: '读取生效版本文档切片正文、标题路径及位置边界',
    payload: `// POST /mcp (read_source)\n{\n  "document_id": "doc_88a1",\n  "locator": { "type": "pdf_page", "page": 1 }\n}`,
  },
  {
    name: 'read_chunk_context',
    desc: '显式读取同版本目标切片前后邻接片段，禁止跨版本泄露',
    payload: `// POST /mcp (read_chunk_context)\n{\n  "chunk_id": "chk_0192f",\n  "before": 1,\n  "after": 1\n}`,
  },
  {
    name: 'query_graph',
    desc: '查询 Neo4j 受限一跳关系与来源切片证据（需库内开启图谱）',
    payload: `// POST /mcp (query_graph)\n{\n  "kb_id": "kb-employee-handbook",\n  "entity": "差旅费报销",\n  "max_hops": 1\n}`,
  },
];

const SIGNAL_TILES = [
  { id: 'c1', label: 'C01 3000元审批阈值', req: 'bm25' as const },
  { id: 'c2', label: 'C02 650元住宿标准表', req: 'bm25' as const },
  { id: 'v1', label: 'C03 异地交通语义召回', req: 'vector' as const },
  { id: 'v2', label: 'C04 发票15日提交条款', req: 'vector' as const },
  { id: 'g1', label: 'KG 差旅费 → 财务部', req: 'graph' as const },
  { id: 'g2', label: 'KG 3000元 → 部门总监', req: 'graph' as const },
  { id: 'r1', label: 'Rerank 精排 Top-1 校准', req: 'rerank' as const },
  { id: 'r2', label: 'published_seq #18 过滤', req: 'rerank' as const },
];

const FAQ_ITEMS = [
  {
    q: '01 / 为什么 MyAI Knowledge 不自带聊天对话界面？',
    a: 'V1 严格采用 API-first 与只读 MCP 架构定位：先把文档解析、双池检索、图谱证据与人工切片校正做到工程级可控，再通过标准 Streamable HTTP MCP 给 MyAI 与任意外部 Agent 调用，避免把知识维护耦合到单一对话壳。',
  },
  {
    q: '02 / 多格式文档解析如何保证原文定位可信、不伪造页码？',
    a: 'Go 主服务编排任务进入 Redis/Asynq 轻重队列，由 Python gRPC Worker 解析出结构化 Document IR：PDF 保留真实页码与 bbox，Office/Markdown 保留标题路径与块/行号，界面按 location_precision 如实呈现，绝不猜测或伪造页码。',
  },
  {
    q: '03 / 文档换版或发生错误信息需要紧急下线时如何生效？',
    a: '每次入库与发布严格绑定 PostgreSQL 权威版本号与递增 published_seq，OpenSearch 按发布序号过滤生效切片；触发「紧急撤下」后秒级退出一切检索与 MCP 召回，人工确认修订记录后方可重新覆盖。',
  },
  {
    q: '04 / 知识图谱查询是否会有 Hub 节点爆炸或任意 Cypher 注入风险？',
    a: '系统在图谱检索期仅运行受控词典子串匹配与有界一跳扩展，且每条关系必须绑定有效原文切片证据（支持过滤已失效历史证据），对外完全不开放任意 Cypher 输入。',
  },
  {
    q: '05 / BYOK 与外部大模型数据外发如何管控？',
    a: '空间默认关闭全部外部云端模型端点外发；平台管理员登记 SSRF 防护白名单（出站固定解析后 IP 并禁用重定向），空间管理员开启外部能力时必须弹窗核对发送数据清单，所有 API Key 采用信封加密并在界面永久脱敏。',
  },
  {
    q: '06 / 团队外部成员如何加入与控制权限？',
    a: '关闭公开自助注册，全员采用限时一次性邀请入驻。平台管理员与空间 Owner/Admin 按空间隔离管理 Owner/Admin/Editor/Viewer 四级权限，MCP 令牌严格绑定单空间与只读工具白名单。',
  },
];

function Reveal({ children }: { children: ReactNode }) {
  const ref = useRef<HTMLDivElement | null>(null);
  const [visible, setVisible] = useState(
    () => typeof IntersectionObserver === 'undefined',
  );

  useEffect(() => {
    const el = ref.current;
    if (!el || visible || typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          setVisible(true);
          observer.disconnect();
        }
      },
      { threshold: 0.08 },
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [visible]);

  return (
    <div ref={ref} className={`ts-reveal${visible ? ' is-visible' : ''}`}>
      {children}
    </div>
  );
}

export default function LandingPage() {
  const { message } = AntdApp.useApp();
  const user = useSessionStore((s) => s.user);

  const [streamStep, setStreamStep] = useState(STREAM_LINES.length);
  const [raceSeed, setRaceSeed] = useState(0);
  const [channels, setChannels] = useState({
    bm25: true,
    vector: true,
    graph: true,
    rerank: true,
  });
  const [selectedToolIdx, setSelectedToolIdx] = useState(0);
  const [mcpView, setMcpView] = useState<'config' | 'tool'>('config');
  const [openFaqIdx, setOpenFaqIdx] = useState<number | null>(0);

  useEffect(() => {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
      setStreamStep(STREAM_LINES.length);
      return;
    }
    setStreamStep(1);
    const timer = window.setInterval(() => {
      setStreamStep((prev) => {
        if (prev >= STREAM_LINES.length) {
          window.clearInterval(timer);
          return prev;
        }
        return prev + 1;
      });
    }, 170);
    return () => window.clearInterval(timer);
  }, [raceSeed]);

  const activeTool = MCP_TOOLS[selectedToolIdx] ?? MCP_TOOLS[0]!;
  const activeSignalsCount = SIGNAL_TILES.filter((tile) => channels[tile.req]).length;

  const activeMcpCode = mcpView === 'config' ? MCP_CONFIG : activeTool.payload;

  const copyCode = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      message.success(t.common.copySuccess);
    } catch {
      message.error('复制失败');
    }
  };

  return (
    <div className="ts-landing">
      {/* Discrete 3-Zone Top Navbar */}
      <header className="ts-nav">
        <div className="ts-nav-inner">
          <div className="ts-nav-group">
            <Link to="/" className="ts-nav-box" style={{ paddingInline: 10 }}>
              <BrandMark size="sm" />
            </Link>
          </div>

          <nav className="ts-nav-group ts-nav-center" aria-label="主导航">
            <a href="#os" className="ts-nav-box">
              应用场景
            </a>
            <a href="#architecture" className="ts-nav-box">
              架构方向
            </a>
            <a href="#benchmark" className="ts-nav-box">
              检索实测
            </a>
            <a href="#mcp" className="ts-nav-box">
              MCP 协议
            </a>
            <a href="#faq" className="ts-nav-box">
              FAQ
            </a>
          </nav>

          <div className="ts-nav-group">
            <Link to={user ? '/workspace' : '/login'} className="ts-nav-box">
              →] 控制台
            </Link>
            <Link to={user ? '/workspace' : '/login'} className="ts-nav-box is-solid">
              {user ? '进入工作台' : '登录系统'}
            </Link>
          </div>
        </div>
      </header>

      {/* Band 1: Hero with grainy pastel sky top */}
      <section className="ts-hero">
        <div className="ts-hero-sky" aria-hidden="true" />
        <div className="ts-hero-grid" aria-hidden="true" />
        <div className="ts-hero-grain" aria-hidden="true" />

        <div className="ts-vertical-b64" aria-hidden="true">
          TXlBSSBLbm93bGVkZ2UgLSBSZWFkLU9ubHkgTUNQIEtub3dsZWRnZSBCYXNlIF92MQ==
        </div>

        <div className="ts-container" style={{ position: 'relative', zIndex: 2 }}>
          <div className="ts-hero-pill-wrap">
            <div className="ts-hero-pill">
              <span className="mk-status-pulse is-green" />
              <span className="ts-hero-pill-badge">V1 独立知识底座</span>
              <span className="ts-hero-pill-text">多格式结构化解析 · 只读 MCP 协议</span>
              <a href="#mcp" className="ts-hero-pill-link">
                查看协议 <ArrowRightOutlined />
              </a>
            </div>
          </div>

          <div className="ts-hero-title-wrap">
            <h1 className="ts-display-h1">
              独立企业知识底座
              <br />
              让每一次 AI 检索
              <span className="ts-h1-accent">像代码一样可靠</span>
            </h1>

            <p className="ts-hero-subtitle">
              剥离黑盒聊天壳，专注多格式文档解析定位、单切片精修与紧急撤下、受限库权限隔离，通过只读 MCP 向 MyAI 与任意 Agent 安全供数。
            </p>

            <div className="ts-hero-actions">
              <Link to={user ? '/workspace' : '/login'} className="ts-hero-primary-cta">
                <span>{user ? '打开知识管理控制台' : '登录管理控制台'}</span>
                <PlayCircleFilled style={{ color: '#f386a1' }} />
              </Link>
              <a href="#os" className="ts-hero-secondary-cta">
                <span>观看真实场景演示</span>
                <DownOutlined style={{ fontSize: 12 }} />
              </a>
            </div>

            <div className="ts-hero-strip">
              {[
                ['原文精确坐标', 'PDF 页码、表格行号与章节路径如实还原'],
                ['秒级精修与撤下', '单切片修订即时生效，错漏一键退出检索'],
                ['受限库按人隔离', '空间隔离、预览与原件下载权限分离'],
                ['只读 MCP 供数', '5 个受控检索工具，杜绝外部越权写入'],
              ].map(([title, desc]) => (
                <div key={title} className="ts-hero-strip-card">
                  <strong>{title}</strong>
                  <span>{desc}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* Band 2 & 3 & 4: Signature Rose Pink Surface (#f386a1) */}
      <div className="ts-pink-band">
        <section id="os" className="ts-container" style={{ paddingTop: 12 }}>
          <RetroDesktopShowcase />
        </section>

        {/* Band 3: Opposite Research / Architecture Direction */}
        <section id="architecture" className="ts-container" style={{ paddingTop: 96 }}>
          <Reveal>
            <div className="mk-brackets" style={{ padding: '24px 18px' }}>
              <span className="mk-bracket tl" />
              <span className="mk-bracket tr" />
              <span className="mk-bracket bl" />
              <span className="mk-bracket br" />

              <h2 className="ts-section-h2" style={{ textAlign: 'center', marginBottom: 42 }}>
                我们选择了相反的
                <br />
                工程架构方向
              </h2>

              <Row gutter={[28, 28]}>
                <Col xs={24} md={8}>
                  <div className="ts-rule-col">
                    <div className="mk-inv-tag" style={{ marginBottom: 12 }}>
                      Not Chat
                    </div>
                    <Typography.Paragraph style={{ fontSize: 17, lineHeight: 1.55, marginBottom: 0 }}>
                      市面大多数 RAG 把知识库塞进聊天框里。MyAI Knowledge
                      反其道而行之：完全剥离对话外壳，将全部精力投入多格式解析、原子发版、紧急撤下与单切片人工校正，让每条证据经得起审计。
                    </Typography.Paragraph>
                  </div>
                </Col>

                <Col xs={24} md={8}>
                  <div className="ts-rule-col">
                    <div className="mk-inv-tag" style={{ marginBottom: 12 }}>
                      Read-Only MCP
                    </div>
                    <Typography.Paragraph style={{ fontSize: 17, lineHeight: 1.55, marginBottom: 0 }}>
                      知识生产与消费严格解耦。管理团队在 Web 控制台治理空间与入库质量；MyAI 及外部 Agent
                      仅通过只读 Streamable HTTP MCP 令牌调用 5 个受控工具，零写入越权风险。
                    </Typography.Paragraph>
                  </div>
                </Col>

                <Col xs={24} md={8}>
                  <div className="ts-rule-col">
                    <div className="mk-inv-tag" style={{ marginBottom: 12 }}>
                      [B.64] Go RRF Core
                    </div>
                    <pre
                      className="mk-mono"
                      style={{
                        margin: 0,
                        fontSize: 12,
                        lineHeight: 1.55,
                        color: 'rgba(30,30,30,0.88)',
                        whiteSpace: 'pre-wrap',
                      }}
                    >
{`// Go 层倒数排名融合 (k = 60)
func fuseRRF(lists [][]Hit) []Fused {
  for _, ch := range lists {
    for r, h := range ch {
      score[h.ID] += 1.0 / float64(60+r+1)
    }
  }
  // 严格过滤 published_seq == active
}`}
                    </pre>
                  </div>
                </Col>
              </Row>

              <Row gutter={[28, 20]} style={{ marginTop: 34 }}>
                {[
                  ['证据，而非字符串', '返回精确页码/坐标/标题路径，前端不伪造定位精度。'],
                  ['双索引物理分离', 'OpenSearch BM25 池与向量池物理隔离，支持独立重建。'],
                  ['默认关闭外发', '外部云端模型默认禁用，出站固定解析后 IP 防 DNS 重绑定。'],
                ].map(([title, desc]) => (
                  <Col xs={24} md={8} key={title}>
                    <div className="ts-rule-col">
                      <Typography.Text strong style={{ fontSize: 18, display: 'block', marginBottom: 6 }}>
                        {title}
                      </Typography.Text>
                      <Typography.Text style={{ fontSize: 15, color: 'rgba(30,30,30,0.84)' }}>
                        {desc}
                      </Typography.Text>
                    </div>
                  </Col>
                ))}
              </Row>
            </div>
          </Reveal>
        </section>

        {/* Band 4: Speed/Traceability Proof & Live Terminal Race */}
        <section id="benchmark" className="ts-container" style={{ paddingTop: 92 }}>
          <Reveal>
            <div className="mk-brackets" style={{ paddingBottom: 18, marginBottom: 24 }}>
              <span className="mk-bracket bl" />
              <span className="mk-bracket br" />
              <h2 className="ts-section-h2">
                42ms 混合召回，
                <br />
                100% 定位溯源。
              </h2>
              <div className="mk-mono" style={{ marginTop: 12, fontSize: 13 }}>
                *基于 OpenSearch 双池 + Neo4j 一跳扩展架构实测（Proof）
              </div>
            </div>

            <div className="ts-dither-frame">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                <span className="mk-inv-tag">Retrieval Trace Race</span>
                <button
                  type="button"
                  className="ts-os-stack-tab"
                  onClick={() => setRaceSeed((s) => s + 1)}
                >
                  <ReloadOutlined /> 重播实测序列
                </button>
              </div>

              <div className="ts-terminal-split">
                <div className="mk-os-window">
                  <div className="mk-os-titlebar">
                    <span>MyAI Knowledge • MCP</span>
                    <span className="mk-os-titlebar-stripes" />
                    <span>0.042s</span>
                  </div>
                  <div className="ts-terminal-lines">
                    {STREAM_LINES.slice(0, streamStep).map((line, i) => (
                      <div key={line} className="ts-gutter-row">
                        <span className={`ts-gutter-box${i === 2 ? ' is-empty' : ''}`} />
                        <span>{line}</span>
                      </div>
                    ))}
                  </div>
                </div>

                <div className="mk-os-window is-muted">
                  <div className="mk-os-titlebar">
                    <span>Legacy Naive RAG</span>
                    <span className="mk-os-titlebar-stripes" />
                    <span>4.820s…</span>
                  </div>
                  <div className="ts-terminal-lines">
                    <div className="ts-gutter-row">
                      <span className="ts-gutter-box" />
                      <span>$ query naive-rag &quot;差旅费审批&quot;</span>
                    </div>
                    <div className="ts-gutter-row">
                      <span className="ts-gutter-box is-empty" />
                      <span>Waiting for monolith prompt completion...</span>
                    </div>
                    <div className="ts-gutter-row">
                      <span className="ts-gutter-box is-empty" />
                      <span>{'{ "text": "大概需要领导审批", "page": null }'}</span>
                    </div>
                    <div className="ts-gutter-row">
                      <span className="ts-gutter-box is-empty" />
                      <span>! 缺少 bbox / 版本锁 / 撤下状态检查</span>
                    </div>
                  </div>
                </div>
              </div>

              <div
                style={{
                  marginTop: 14,
                  display: 'flex',
                  justifyContent: 'space-between',
                  flexWrap: 'wrap',
                  gap: 12,
                  fontFamily: 'var(--mk-font-mono)',
                  fontSize: 12.5,
                }}
              >
                <span>MyAI Knowledge: 0.042s · 精确到页码/坐标/切片</span>
                <span>Legacy RAG: 4.820s · 无可验证来源坐标</span>
              </div>
            </div>

            {/* Split 2-column Precision Matrix */}
            <Row gutter={[28, 24]} align="middle" style={{ marginTop: 42 }}>
              <Col xs={24} lg={12}>
                <div className="ts-dither-frame">
                  <div className="mk-inv-tag" style={{ marginBottom: 14 }}>
                    MK.Precision
                  </div>
                  <div className="mk-os-window">
                    <div className="mk-os-titlebar">
                      <span>RETRIEVAL CHANNELS</span>
                      <span className="mk-os-titlebar-stripes" />
                      <span>ACTIVE</span>
                    </div>
                    <div style={{ padding: 16 }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                        <span className="mk-inv-tag">
                          {activeSignalsCount} / 8 RETRIEVAL SIGNALS ACTIVE
                        </span>
                        <Space size={6} wrap>
                          {(
                            [
                              ['bm25', 'BM25'],
                              ['vector', 'VEC'],
                              ['graph', 'KG'],
                              ['rerank', 'RERANK'],
                            ] as const
                          ).map(([key, label]) => (
                            <button
                              key={key}
                              type="button"
                              className={`ts-os-stack-tab${channels[key] ? ' is-active' : ''}`}
                              onClick={() =>
                                setChannels((c) => ({ ...c, [key]: !c[key] }))
                              }
                            >
                              {label}
                            </button>
                          ))}
                        </Space>
                      </div>

                      <div className="ts-signal-grid">
                        {SIGNAL_TILES.map((tile) => {
                          const on = channels[tile.req];
                          return (
                            <div
                              key={tile.id}
                              className={`ts-signal-tile${on ? ' is-on' : ' is-off'}`}
                            >
                              <span>{tile.label}</span>
                              <span
                                className="mk-mono"
                                style={{
                                  fontSize: 10.5,
                                  color: on ? '#f386a1' : '#7a7a7a',
                                  textTransform: 'uppercase',
                                }}
                              >
                                {tile.req}
                              </span>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </div>
                </div>
              </Col>

              <Col xs={24} lg={12}>
                <div className="ts-rule-col">
                  <div className="mk-inv-tag" style={{ marginBottom: 12 }}>
                    Built For Production
                  </div>
                  <h3 style={{ fontSize: 32, fontWeight: 500, margin: '0 0 12px', lineHeight: 1.15 }}>
                    为自动化检索与多空间协作而生
                  </h3>
                  <Typography.Paragraph style={{ fontSize: 16.5, lineHeight: 1.65 }}>
                    点击左侧矩阵上的召回通道按钮即可实时组合检查。控制台提供「检索调试面板」直观对比
                    BM25、向量、图谱各自原始排名、RRF 融合分、Rerank 开关效果与降级原因提示，并一键跳转原始 PDF/表格高亮切片修订正文。
                  </Typography.Paragraph>
                </div>
              </Col>
            </Row>
          </Reveal>
        </section>
      </div>

      {/* Band 5: Clean Mint-Tint MCP & Security Workbench */}
      <section id="mcp" className="ts-green-band">
        <div className="ts-container">
          <Reveal>
            <div className="ts-mcp-header">
              <div>
                <div className="ts-mcp-badge-row">
                  <span className="ts-mcp-badge">
                    <span className="mk-status-pulse is-green" />
                    MCP • STREAMABLE HTTP
                  </span>
                  <span className="mk-mono" style={{ fontSize: 12, color: '#5a5a5a' }}>
                    Read-Only · Per-Token Scope
                  </span>
                </div>
                <h2 className="ts-mcp-title">只读 MCP 接入与安全边界</h2>
                <p className="ts-mcp-subtitle">
                  管理与消费严格解耦，外部 AI 客户端仅能通过受控令牌调用 5 个只读知识工具。
                </p>
              </div>
            </div>

            <Row gutter={[24, 24]} align="stretch">
              <Col xs={24} lg={15}>
                <div className="ts-green-showcase-card">
                  <div className="ts-mcp-card-topbar">
                    <span className="mk-inv-tag">交互式只读 MCP 工具规范</span>
                    <div style={{ display: 'flex', gap: 6 }}>
                      <button
                        type="button"
                        className={`ts-os-stack-tab${mcpView === 'config' ? ' is-active' : ''}`}
                        onClick={() => setMcpView('config')}
                      >
                        客户端配置 JSON
                      </button>
                      <button
                        type="button"
                        className={`ts-os-stack-tab${mcpView === 'tool' ? ' is-active' : ''}`}
                        onClick={() => setMcpView('tool')}
                      >
                        工具调用载荷
                      </button>
                    </div>
                  </div>

                  <div className="ts-mcp-workbench-grid">
                    <div className="ts-mcp-tool-list">
                      {MCP_TOOLS.map((tool, idx) => (
                        <button
                          key={tool.name}
                          type="button"
                          className={`ts-mcp-tool-row${selectedToolIdx === idx ? ' is-active' : ''}`}
                          onClick={() => {
                            setSelectedToolIdx(idx);
                            setMcpView('tool');
                          }}
                        >
                          <div className="ts-mcp-tool-head">
                            <span className="ts-mcp-tool-idx">0{idx + 1}</span>
                            <span className="mk-mono" style={{ fontSize: 12.5, fontWeight: 600 }}>
                              {tool.name}
                            </span>
                          </div>
                          <div className="ts-mcp-tool-desc">{tool.desc}</div>
                        </button>
                      ))}
                    </div>

                    <div className="mk-os-window ts-mcp-code-window">
                      <div className="mk-os-titlebar">
                        <span>{mcpView === 'config' ? 'mcp.json' : `${activeTool.name}.json`}</span>
                        <span className="mk-os-titlebar-stripes" />
                        <button
                          type="button"
                          className="ts-os-mini-btn"
                          style={{ width: 'auto', padding: '0 8px' }}
                          onClick={() => void copyCode(activeMcpCode)}
                        >
                          <CopyOutlined /> 复制
                        </button>
                      </div>
                      <pre
                        key={`${mcpView}-${activeTool.name}`}
                        className="mk-mono mk-page-enter ts-mcp-code-pre"
                      >
                        {activeMcpCode}
                      </pre>
                      <div className="ts-mcp-code-footer">
                        <span>READ-ONLY WHITELIST</span>
                        <span>
                          {mcpView === 'config' ? 'Streamable HTTP Endpoint' : `Tool #0${selectedToolIdx + 1}`}
                        </span>
                      </div>
                    </div>
                  </div>
                </div>
              </Col>

              <Col xs={24} lg={9}>
                <div className="ts-mcp-feature-col">
                  {[
                    {
                      tag: 'Parser Isolation',
                      title: 'Python gRPC 轻/重队列严格隔离',
                      desc: 'PDF OCR 与传统办公格式提取在无业务数据库凭证的沙箱节点执行，单文件损坏不影响主服务可用性。',
                      icon: <CloudServerOutlined />,
                      accent: 'is-green',
                    },
                    {
                      tag: 'BYOK & Egress Boundary',
                      title: '外发默认关闭 + SSRF 白名单',
                      desc: '所有外发端点由平台登记且固定解析后 IP；空间开启云端模型前需二次确认发送数据清单，API Key 全程密文存储。',
                      icon: <LockOutlined />,
                      accent: 'is-pink',
                    },
                    {
                      tag: 'Console Governance',
                      title: '统一工作台直达管理与审计',
                      desc: '空间管理、文档版本、批次重试、切片人工修订与脱敏审计日志共处一套 Retro OS 控制界面。',
                      icon: <SafetyCertificateOutlined />,
                      accent: 'is-dark',
                    },
                  ].map((item) => (
                    <div key={item.tag} className={`ts-mcp-feature-card ${item.accent}`}>
                      <div className="ts-mcp-feature-top">
                        <span className="mk-inv-tag">{item.tag}</span>
                        <span className="ts-mcp-feature-icon">
                          {item.icon}
                        </span>
                      </div>
                      <h3>{item.title}</h3>
                      <p>{item.desc}</p>
                    </div>
                  ))}
                </div>
              </Col>
            </Row>
          </Reveal>
        </div>
      </section>

      {/* Band 6 & 7: Dark Charcoal Interactive FAQ & 3D Wireframe Cube Footer */}
      <div className="ts-dark-band">
        <section id="faq" className="ts-container">
          <div className="mk-brackets" style={{ padding: '24px 18px', color: '#fefefe' }}>
            <span className="mk-bracket tl" />
            <span className="mk-bracket tr" />
            <span className="mk-bracket bl" />
            <span className="mk-bracket br" />

            <h2
              style={{
                margin: '0 0 36px',
                textAlign: 'center',
                fontSize: 'clamp(36px, 5vw, 64px)',
                fontWeight: 500,
                color: '#fefefe',
              }}
            >
              We Give A FAQ
            </h2>

            <div style={{ maxWidth: 900, margin: '0 auto', display: 'flex', flexDirection: 'column', gap: 10 }}>
              {FAQ_ITEMS.map((item, idx) => {
                const open = openFaqIdx === idx;
                return (
                  <div key={item.q} className="ts-faq-item">
                    <button
                      type="button"
                      className="ts-faq-trigger"
                      aria-expanded={open}
                      onClick={() => setOpenFaqIdx(open ? null : idx)}
                    >
                      <span className="mk-mono" style={{ fontSize: 14.5 }}>
                        {item.q}
                      </span>
                      <span
                        className="ts-faq-chevron"
                        style={{ transform: open ? 'rotate(180deg)' : 'none' }}
                      >
                        <DownOutlined style={{ fontSize: 12 }} />
                      </span>
                    </button>
                    {open && (
                      <div
                        className="mk-page-enter"
                        style={{
                          paddingBottom: 16,
                          fontSize: 15,
                          lineHeight: 1.65,
                          color: 'rgba(254, 254, 254, 0.8)',
                        }}
                      >
                        {item.a}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </section>

        <footer className="ts-container" style={{ marginTop: 72 }}>
          <div
            className="mk-brackets"
            style={{
              padding: '44px 24px 36px',
              color: '#fefefe',
              borderTop: '1px solid rgba(254,254,254,0.16)',
            }}
          >
            <span className="mk-bracket tl" />
            <span className="mk-bracket tr" />
            <span className="mk-bracket bl" />
            <span className="mk-bracket br" />

            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                gap: 28,
                flexWrap: 'wrap',
              }}
            >
              <WireframeCubeCanvas size={170} />
              <div>
                <div
                  style={{
                    fontSize: 'clamp(36px, 5vw, 68px)',
                    fontWeight: 600,
                    letterSpacing: '-0.025em',
                    lineHeight: 1,
                  }}
                >
                  MyAI Knowledge
                </div>
                <div
                  className="mk-mono"
                  style={{
                    marginTop: 12,
                    fontSize: 12,
                    color: '#f386a1',
                    letterSpacing: '0.06em',
                  }}
                >
                  DRAG THE CUBE · TXlBSSBLbm93bGVkZ2UgLSBUcnVzdGVkIEVudGVycHJpc2UgUkFH
                </div>
              </div>
            </div>
          </div>

          <div
            style={{
              marginTop: 22,
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 14,
              fontSize: 13.5,
              color: 'rgba(254, 254, 254, 0.78)',
            }}
          >
            <span>MyAI Knowledge © 2026</span>
            <Space size={20} wrap>
              <a href="#os" style={{ color: '#fefefe' }}>
                MK.OS1 系统
              </a>
              <a href="#mcp" style={{ color: '#fefefe' }}>
                MCP 协议规范
              </a>
              <Link to={user ? '/workspace' : '/login'} style={{ color: '#f386a1', fontWeight: 600 }}>
                {user ? '进入工作台 →' : '登录管理控制台 →'}
              </Link>
            </Space>
          </div>
        </footer>
      </div>
    </div>
  );
}
