import {
  ArrowRightOutlined,
  AuditOutlined,
  BookOutlined,
  CheckCircleFilled,
  DownloadOutlined,
  EditOutlined,
  EyeOutlined,
  FileExcelOutlined,
  FilePdfOutlined,
  FileWordOutlined,
  LockOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  StopOutlined,
} from '@ant-design/icons';
import { Button, Space, Switch, Tag, Typography } from 'antd';
import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { useSessionStore } from '@/stores/session';

type ScenarioId = 'ingest' | 'search' | 'govern' | 'access';

interface ScenarioDef {
  id: ScenarioId;
  code: string;
  navLabel: string;
  title: string;
  summary: string;
  docName: string;
  isRestricted?: boolean;
  steps: [string, string, string];
  icon: ReactNode;
}

const SCENARIOS: ScenarioDef[] = [
  {
    id: 'ingest',
    code: '01',
    navLabel: '文档管理',
    title: '多格式制度入库，原文高亮溯源',
    summary: '拖入 PDF、Word、Excel 保留真实页码与表格行号，点击切片双栏对照原文，拒绝 AI 编造出处。',
    docName: '员工差旅与报销制度_v2.pdf',
    steps: ['1. 批量上传与解析', '2. 自动结构化切片', '3. 双栏原文定位高亮'],
    icon: <BookOutlined />,
  },
  {
    id: 'search',
    code: '02',
    navLabel: '检索调试',
    title: '员工提问秒级查准，每句点回原文',
    summary: '通过只读 MCP 或检索面板提问，毫秒级返回生效版本条款与精确坐标，一键打开原件核验。',
    docName: '员工差旅与报销制度_v2.pdf',
    steps: ['1. 发起业务提问', '2. 召回生效版本条款', '3. 展开原件高亮核验'],
    icon: <SearchOutlined />,
  },
  {
    id: 'govern',
    code: '03',
    navLabel: '切片治理',
    title: '错漏条款单条精修，失误一键撤下',
    summary: '无需重传整份文档，直接修订或停用单条错误切片；发现严重过期制度立即撤下，AI 瞬间停用。',
    docName: '员工差旅与报销制度_v2.pdf',
    steps: ['1. 发现旧口径切片', '2. 单条修订实时生效', '3. 紧急撤下立即拦截'],
    icon: <EditOutlined />,
  },
  {
    id: 'access',
    code: '04',
    navLabel: '访问授权',
    title: '受限库按人授权，防越权下载外泄',
    summary: '薪酬与法务库设为受限策略，Viewer 仅可在线预览；成员撤权后会话与 MCP 令牌立即失效。',
    docName: '2026 核心薪酬与期权方案',
    isRestricted: true,
    steps: ['1. 仅预览禁止下载', '2. 管理员自授审计', '3. 撤权后令牌立即拦截'],
    icon: <SafetyCertificateOutlined />,
  },
];

const INGEST_CHUNKS = [
  {
    id: 'c1',
    ordinal: '#01',
    title: '差旅审批阈值',
    locator: 'PDF · 第 1 页',
    text: '差旅费报销总额超过 3000 元时，需经部门总监与财务部双审批后方可放款。',
    previewHeading: '第三章 差旅标准 · 3.2 审批权限（第 1 页）',
    previewBefore: '员工因公出差应提前在 OA 提交申请，按职级匹配交通与住宿上限。',
    previewHit: '差旅费报销总额超过 3000 元时，需经部门总监与财务部双审批后方可放款。',
    isTable: false,
  },
  {
    id: 'c2',
    ordinal: '#02',
    title: '一线城市住宿标准',
    locator: 'Sheet1 · 行 4-6',
    text: '一线城市（北京/上海/深圳/广州）住宿报销上限 650 元/晚，按实际发票核销。',
    previewHeading: '一线城市住宿标准表.xlsx · 工作表 Sheet1（第 4–6 行）',
    previewBefore: '普通地级市上限 400 元/晚；新一线城市上限 500 元/晚。',
    previewHit: '一线城市（北/上/广/深） | 住宿上限：650 元/晚 | 超标部分个人承担',
    isTable: true,
  },
  {
    id: 'c3',
    ordinal: '#03',
    title: '发票报销时限',
    locator: 'PDF · 第 3 页',
    text: '返程后需在 15 个工作日内提交电子发票与行程单，逾期需附书面说明。',
    previewHeading: '第四章 核销时限 · 4.1 票据提交（第 3 页）',
    previewBefore: '纸质定额发票须加盖出差人签章并附审批单编号。',
    previewHit: '返程后需在 15 个工作日内提交电子发票与行程单，逾期需附书面说明。',
    isTable: false,
  },
] as const;

