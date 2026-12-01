import {
  AimOutlined,
  DeploymentUnitOutlined,
  EyeInvisibleOutlined,
  EyeOutlined,
  FullscreenExitOutlined,
  ReloadOutlined,
  ZoomInOutlined,
  ZoomOutOutlined,
} from '@ant-design/icons';
import { useQuery } from '@tanstack/react-query';
import { Button, Checkbox, Input, Select, Skeleton, Space, Spin, Tag, Tooltip, Typography } from 'antd';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router';
import { api, qk } from '@/api';
import type { Entity, Locator, Relation } from '@/api/types';
import { EmptyState, LocatorBadge } from '@/components';
import './KnowledgeGraphCanvas.css';

export interface KnowledgeGraphCanvasProps {
  spaceId: string;
  kbId: string;
  entities: Entity[];
  relations: Relation[];
  loading?: boolean;
  compact?: boolean;
  initialFocusEntityId?: string | null;
  onOpenPreview: (payload: { versionId: string; title: string; locator: Locator }) => void;
}

interface NodePos {
  x: number;
  y: number;
  vx: number;
  vy: number;
}

const VIEW_W = 820;
const VIEW_H = 540;

const TYPE_STYLES: Record<string, { fill: string; text: string }> = {
  制度: { fill: '#f386a1', text: '#1e1e1e' },
  部门: { fill: '#1e1e1e', text: '#fefefe' },
  岗位: { fill: '#d45bb6', text: '#ffffff' },
  金额阈值: { fill: '#03aa5c', text: '#ffffff' },
  流程: { fill: '#09aea1', text: '#ffffff' },
};

function getTypeStyle(typeName: string): { fill: string; text: string } {
  return TYPE_STYLES[typeName] ?? { fill: '#5a5a5a', text: '#ffffff' };
}

function getNodeRadius(ent: Entity): number {
  const base = ent.is_hub ? 22 : 12 + Math.min(10, Math.sqrt(Math.max(1, ent.degree)) * 1.9);
  return Math.round(base);
}

function buildInitialPositions(nodes: Entity[]): Record<string, NodePos> {
  const result: Record<string, NodePos> = {};
  const cx = VIEW_W / 2;
  const cy = VIEW_H / 2;

  nodes.forEach((n, idx) => {
    const ring = idx < 6 ? 110 : idx < 20 ? 195 : 270;
    const angle = (idx * 2.39996) % (Math.PI * 2); // golden angle spiral
    result[n.id] = {
      x: cx + Math.cos(angle) * ring * 1.15,
      y: cy + Math.sin(angle) * ring * 0.85,
      vx: 0,
      vy: 0,
    };
  });
  return result;
}

function stepSimulation(
  positions: Record<string, NodePos>,
  nodes: Entity[],
  edges: Relation[],
  pinnedId: string | null,
  dt = 0.55,
): Record<string, NodePos> {
  const next: Record<string, NodePos> = {};
  for (const n of nodes) {
    const p = positions[n.id];
    if (p) {
      next[n.id] = { x: p.x, y: p.y, vx: p.vx, vy: p.vy };
    }
  }

  const cx = VIEW_W / 2;
  const cy = VIEW_H / 2;

  // Pairwise repulsion + weak gravity toward center
  for (let i = 0; i < nodes.length; i++) {
    const a = nodes[i];
    if (!a) continue;
    const pa = next[a.id];
    if (!pa) continue;

    pa.vx += (cx - pa.x) * 0.009;
    pa.vy += (cy - pa.y) * 0.009;

    for (let j = i + 1; j < nodes.length; j++) {
      const b = nodes[j];
      if (!b) continue;
      const pb = next[b.id];
      if (!pb) continue;

      let dx = pa.x - pb.x;
      let dy = pa.y - pb.y;
      const distSq = dx * dx + dy * dy + 0.01;
      const dist = Math.sqrt(distSq);
      if (dist > 340) continue;

      dx /= dist;
      dy /= dist;
      const minGap = getNodeRadius(a) + getNodeRadius(b) + 34;
      const force = 2600 / distSq + (dist < minGap ? (minGap - dist) * 0.35 : 0);
      pa.vx += dx * force;
      pa.vy += dy * force;
      pb.vx -= dx * force;
      pb.vy -= dy * force;
    }
  }

  // Spring tension along visible edges
  for (const edge of edges) {
    const ps = next[edge.source.id];
    const pt = next[edge.target.id];
    if (!ps || !pt) continue;

    const dx = pt.x - ps.x;
    const dy = pt.y - ps.y;
    const dist = Math.sqrt(dx * dx + dy * dy) || 1;
    const rest = 128;
    const f = (dist - rest) * 0.028;
    const fx = (dx / dist) * f;
    const fy = (dy / dist) * f;
    ps.vx += fx;
    ps.vy += fy;
    pt.vx -= fx;
    pt.vy -= fy;
  }

  // Integrate with damping
  for (const n of nodes) {
    const p = next[n.id];
    if (!p || n.id === pinnedId) continue;
    p.vx *= 0.8;
    p.vy *= 0.8;
    const maxV = 18;
    p.vx = Math.max(-maxV, Math.min(maxV, p.vx));
    p.vy = Math.max(-maxV, Math.min(maxV, p.vy));
    p.x = Math.max(40, Math.min(VIEW_W - 40, p.x + p.vx * dt));
    p.y = Math.max(40, Math.min(VIEW_H - 40, p.y + p.vy * dt));
  }

  return next;
}