const SEARCH_PRESETS = [
  {
    id: 'q1',
    question: '差旅费报销超过 3000 元需要谁审批？',
    hits: [
      {
        id: 'h1',
        doc: '员工差旅与报销制度_v2.pdf',
        locator: 'v2 · 第 1 页',
        score: '12.84',
        text: '差旅费报销总额超过 3000 元时，需经部门总监与财务部双审批后方可放款。',
        mark: '超过 3000 元',
        sourceTitle: '第三章 差旅标准 · 第 1 页原文片段',
        sourceBody: '单次差旅费报销总额超过 3000 元时，需经部门总监与财务部双审批；3000 元及以下由直属主管审批即可。',
      },
      {
        id: 'h2',
        doc: '研发费用报销补充细则.docx',
        locator: 'v1 · 第 2 节',
        score: '8.41',
        text: '项目专项差旅超过 3000 元需额外关联项目预算编号并同步抄送 PM。',
        mark: '超过 3000 元',
        sourceTitle: '第二章 专项预算 · 第 2 节',
        sourceBody: '涉及外部客户交付的项目差旅，超过 3000 元需关联项目预算编号并抄送项目经理确认。',
      },
    ],
  },
  {
    id: 'q2',
    question: '去北京出差住酒店每天最高能报多少钱？',
    hits: [
      {
        id: 'h3',
        doc: '一线城市住宿标准表.xlsx',
        locator: 'v2 · Sheet1 行 4',
        score: '14.12',
        text: '一线城市（北京/上海/深圳/广州）住宿报销上限为 650 元/晚（含税）。',
        mark: '650 元/晚',
        sourceTitle: 'Sheet1 · 城市分级住宿限额表（第 4 行）',
        sourceBody: '城市档位：一线城市（北京、上海、广州、深圳）｜ 报销上限：650 元/晚 ｜ 备注：淡旺季浮动需提前报备。',
      },
      {
        id: 'h4',
        doc: '员工差旅与报销制度_v2.pdf',
        locator: 'v2 · 第 2 页',
        score: '9.30',
        text: '两人同性同行原则上可按标准合住或各自按实际发票在限额内报销。',
        mark: '限额内报销',
        sourceTitle: '第三章 住宿说明 · 第 2 页原文片段',
        sourceBody: '住宿费用须凭合规增值税发票实报实销，一线城市不超过 650 元/晚，超额部分不予报销。',
      },
    ],
  },
] as const;

interface DemoMemberState {
  id: string;
  name: string;
  role: 'admin' | 'viewer' | 'editor';
  contentAccess: boolean;
  downloadOriginal: boolean;
}

const INITIAL_ACCESS_MEMBERS: DemoMemberState[] = [
  { id: 'u1', name: '张敏', role: 'admin', contentAccess: false, downloadOriginal: true },
  { id: 'u2', name: '王芳', role: 'viewer', contentAccess: true, downloadOriginal: false },
  { id: 'u3', name: '陈涛', role: 'editor', contentAccess: true, downloadOriginal: true },
];

export function RetroDesktopShowcase() {
  const user = useSessionStore((s) => s.user);

  const [scenarioIdx, setScenarioIdx] = useState(0);
  const [step, setStep] = useState<0 | 1 | 2>(0);
  const [autoPlay, setAutoPlay] = useState(true);

  const [selectedIngestChunkId, setSelectedIngestChunkId] = useState<string>('c1');
  const [presetIdx, setPresetIdx] = useState(0);
  const [selectedHitIdx, setSelectedHitIdx] = useState(0);
  const [typedLen, setTypedLen] = useState(999);

  const [governMode, setGovernMode] = useState<'original' | 'edited' | 'withdrawn'>('original');
  const [accessMembers, setAccessMembers] = useState<DemoMemberState[]>(INITIAL_ACCESS_MEMBERS);
  const [accessHighlightUser, setAccessHighlightUser] = useState<'u2' | 'u1' | 'u3'>('u2');

  const activeScenario = SCENARIOS[scenarioIdx] ?? SCENARIOS[0]!;
  const activePreset = SEARCH_PRESETS[presetIdx] ?? SEARCH_PRESETS[0]!;
  const activeHit = activePreset.hits[selectedHitIdx] ?? activePreset.hits[0]!;
  const activeIngestChunk =
    INGEST_CHUNKS.find((c) => c.id === selectedIngestChunkId) ?? INGEST_CHUNKS[0]!;

  // 1. 按固定节奏自动推进「场景内步骤 -> 下一场景」，减少动态效果偏好下自动停留在当前帧
  useEffect(() => {
    if (!autoPlay) return;
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;

    const timer = window.setInterval(() => {
      setStep((prevStep) => {
        if (prevStep < 2) {
          return (prevStep + 1) as 0 | 1 | 2;
        }
        setScenarioIdx((prevScenario) => (prevScenario + 1) % SCENARIOS.length);
        return 0;
      });
    }, 3200);

    return () => window.clearInterval(timer);
  }, [autoPlay]);

  // 2. 同步不同场景和步骤下的界面子状态，让右侧高仿真产品界面与步骤严格联动
  useEffect(() => {
    if (activeScenario.id === 'ingest') {
      if (step === 1) setSelectedIngestChunkId('c1');
      if (step === 2) setSelectedIngestChunkId('c2');
    } else if (activeScenario.id === 'search') {
      setSelectedHitIdx(0);
      if (step === 0) {
        if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
          setTypedLen(activePreset.question.length);
          return;
        }
        setTypedLen(2);
        const typeTimer = window.setInterval(() => {
          setTypedLen((len) => {
            if (len >= activePreset.question.length) {
              window.clearInterval(typeTimer);
              return len;
            }
            return len + 2;
          });
        }, 70);
        return () => window.clearInterval(typeTimer);
      }
      setTypedLen(activePreset.question.length);
    } else if (activeScenario.id === 'govern') {
      setGovernMode(step === 0 ? 'original' : step === 1 ? 'edited' : 'withdrawn');
    } else if (activeScenario.id === 'access') {
      if (step === 0) {
        setAccessHighlightUser('u2');
        setAccessMembers([
          { id: 'u1', name: '张敏', role: 'admin', contentAccess: false, downloadOriginal: true },
          { id: 'u2', name: '王芳', role: 'viewer', contentAccess: true, downloadOriginal: false },
          { id: 'u3', name: '陈涛', role: 'editor', contentAccess: true, downloadOriginal: true },
        ]);
      } else if (step === 1) {
        setAccessHighlightUser('u1');
        setAccessMembers([
          { id: 'u1', name: '张敏', role: 'admin', contentAccess: true, downloadOriginal: true },
          { id: 'u2', name: '王芳', role: 'viewer', contentAccess: true, downloadOriginal: false },
          { id: 'u3', name: '陈涛', role: 'editor', contentAccess: true, downloadOriginal: true },
        ]);
      } else {
        setAccessHighlightUser('u3');
        setAccessMembers([
          { id: 'u1', name: '张敏', role: 'admin', contentAccess: true, downloadOriginal: true },
          { id: 'u2', name: '王芳', role: 'viewer', contentAccess: true, downloadOriginal: false },
          { id: 'u3', name: '陈涛', role: 'editor', contentAccess: false, downloadOriginal: false },
        ]);
      }
    }
  }, [activePreset.question.length, activeScenario.id, step]);

  const selectScenario = (idx: number, pauseAuto = false) => {
    setScenarioIdx(idx);
    setStep(0);
    if (pauseAuto) setAutoPlay(false);
  };

  const selectStep = (nextStep: 0 | 1 | 2) => {
    setAutoPlay(false);
    setStep(nextStep);
  };

  const highlightedMember =
    accessMembers.find((m) => m.id === accessHighlightUser) ?? accessMembers[0]!;

  return (
    <div className="ts-os-desktop mk-brackets">
      <span className="mk-bracket tl" />
      <span className="mk-bracket tr" />
      <span className="mk-bracket bl" />
      <span className="mk-bracket br" />
      <span className="ts-corner-glyph tl">∵ ⩆</span>
      <span className="ts-corner-glyph br">⩆ ∵</span>
      <div className="ts-os-halftone-orb" aria-hidden="true" />

      {/* 1. 顶部业务场景导语与演示控制栏 */}
      <div className="ts-scenario-header">
        <div>
          <span className="mk-inv-tag" style={{ marginBottom: 8 }}>
            REAL WORKFLOW DEMO
          </span>
          <h2 className="ts-scenario-title">
            四个真实业务场景，看清 MyAI Knowledge 的实际用途
          </h2>
        </div>

        <Space size={8} wrap>
          <button
            type="button"
            className="ts-os-stack-tab"
            onClick={() => setAutoPlay((p) => !p)}
          >
            {autoPlay ? <PauseCircleOutlined /> : <PlayCircleOutlined />}{' '}
            {autoPlay ? '暂停自动演练' : '恢复自动演练'}
          </button>
          <Link to={user ? '/workspace' : '/login'} className="ts-os-stack-tab is-active">
            {user ? '打开真实控制台' : '登录体验控制台'} <ArrowRightOutlined />
          </Link>
        </Space>
      </div>

      {/* 2. 左侧场景痛点卡片 + 右侧高仿真产品界面演示 */}
      <div className="ts-scenario-layout">
        <div className="ts-scenario-list" role="tablist" aria-label="企业应用场景切换">
          {SCENARIOS.map((item, idx) => {
            const active = idx === scenarioIdx;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={active}
                className={`ts-scenario-card${active ? ' is-active' : ''}`}
                onClick={() => selectScenario(idx, true)}
              >
                <div className="ts-scenario-card-head">
                  <Space size={8}>
                    <span className="ts-scenario-num">{item.code}</span>
                    <span className="ts-scenario-icon">{item.icon}</span>
                    <strong>{item.title}</strong>
                  </Space>
                </div>
                <p className="ts-scenario-desc">{item.summary}</p>
                {active && (
                  <div className="ts-scenario-progress" aria-hidden="true">
                    <div
                      key={`${item.id}-${step}-${autoPlay ? 'on' : 'off'}`}
                      className={`ts-scenario-progress-fill${autoPlay ? ' is-animating' : ''}`}
                      style={{ width: autoPlay ? undefined : `${((step + 1) / 3) * 100}%` }}
                    />
                  </div>
                )}
              </button>
            );
          })}
        </div>

        <div className="mk-os-window ts-mock-window">
          <div className="mk-os-titlebar">
            <span>MyAI Knowledge • 控制台实景演示（{activeScenario.navLabel}）</span>
            <span className="mk-os-titlebar-stripes" />
            <span>STEP {step + 1}/3</span>
          </div>

          <div className="ts-mock-console">
            {/* 2.1 迷你深色导航栏，点击可切换场景 */}
            <aside className="ts-mock-sider" aria-label="演示控制台侧栏">
              <div className="ts-mock-brand">
                <span className="ts-mock-brand-dot" />
                <span>Workspace</span>
              </div>
              {SCENARIOS.map((item, idx) => (
                <button
                  key={item.id}
                  type="button"
                  className={`ts-mock-nav-item${idx === scenarioIdx ? ' is-active' : ''}`}
                  onClick={() => selectScenario(idx, true)}
                >
                  {item.icon}
                  <span>{item.navLabel}</span>
                </button>
              ))}
              <div className="ts-mock-sider-foot">
                <span className="mk-status-pulse is-green" />
                <span>只读 MCP 就绪</span>
              </div>
            </aside>

            {/* 2.2 右侧仿真业务舞台 */}
            <div className="ts-mock-main">
              <div className="ts-mock-topbar">
                <Space size={6} wrap>
                  <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                    研发中心 · Owner
                  </Tag>
                  <span style={{ color: '#5a5a5a' }}>/</span>
                  <strong style={{ fontSize: 12.5 }}>{activeScenario.docName}</strong>
                  {activeScenario.isRestricted && (
                    <Tag color="magenta" icon={<LockOutlined />} style={{ marginInlineEnd: 0 }}>
                      受限库
                    </Tag>
                  )}
                </Space>

                <div className="ts-step-pills" role="tablist" aria-label="演示步骤切换">
                  {activeScenario.steps.map((label, sIdx) => (
                    <button
                      key={label}
                      type="button"
                      className={`ts-step-pill${step === sIdx ? ' is-active' : ''}`}
                      onClick={() => selectStep(sIdx as 0 | 1 | 2)}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </div>

              <div key={`${activeScenario.id}-${step}`} className="ts-mock-stage mk-page-enter">
                {/* 场景 1：多格式制度入库 + 原文高亮溯源 */}
                {activeScenario.id === 'ingest' && (
                  <>
                    {step === 0 ? (
                      <div className="ts-mock-stack">
                        <div className="ts-mock-banner">
                          <span>批量导入队列（Go 主服务校验 SHA-256 · Python gRPC 解析保留页码/行号）</span>
                          <Tag color="processing">解析入库中</Tag>
                        </div>

                        {[
                          {
                            icon: <FilePdfOutlined style={{ color: '#dc2626' }} />,
                            name: '员工差旅与报销制度_v2.pdf',
                            meta: '2.4 MB · 14 页 PDF',
                            pct: 100,
                            status: '已生效 seq #18',
                            color: 'success',
                          },
                          {
                            icon: <FileExcelOutlined style={{ color: '#03aa5c' }} />,
                            name: '一线城市住宿标准表.xlsx',
                            meta: '420 KB · 3 个工作表',
                            pct: 100,
                            status: '按表格行切片完成',
                            color: 'success',
                          },
                          {
                            icon: <FileWordOutlined style={{ color: '#2563eb' }} />,
                            name: '研发发布审批规范.docx',
                            meta: '860 KB · 保留章节路径',
                            pct: 78,
                            status: 'BM25 投影写入中…',
                            color: 'processing',
                          },
                        ].map((file) => (
                          <div key={file.name} className="ts-file-queue-row">
                            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6, gap: 8, flexWrap: 'wrap' }}>
                              <Space size={8}>
                                {file.icon}
                                <strong>{file.name}</strong>
                                <Typography.Text type="secondary" style={{ fontSize: 11.5 }}>
                                  {file.meta}
                                </Typography.Text>
                              </Space>
                              <Tag color={file.color}>{file.status}</Tag>
                            </div>
                            <div className="ts-bar-track">
                              <div
                                className="ts-bar-fill is-grow"
                                style={{ width: `${file.pct}%` }}
                              />
                            </div>
                          </div>
                        ))}
                      </div>
                    ) : (
                      <div className="ts-mock-split">
                        <div className="ts-mock-pane">
                          <div className="ts-mock-pane-title">
                            <span>结构化切片列表（点击切换右侧原文位置）</span>
                            <span className="mk-mono">3 条演示切片</span>
                          </div>
                          <div className="ts-mock-stack">
                            {INGEST_CHUNKS.map((chunk) => {
                              const selected = chunk.id === activeIngestChunk.id;
                              return (
                                <button
                                  key={chunk.id}
                                  type="button"
                                  className={`ts-chunk-pick${selected ? ' is-selected' : ''}`}
                                  onClick={() => {
                                    setAutoPlay(false);
                                    setSelectedIngestChunkId(chunk.id);
                                  }}
                                >
                                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                                    <Space size={6}>
                                      <Tag>{chunk.ordinal}</Tag>
                                      <strong>{chunk.title}</strong>
                                    </Space>
                                    <Tag color="blue">{chunk.locator}</Tag>
                                  </div>
                                  <div className="ts-chunk-pick-text">{chunk.text}</div>
                                </button>
                              );
                            })}
                          </div>
                        </div>

                        <div className="ts-mock-pane is-preview">
                          <div className="ts-mock-pane-title">
                            <Space size={6}>
                              <EyeOutlined />
                              <span>原文预览定位</span>
                            </Space>
                            <Tag color="green">{activeIngestChunk.locator}</Tag>
                          </div>
                          <div className="ts-preview-sheet">
                            <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a', marginBottom: 8 }}>
                              {activeIngestChunk.previewHeading}
                            </div>
                            <div style={{ fontSize: 12, color: '#6b7280', marginBottom: 8 }}>
                              {activeIngestChunk.previewBefore}
                            </div>
                            {activeIngestChunk.isTable ? (
                              <table className="ts-mini-table">
                                <thead>
                                  <tr>
                                    <th>城市档位</th>
                                    <th>住宿上限</th>
                                    <th>核销规则</th>
                                  </tr>
                                </thead>
                                <tbody>
                                  <tr className="ts-highlight-pulse">
                                    <td>一线城市（北/上/广/深）</td>
                                    <td>650 元/晚</td>
                                    <td>按发票实报</td>
                                  </tr>
                                  <tr>
                                    <td>新一线城市</td>
                                    <td>500 元/晚</td>
                                    <td>按发票实报</td>
                                  </tr>
                                </tbody>
                              </table>
                            ) : (
                              <div className="ts-preview-hit ts-highlight-pulse">
                                {activeIngestChunk.previewHit}
                              </div>
                            )}
                          </div>
                        </div>
                      </div>
                    )}
                  </>
                )}

                {/* 场景 2：员工提问秒级查准，每一句都能点回原文 */}
                {activeScenario.id === 'search' && (
                  <div className="ts-mock-stack">
                    <div className="ts-search-input-bar">
                      <Space size={8} style={{ flex: 1 }}>
                        <SearchOutlined />
                        <span className="ts-typed-query">
                          {activePreset.question.slice(0, typedLen)}
                          {step === 0 && typedLen < activePreset.question.length && (
                            <span className="ts-caret" aria-hidden="true" />
                          )}
                        </span>
                      </Space>
                      <Tag color="success">42ms · seq #18</Tag>
                    </div>

                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                      <Space size={6} wrap>
                        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                          切换企业常见问题：
                        </Typography.Text>
                        {SEARCH_PRESETS.map((p, idx) => (
                          <button
                            key={p.id}
                            type="button"
                            className={`ts-step-pill${presetIdx === idx ? ' is-active' : ''}`}
                            onClick={() => {
                              setAutoPlay(false);
                              setPresetIdx(idx);
                              setSelectedHitIdx(0);
                              setStep(2);
                            }}
                          >
                            {p.question}
                          </button>
                        ))}
                      </Space>
                    </div>

                    <div className={step === 2 ? 'ts-mock-split' : 'ts-mock-stack'}>
                      <div className="ts-mock-pane">
                        <div className="ts-mock-pane-title">
                          <span>命中切片证据（{step === 0 ? '正在召回…' : `共命中 ${activePreset.hits.length} 条`}）</span>
                          <span className="mk-mono">只读 MCP / 控制台</span>
                        </div>
                        {step === 0 ? (
                          <div className="ts-mock-banner">
                            <span>正在按研发中心成员权限过滤已生效版本并匹配关键词…</span>
                          </div>
                        ) : (
                          <div className="ts-mock-stack">
                            {activePreset.hits.map((hit, idx) => {
                              const selected = idx === selectedHitIdx;
                              return (
                                <button
                                  key={hit.id}
                                  type="button"
                                  className={`ts-chunk-pick${selected ? ' is-selected' : ''}`}
                                  onClick={() => {
                                    setAutoPlay(false);
                                    setSelectedHitIdx(idx);
                                    setStep(2);
                                  }}
                                >
                                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4, gap: 6, flexWrap: 'wrap' }}>
                                    <Space size={6}>
                                      <strong>{hit.doc}</strong>
                                      <Tag color="blue">{hit.locator}</Tag>
                                    </Space>
                                    <span className="mk-mono" style={{ fontSize: 11 }}>
                                      BM25 {hit.score}
                                    </span>
                                  </div>
                                  <div className="ts-chunk-pick-text">
                                    {hit.text.split(hit.mark).map((part, pIdx, arr) =>
                                      pIdx < arr.length - 1 ? (
                                        <span key={pIdx}>
                                          {part}
                                          <mark className="mk-search-mark">{hit.mark}</mark>
                                        </span>
                                      ) : (
                                        <span key={pIdx}>{part}</span>
                                      ),
                                    )}
                                  </div>
                                </button>
                              );
                            })}
                          </div>
                        )}
                      </div>

                      {step === 2 && (
                        <div className="ts-mock-pane is-preview mk-page-enter">
                          <div className="ts-mock-pane-title">
                            <Space size={6}>
                              <EyeOutlined />
                              <span>原件溯源核验</span>
                            </Space>
                            <Tag color="green">{activeHit.locator}</Tag>
                          </div>
                          <div className="ts-preview-sheet">
                            <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a', marginBottom: 6 }}>
                              {activeHit.sourceTitle}
                            </div>
                            <div className="ts-preview-hit ts-highlight-pulse">
                              {activeHit.sourceBody}
                            </div>
                            <div style={{ marginTop: 10, fontSize: 11.5, color: '#03aa5c' }}>
                              <CheckCircleFilled /> 已确认来自当前生效版本，绝非模型自行编造
                            </div>
                          </div>
                        </div>
                      )}
                    </div>
                  </div>
                )}

                {/* 场景 3：错漏条款单条精修，重大失误一键紧急撤下 */}
                {activeScenario.id === 'govern' && (
                  <div className="ts-mock-stack">
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                      <Space size={6} wrap>
                        <Tag color="purple">切片 #02 · 一线城市住宿标准</Tag>
                        {governMode === 'original' && <Tag>原始解析 v1</Tag>}
                        {governMode === 'edited' && <Tag color="blue">人工已修订 v2 · BM25 已同步</Tag>}
                        {governMode === 'withdrawn' && <Tag color="error">文档已紧急撤下</Tag>}
                      </Space>
                      <Space size={6} wrap>
                        <Button
                          size="small"
                          type={governMode === 'edited' ? 'primary' : 'default'}
                          icon={<EditOutlined />}
                          onClick={() => {
                            setAutoPlay(false);
                            setGovernMode('edited');
                            setStep(1);
                          }}
                        >
                          单条修订为 650 元
                        </Button>
                        <Button
                          size="small"
                          danger={governMode !== 'withdrawn'}
                          type={governMode === 'withdrawn' ? 'primary' : 'default'}
                          icon={<StopOutlined />}
                          onClick={() => {
                            setAutoPlay(false);
                            if (governMode === 'withdrawn') {
                              setGovernMode('edited');
                              setStep(1);
                            } else {
                              setGovernMode('withdrawn');
                              setStep(2);
                            }
                          }}
                        >
                          {governMode === 'withdrawn' ? '恢复上线' : '一键紧急撤下'}
                        </Button>
                      </Space>
                    </div>

                    {governMode === 'withdrawn' && (
                      <div className="ts-mock-alert is-danger">
                        <StopOutlined />
                        <span>
                          文档已紧急撤下：PostgreSQL 权威状态立即标记为 withdrawn，原件与历史版本保留供追溯，但全网搜索与 MCP 立即停止返回该文档。
                        </span>
                      </div>
                    )}

                    <div className="ts-mock-split">
                      <div className="ts-mock-pane">
                        <div className="ts-mock-pane-title">
                          <span>切片编辑视图</span>
                          <span className="mk-mono">修订保留溯源历史</span>
                        </div>
                        <div className="ts-preview-sheet">
                          <div style={{ fontSize: 12, color: '#5a5a5a', marginBottom: 6 }}>
                            当前正文内容：
                          </div>
                          <div
                            className={`ts-preview-hit${governMode === 'edited' ? ' ts-highlight-pulse' : ''}`}
                            style={
                              governMode === 'withdrawn'
                                ? { textDecoration: 'line-through', opacity: 0.55 }
                                : undefined
                            }
                          >
                            一线城市（北京/上海/深圳/广州）住宿报销上限{' '}
                            <strong>{governMode === 'original' ? '550 元/晚' : '650 元/晚'}</strong>
                            ，按实际发票核销。
                          </div>
                          <div className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a', marginTop: 8 }}>
                            {governMode === 'original'
                              ? '注：2026 年财务已调高一线标准，此处仍为旧值 550 元'
                              : governMode === 'edited'
                                ? '修订备注：对齐 2026 财务新口径（无需重传整份 PDF）'
                                : '撤下原因：新旧制度过渡期暂停对外回答，待法务确认后恢复'}
                          </div>
                        </div>
                      </div>

                      <div className="ts-mock-pane is-preview">
                        <div className="ts-mock-pane-title">
                          <span>AI / MCP 实时检索反馈</span>
                          <span className="mk-mono">所见即所得</span>
                        </div>
                        {governMode === 'original' && (
                          <div className="ts-mock-alert is-warn">
                            <div>
                              <strong>修订前检索命中：</strong>
                              <div>AI 会回答“一线城市住宿最高 550 元/晚”（旧口径误差风险）</div>
                            </div>
                          </div>
                        )}
                        {governMode === 'edited' && (
                          <div className="ts-mock-alert is-ok">
                            <CheckCircleFilled />
                            <div>
                              <strong>修订后秒级切换：</strong>
                              <div>AI 立即回答“一线城市住宿最高 650 元/晚”，并附最新修订版本号 v2。</div>
                            </div>
                          </div>
                        )}
                        {governMode === 'withdrawn' && (
                          <div className="ts-mock-alert is-danger">
                            <StopOutlined />
                            <div>
                              <strong>撤下后检索拦截：</strong>
                              <div>OpenSearch 与 MCP 返回 0 条过期命中，避免错误制度继续传播。</div>
                            </div>
                          </div>
                        )}
                      </div>
                    </div>
                  </div>
                )}

                {/* 场景 4：受限库按人授权，防机密外泄与越权下载 */}
                {activeScenario.id === 'access' && (
                  <div className="ts-mock-split">
                    <div className="ts-mock-pane">
                      <div className="ts-mock-pane-title">
                        <span>成员访问与下载授权表</span>
                        <span className="mk-mono">可点击开关互动</span>
                      </div>
                      <div className="ts-mock-stack">
                        {accessMembers.map((member) => {
                          const focused = member.id === highlightedMember.id;
                          return (
                            <div
                              key={member.id}
                              className={`ts-access-row${focused ? ' is-focused' : ''}`}
                            >
                              <button
                                type="button"
                                style={{
                                  border: 0,
                                  background: 'transparent',
                                  padding: 0,
                                  cursor: 'pointer',
                                  textAlign: 'left',
                                  color: 'inherit',
                                }}
                                onClick={() => {
                                  setAutoPlay(false);
                                  setAccessHighlightUser(member.id as 'u1' | 'u2' | 'u3');
                                }}
                              >
                                <strong>{member.name}</strong>{' '}
                                <Tag style={{ marginInlineEnd: 0 }}>{member.role}</Tag>
                              </button>
                              <Space size={10}>
                                <Space size={4}>
                                  <span style={{ fontSize: 11 }}>内容</span>
                                  <Switch
                                    size="small"
                                    checked={member.contentAccess}
                                    onChange={(checked) => {
                                      setAutoPlay(false);
                                      setAccessHighlightUser(member.id as 'u1' | 'u2' | 'u3');
                                      setAccessMembers((prev) =>
                                        prev.map((m) =>
                                          m.id === member.id
                                            ? {
                                                ...m,
                                                contentAccess: checked,
                                                downloadOriginal: checked ? m.downloadOriginal : false,
                                              }
                                            : m,
                                        ),
                                      );
                                    }}
                                  />
                                </Space>
                                <Space size={4}>
                                  <span style={{ fontSize: 11 }}>下载</span>
                                  <Switch
                                    size="small"
                                    disabled={!member.contentAccess || member.role !== 'viewer'}
                                    checked={
                                      member.contentAccess &&
                                      (member.role !== 'viewer' || member.downloadOriginal)
                                    }
                                    onChange={(checked) => {
                                      setAutoPlay(false);
                                      setAccessHighlightUser(member.id as 'u1' | 'u2' | 'u3');
                                      setAccessMembers((prev) =>
                                        prev.map((m) =>
                                          m.id === member.id
                                            ? { ...m, downloadOriginal: checked }
                                            : m,
                                        ),
                                      );
                                    }}
                                  />
                                </Space>
                              </Space>
                            </div>
                          );
                        })}
                      </div>
                    </div>

                    <div className="ts-mock-pane is-preview">
                      <div className="ts-mock-pane-title">
                        <span>当前视角：{highlightedMember.name} ({highlightedMember.role})</span>
                        <AuditOutlined />
                      </div>
                      <div className="ts-mock-stack">
                        {!highlightedMember.contentAccess ? (
                          <div className="ts-mock-alert is-danger">
                            <StopOutlined />
                            <div>
                              <strong>无权访问受限库内容（HTTP 403 / 404）</strong>
                              <div>
                                成员被移除或撤权后，原登录会话及名下 MCP 令牌立即失去该库召回资格。
                              </div>
                            </div>
                          </div>
                        ) : (
                          <div className="ts-mock-alert is-ok">
                            <CheckCircleFilled />
                            <div>
                              <strong>已授权读取解析结果与片段</strong>
                              <div>
                                {highlightedMember.role === 'admin'
                                  ? '管理员自授访问已强制记录高敏审计（kb.access.self_grant）。'
                                  : '支持在线检索与结构化原文预览。'}
                              </div>
                            </div>
                          </div>
                        )}

                        <div className="ts-preview-sheet" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          <span style={{ fontSize: 12 }}>原件 PDF 下载控制：</span>
                          {highlightedMember.contentAccess &&
                          (highlightedMember.role !== 'viewer' ||
                            highlightedMember.downloadOriginal) ? (
                            <Button size="small" icon={<DownloadOutlined />}>
                              允许下载原件
                            </Button>
                          ) : (
                            <Button size="small" disabled icon={<LockOutlined />}>
                              仅在线预览 · 禁止下载原件
                            </Button>
                          )}
                        </div>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