export function KnowledgeGraphCanvas({
  spaceId,
  kbId,
  entities,
  relations,
  loading = false,
  compact = false,
  initialFocusEntityId = null,
  onOpenPreview,
}: KnowledgeGraphCanvasProps) {
  const [searchQ, setSearchQ] = useState('');
  const [typeFilter, setTypeFilter] = useState<string | null>(null);
  const [hideHubs, setHideHubs] = useState(false);
  const [nodeLimit, setNodeLimit] = useState<number>(compact ? 24 : 36);
  const [showEdgeLabels, setShowEdgeLabels] = useState(compact);

  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(initialFocusEntityId);
  const [selectedEdgeId, setSelectedEdgeId] = useState<string | null>(null);
  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);

  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const [isPanning, setIsPanning] = useState(false);
  const [layoutNonce, setLayoutNonce] = useState(0);

  const dragNodeRef = useRef<{
    id: string;
    moved: boolean;
    startClientX: number;
    startClientY: number;
  } | null>(null);
  const panRef = useRef<{ active: boolean; startX: number; startY: number; origX: number; origY: number }>({
    active: false,
    startX: 0,
    startY: 0,
    origX: 0,
    origY: 0,
  });

  useEffect(() => {
    if (initialFocusEntityId) {
      setSelectedNodeId(initialFocusEntityId);
      setSelectedEdgeId(null);
    }
  }, [initialFocusEntityId]);

  const availableTypes = useMemo(() => {
    const map = new Map<string, number>();
    for (const e of entities) {
      map.set(e.type, (map.get(e.type) ?? 0) + 1);
    }
    return Array.from(map.entries());
  }, [entities]);

  const visibleNodes = useMemo(() => {
    const q = searchQ.trim().toLowerCase();
    const filtered = entities.filter((e) => {
      if (hideHubs && e.is_hub) return false;
      if (typeFilter && e.type !== typeFilter) return false;
      if (q) {
        const hitName =
          e.name.toLowerCase().includes(q) ||
          e.normalized_name.toLowerCase().includes(q) ||
          e.aliases.some((a) => a.toLowerCase().includes(q));
        if (!hitName) return false;
      }
      return true;
    });

    const sliced = filtered.slice(0, nodeLimit);
    if (
      initialFocusEntityId &&
      !sliced.some((n) => n.id === initialFocusEntityId)
    ) {
      const focusEnt = entities.find((e) => e.id === initialFocusEntityId);
      if (focusEnt) return [focusEnt, ...sliced.slice(0, Math.max(0, nodeLimit - 1))];
    }
    return sliced;
  }, [entities, hideHubs, initialFocusEntityId, nodeLimit, searchQ, typeFilter]);

  const visibleEdges = useMemo(() => {
    const nodeIds = new Set(visibleNodes.map((n) => n.id));
    return relations.filter(
      (r) =>
        r.source.id !== r.target.id &&
        nodeIds.has(r.source.id) &&
        nodeIds.has(r.target.id),
    );
  }, [relations, visibleNodes]);

  const [positions, setPositions] = useState<Record<string, NodePos>>({});

  useEffect(() => {
    if (visibleNodes.length === 0) {
      setPositions({});
      return;
    }

    let current = buildInitialPositions(visibleNodes);
    const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    if (reducedMotion || typeof window.requestAnimationFrame !== 'function') {
      for (let t = 0; t < 75; t++) {
        current = stepSimulation(current, visibleNodes, visibleEdges, null);
      }
      setPositions(current);
      return;
    }

    // Pre-warm 35 steps so first painted frame is already structured, then settle smoothly
    for (let t = 0; t < 35; t++) {
      current = stepSimulation(current, visibleNodes, visibleEdges, null);
    }
    setPositions(current);

    let tick = 0;
    let rafId = 0;
    const animate = () => {
      if (tick >= 70) return;
      tick += 1;
      setPositions((prev) =>
        stepSimulation(prev, visibleNodes, visibleEdges, dragNodeRef.current?.id ?? null),
      );
      rafId = window.requestAnimationFrame(animate);
    };
    rafId = window.requestAnimationFrame(animate);
    return () => window.cancelAnimationFrame(rafId);
  }, [layoutNonce, visibleEdges, visibleNodes]);

  // Auto-select first entity when loaded if nothing selected yet
  useEffect(() => {
    if (!selectedNodeId && !selectedEdgeId && visibleNodes.length > 0) {
      const focus =
        visibleNodes.find((n) => !n.is_hub) ?? visibleNodes[0];
      if (focus) setSelectedNodeId(focus.id);
    }
  }, [selectedEdgeId, selectedNodeId, visibleNodes]);

  const focusId = hoveredNodeId ?? selectedNodeId;

  const neighborSet = useMemo(() => {
    const set = new Set<string>();
    if (!focusId) return set;
    set.add(focusId);
    for (const r of visibleEdges) {
      if (r.source.id === focusId) set.add(r.target.id);
      if (r.target.id === focusId) set.add(r.source.id);
    }
    return set;
  }, [focusId, visibleEdges]);

  const entityDetailQuery = useQuery({
    queryKey: qk.entity(spaceId, kbId, selectedNodeId ?? ''),
    queryFn: () => api.graphApi.entity(spaceId, kbId, selectedNodeId!),
    enabled: Boolean(spaceId && kbId && selectedNodeId),
  });

  const relationDetailQuery = useQuery({
    queryKey: qk.relation(spaceId, kbId, selectedEdgeId ?? ''),
    queryFn: () => api.graphApi.relation(spaceId, kbId, selectedEdgeId!),
    enabled: Boolean(spaceId && kbId && selectedEdgeId),
  });

  const handleResetView = useCallback(() => {
    setZoom(1);
    setPan({ x: 0, y: 0 });
  }, []);

  const svgStageRef = useRef<SVGSVGElement | null>(null);

  const clientToSvgPoint = (clientX: number, clientY: number) => {
    const svg = svgStageRef.current;
    if (!svg) return { x: VIEW_W / 2, y: VIEW_H / 2 };
    const rect = svg.getBoundingClientRect();
    const scaleX = VIEW_W / (rect.width || VIEW_W);
    const scaleY = VIEW_H / (rect.height || VIEW_H);
    const rawX = (clientX - rect.left) * scaleX;
    const rawY = (clientY - rect.top) * scaleY;
    return {
      x: (rawX - pan.x) / zoom,
      y: (rawY - pan.y) / zoom,
    };
  };

  if (loading) {
    return (
      <div className="mk-graph-shell" style={{ padding: 48, textAlign: 'center' }}>
        <Spin />
      </div>
    );
  }

  if (entities.length === 0) {
    return (
      <div className="mk-graph-shell" style={{ padding: 32 }}>
        <EmptyState description="当前知识库暂无图谱实体与关系数据" />
      </div>
    );
  }

  const selectedEntity = visibleNodes.find((n) => n.id === selectedNodeId) ?? null;

  return (
    <div className="mk-graph-shell">
      <div className="mk-os-titlebar">
        <span>NEO4J.GRAPH • INTERACTIVE TOPOLOGY INSPECTOR</span>
        <span className="mk-os-titlebar-stripes" />
        <span className="mk-tabular">
          {visibleNodes.length} NODES · {visibleEdges.length} EDGES
        </span>
      </div>

      <div className="mk-graph-toolbar">
        <Space size={8} wrap>
          <Input.Search
            allowClear
            size="small"
            placeholder="定位实体或别名"
            style={{ width: 190 }}
            value={searchQ}
            onChange={(e) => setSearchQ(e.target.value)}
          />
          {!compact && (
            <Select<number>
              size="small"
              value={nodeLimit}
              style={{ width: 112 }}
              onChange={setNodeLimit}
              options={[
                { value: 20, label: '前 20 节点' },
                { value: 36, label: '前 36 节点' },
                { value: 64, label: '全部加载' },
              ]}
            />
          )}
          <Checkbox checked={hideHubs} onChange={(e) => setHideHubs(e.target.checked)}>
            隐藏 Hub 节点
          </Checkbox>
        </Space>

        <Space size={6} wrap>
          <Button
            size="small"
            icon={showEdgeLabels ? <EyeOutlined /> : <EyeInvisibleOutlined />}
            onClick={() => setShowEdgeLabels((v) => !v)}
          >
            关系标签
          </Button>
          <Tooltip title="重新布局">
            <Button
              size="small"
              icon={<ReloadOutlined />}
              aria-label="重新计算图谱布局"
              onClick={() => setLayoutNonce((n) => n + 1)}
            />
          </Tooltip>
          <Tooltip title="放大">
            <Button
              size="small"
              icon={<ZoomInOutlined />}
              aria-label="放大画布"
              onClick={() => setZoom((z) => Math.min(2.2, Number((z + 0.2).toFixed(2))))}
            />
          </Tooltip>
          <Tooltip title="缩小">
            <Button
              size="small"
              icon={<ZoomOutOutlined />}
              aria-label="缩小画布"
              onClick={() => setZoom((z) => Math.max(0.45, Number((z - 0.2).toFixed(2))))}
            />
          </Tooltip>
          <Tooltip title="重置视角">
            <Button
              size="small"
              icon={<FullscreenExitOutlined />}
              aria-label="重置视图"
              onClick={handleResetView}
            />
          </Tooltip>
        </Space>
      </div>

      <div className={`mk-graph-body${compact ? ' is-compact' : ''}`}>
        <div
          className={`mk-graph-stage${isPanning ? ' is-panning' : ''}`}
          onWheel={(e) => {
            if (Math.abs(e.deltaY) < 1) return;
            const delta = e.deltaY < 0 ? 0.1 : -0.1;
            setZoom((z) => Math.max(0.45, Math.min(2.2, Number((z + delta).toFixed(2)))));
          }}
          onPointerDown={(e) => {
            if (dragNodeRef.current) return;
            panRef.current = {
              active: true,
              startX: e.clientX,
              startY: e.clientY,
              origX: pan.x,
              origY: pan.y,
            };
            setIsPanning(true);
            e.currentTarget.setPointerCapture(e.pointerId);
          }}
          onPointerMove={(e) => {
            if (dragNodeRef.current) {
              const drag = dragNodeRef.current;
              const dx = Math.abs(e.clientX - drag.startClientX);
              const dy = Math.abs(e.clientY - drag.startClientY);
              if (dx > 3 || dy > 3) drag.moved = true;

              const pt = clientToSvgPoint(e.clientX, e.clientY);
              setPositions((prev) => {
                const existing = prev[drag.id];
                if (!existing) return prev;
                return {
                  ...prev,
                  [drag.id]: {
                    x: Math.max(30, Math.min(VIEW_W - 30, pt.x)),
                    y: Math.max(30, Math.min(VIEW_H - 30, pt.y)),
                    vx: 0,
                    vy: 0,
                  },
                };
              });
              return;
            }
            if (panRef.current.active) {
              const dx = e.clientX - panRef.current.startX;
              const dy = e.clientY - panRef.current.startY;
              setPan({ x: panRef.current.origX + dx, y: panRef.current.origY + dy });
            }
          }}
          onPointerUp={() => {
            if (dragNodeRef.current) {
              if (!dragNodeRef.current.moved) {
                setSelectedNodeId(dragNodeRef.current.id);
                setSelectedEdgeId(null);
              }
              dragNodeRef.current = null;
            }
            panRef.current.active = false;
            setIsPanning(false);
          }}
        >
          <span className="mk-bracket tl" />
          <span className="mk-bracket tr" />
          <span className="mk-bracket bl" />
          <span className="mk-bracket br" />

          <svg
            ref={svgStageRef}
            className="mk-graph-svg"
            viewBox={`0 0 ${VIEW_W} ${VIEW_H}`}
            preserveAspectRatio="xMidYMid meet"
          >
            <g transform={`translate(${pan.x}, ${pan.y}) scale(${zoom})`}>
              {/* Edges */}
              {visibleEdges.map((edge) => {
                const sPos = positions[edge.source.id];
                const tPos = positions[edge.target.id];
                if (!sPos || !tPos) return null;

                const touchesFocus =
                  Boolean(focusId) &&
                  (edge.source.id === focusId || edge.target.id === focusId);
                const isSelectedEdge = selectedEdgeId === edge.id;
                const isDimmed = Boolean(focusId) && !touchesFocus && !isSelectedEdge;

                const mx = (sPos.x + tPos.x) / 2;
                const my = (sPos.y + tPos.y) / 2;

                return (
                  <g key={edge.id}>
                    <line
                      x1={sPos.x}
                      y1={sPos.y}
                      x2={tPos.x}
                      y2={tPos.y}
                      className={`mk-graph-edge${touchesFocus || isSelectedEdge ? ' is-highlighted' : ''}${isDimmed ? ' is-dimmed' : ''}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        setSelectedEdgeId(edge.id);
                        setSelectedNodeId(null);
                      }}
                    />
                    {(showEdgeLabels || touchesFocus || isSelectedEdge) && !isDimmed && (
                      <g
                        style={{ pointerEvents: 'none' }}
                        transform={`translate(${mx}, ${my})`}
                      >
                        <rect
                          x={-26}
                          y={-9}
                          width={52}
                          height={17}
                          fill="#fefefe"
                          stroke="#1e1e1e"
                          strokeWidth={0.8}
                        />
                        <text
                          textAnchor="middle"
                          dy="3"
                          fontSize="9.5"
                          fontFamily="var(--mk-font-mono)"
                          fill="#1e1e1e"
                        >
                          {edge.type}
                        </text>
                      </g>
                    )}
                  </g>
                );
              })}

              {/* Nodes */}
              {visibleNodes.map((ent) => {
                const pos = positions[ent.id];
                if (!pos) return null;

                const r = getNodeRadius(ent);
                const { fill, text } = getTypeStyle(ent.type);
                const isSelected = selectedNodeId === ent.id;
                const isNeighbor = neighborSet.has(ent.id);
                const isDimmed = Boolean(focusId) && !isNeighbor;

                return (
                  <g
                    key={ent.id}
                    transform={`translate(${pos.x}, ${pos.y})`}
                    role="button"
                    tabIndex={0}
                    aria-label={`实体 ${ent.name} (${ent.type})`}
                    className={`mk-graph-node${isSelected ? ' is-selected' : ''}${isDimmed ? ' is-dimmed' : ''}`}
                    onMouseEnter={() => setHoveredNodeId(ent.id)}
                    onMouseLeave={() => setHoveredNodeId(null)}
                    onPointerDown={(e) => {
                      e.stopPropagation();
                      dragNodeRef.current = {
                        id: ent.id,
                        moved: false,
                        startClientX: e.clientX,
                        startClientY: e.clientY,
                      };
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        setSelectedNodeId(ent.id);
                        setSelectedEdgeId(null);
                      }
                    }}
                  >
                    <circle r={r + 5} className="mk-graph-node-ring" />
                    {/* Hard Retro offset shadow beneath active/hub nodes */}
                    {(isSelected || ent.is_hub) && (
                      <circle cx={3} cy={3} r={r} fill="#1e1e1e" opacity={0.35} />
                    )}
                    <circle
                      r={r}
                      fill={fill}
                      stroke="#1e1e1e"
                      strokeWidth={isSelected ? 2.5 : 1.5}
                    />
                    {ent.is_hub && (
                      <text
                        textAnchor="middle"
                        dy="3.5"
                        fontSize="9"
                        fontWeight="700"
                        fontFamily="var(--mk-font-mono)"
                        fill={text}
                      >
                        HUB
                      </text>
                    )}
                    <g transform={`translate(0, ${r + 13})`}>
                      <rect
                        x={-Math.min(54, Math.max(24, ent.name.length * 6 + 8))}
                        y={-10}
                        width={Math.min(108, Math.max(48, ent.name.length * 12 + 16))}
                        height={17}
                        fill={isSelected ? '#1e1e1e' : 'rgba(254,254,254,0.92)'}
                        stroke={isSelected ? '#1e1e1e' : 'rgba(30,30,30,0.22)'}
                        strokeWidth={0.8}
                      />
                      <text
                        textAnchor="middle"
                        dy="2"
                        fontSize="10.5"
                        fontWeight={isSelected ? '600' : '500'}
                        fill={isSelected ? '#fefefe' : '#1e1e1e'}
                      >
                        {ent.name.length > 9 ? `${ent.name.slice(0, 8)}…` : ent.name}
                      </text>
                    </g>
                  </g>
                );
              })}
            </g>
          </svg>

          {/* Bottom-left Interactive Type Filter Legend & Zoom HUD */}
          <div className="mk-graph-hud">
            <span className="mk-mono" style={{ fontSize: 11, color: '#5a5a5a' }}>
              {Math.round(zoom * 100)}%
            </span>
            {availableTypes.map(([typeName, count]) => {
              const active = typeFilter === typeName;
              const { fill } = getTypeStyle(typeName);
              return (
                <button
                  key={typeName}
                  type="button"
                  className={`mk-graph-legend-btn${active ? ' is-active' : ''}`}
                  onClick={() => setTypeFilter(active ? null : typeName)}
                >
                  <span
                    style={{
                      width: 8,
                      height: 8,
                      background: fill,
                      border: '1px solid #1e1e1e',
                      display: 'inline-block',
                    }}
                  />
                  <span>
                    {typeName} ({count})
                  </span>
                </button>
              );
            })}
            <span className="mk-mono" style={{ fontSize: 10.5, color: '#5a5a5a' }}>
              拖拽节点 / 滚轮缩放
            </span>
          </div>
        </div>

        {/* Right Inspector Rail */}
        <aside className="mk-graph-inspector" aria-label="图谱节点与证据检查器">
          {selectedEdgeId ? (
            relationDetailQuery.isLoading ? (
              <Skeleton active paragraph={{ rows: 5 }} />
            ) : relationDetailQuery.data ? (
              <Space direction="vertical" size={12} style={{ width: '100%' }}>
                <span className="mk-inv-tag">RELATION INSPECTOR</span>
                <Typography.Title level={5} style={{ margin: 0 }}>
                  {relationDetailQuery.data.source.name} —[{relationDetailQuery.data.type}]→{' '}
                  {relationDetailQuery.data.target.name}
                </Typography.Title>
                <Space size={6} wrap>
                  <Tag color="blue">{relationDetailQuery.data.type}</Tag>
                  <Tag>有效证据 {relationDetailQuery.data.evidence_count}</Tag>
                  {relationDetailQuery.data.confidence !== null &&
                    relationDetailQuery.data.confidence !== undefined && (
                      <Tag>置信度 {relationDetailQuery.data.confidence.toFixed(2)}</Tag>
                    )}
                </Space>

                <div>
                  <div className="mk-mono" style={{ fontSize: 11.5, marginBottom: 8, color: '#5a5a5a' }}>
                    关联切片证据 ({relationDetailQuery.data.evidence.length})
                  </div>
                  <Space direction="vertical" size={8} style={{ width: '100%' }}>
                    {relationDetailQuery.data.evidence.map((ev) => (
                      <div key={ev.chunk_id} className="mk-graph-ev-card">
                        <Space wrap size={4} style={{ marginBottom: 4 }}>
                          <Typography.Text strong style={{ fontSize: 12.5 }}>
                            {ev.document_title}
                          </Typography.Text>
                          <LocatorBadge
                            locator={ev.locator}
                            onClick={() =>
                              onOpenPreview({
                                versionId: ev.version_id,
                                title: ev.document_title,
                                locator: ev.locator,
                              })
                            }
                          />
                        </Space>
                        <Typography.Paragraph style={{ margin: 0, fontSize: 12 }}>
                          {ev.text}
                        </Typography.Paragraph>
                      </div>
                    ))}
                  </Space>
                </div>
              </Space>
            ) : (
              <EmptyState description="未找到关系详情" />
            )
          ) : selectedNodeId ? (
            entityDetailQuery.isLoading ? (
              <Skeleton active paragraph={{ rows: 6 }} />
            ) : entityDetailQuery.data ? (
              <Space direction="vertical" size={14} style={{ width: '100%' }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span className="mk-inv-tag">ENTITY INSPECTOR</span>
                  <Link
                    to={`/s/${spaceId}/kb/${kbId}/graph/entities/${entityDetailQuery.data.id}`}
                    style={{ fontSize: 12, fontWeight: 600 }}
                  >
                    完整详情 →
                  </Link>
                </div>

                <div>
                  <Space wrap align="center">
                    <Typography.Title level={5} style={{ margin: 0 }}>
                      {entityDetailQuery.data.name}
                    </Typography.Title>
                    <Tag>{entityDetailQuery.data.type}</Tag>
                    {entityDetailQuery.data.is_hub && <Tag color="error">HUB</Tag>}
                  </Space>
                  <div className="mk-mono" style={{ fontSize: 11.5, color: '#5a5a5a', marginTop: 4 }}>
                    norm: {entityDetailQuery.data.normalized_name} · 度数 {entityDetailQuery.data.degree}
                  </div>
                  {entityDetailQuery.data.aliases.length > 0 && (
                    <Space size={4} wrap style={{ marginTop: 6 }}>
                      {entityDetailQuery.data.aliases.map((al) => (
                        <Tag key={al} style={{ fontSize: 11 }}>
                          {al}
                        </Tag>
                      ))}
                    </Space>
                  )}
                </div>

                <div>
                  <div className="mk-mono" style={{ fontSize: 11.5, marginBottom: 8, color: '#5a5a5a' }}>
                    一跳关联 ({entityDetailQuery.data.top_relations.length})
                  </div>
                  <Space size={6} wrap>
                    {entityDetailQuery.data.top_relations.slice(0, 8).map((rel) => {
                      const peer =
                        rel.source.id === entityDetailQuery.data.id ? rel.target : rel.source;
                      return (
                        <button
                          key={rel.id}
                          type="button"
                          className="mk-graph-neighbor-btn"
                          onClick={() => {
                            setSelectedNodeId(peer.id);
                            setSelectedEdgeId(null);
                          }}
                        >
                          <span className="mk-mono" style={{ fontSize: 10.5, color: '#5a5a5a' }}>
                            [{rel.type}]
                          </span>
                          <span>{peer.name}</span>
                        </button>
                      );
                    })}
                  </Space>
                </div>

                <div>
                  <div className="mk-mono" style={{ fontSize: 11.5, marginBottom: 8, color: '#5a5a5a' }}>
                    有效来源证据 ({entityDetailQuery.data.evidence.filter((e) => e.valid).length})
                  </div>
                  <Space direction="vertical" size={8} style={{ width: '100%' }}>
                    {entityDetailQuery.data.evidence
                      .filter((ev) => ev.valid)
                      .slice(0, 4)
                      .map((ev) => (
                        <div key={ev.chunk_id} className="mk-graph-ev-card">
                          <Space wrap size={4} style={{ marginBottom: 4 }}>
                            <Typography.Text strong style={{ fontSize: 12.5 }}>
                              {ev.document_title}
                            </Typography.Text>
                            <LocatorBadge
                              locator={ev.locator}
                              onClick={() =>
                                onOpenPreview({
                                  versionId: ev.version_id,
                                  title: ev.document_title,
                                  locator: ev.locator,
                                })
                              }
                            />
                          </Space>
                          <Typography.Paragraph style={{ margin: 0, fontSize: 12 }}>
                            {ev.text}
                          </Typography.Paragraph>
                        </div>
                      ))}
                  </Space>
                </div>
              </Space>
            ) : selectedEntity ? (
              <Space direction="vertical" size={10}>
                <span className="mk-inv-tag">ENTITY</span>
                <Typography.Title level={5}>{selectedEntity.name}</Typography.Title>
              </Space>
            ) : (
              <EmptyState description="点击左侧画布中的节点或连线查看详情与原文证据" />
            )
          ) : (
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              <DeploymentUnitOutlined style={{ fontSize: 28, color: '#1e1e1e' }} />
              <Typography.Text strong>图谱节点与证据检查器</Typography.Text>
              <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                点击画布中的任意实体节点或连线，可高亮一跳关联子图、浏览关系路径并点击来源定位直达原文预览。
              </Typography.Text>
              <AimOutlined style={{ display: 'none' }} />
            </Space>
          )}
        </aside>
      </div>
    </div>
  );
}
