import type {
  Chunk,
  DocumentDetail,
  SearchHit,
  SearchRequest,
  SearchResponse,
  Stage,
  VersionSummary,
} from '@/api/types';
import type { MockDatabase } from './db';

export function advanceSimulations(db: MockDatabase, now = Date.now()): void {
  let mutated = false;

  for (const doc of db.documents) {
    // 0. 恢复沿用原版本，等待模拟的发布完成后才退出撤下状态。
    const restoreSim = db.simMeta[`restore:${doc.id}`];
    if (restoreSim && doc.restore_state === 'pending' && doc.withdrawn && doc.current_version && now - restoreSim.sim_started_at >= 3000) {
      const kb = db.kbs.find((k) => k.id === doc.kb_id);
      if (kb) kb.published_seq += 1;
      const current = doc.current_version;
      current.publish_state = 'published';
      current.published_at = new Date(now).toISOString();
      for (const version of db.versions[doc.id] ?? []) {
        if (version.id === current.id) Object.assign(version, current);
        else if (version.number > current.number) version.publish_state = 'superseded';
      }
      const latest = (db.versions[doc.id] ?? []).find((v) => v.id === doc.latest_version.id);
      if (latest) doc.latest_version = latest;
      doc.searchable = true;
      doc.withdrawn = null;
      delete doc.restore_state;
      delete db.simMeta[`restore:${doc.id}`];
      mutated = true;
    }

    // 1. 元数据异步投影：3s 后同步完成
    const metaSim = db.simMeta[`meta:${doc.id}`];
    if (metaSim && doc.metadata_sync === 'pending' && now - metaSim.sim_started_at >= 3000) {
      doc.metadata_sync = 'synced';
      delete db.simMeta[`meta:${doc.id}`];
      mutated = true;
    }

    const docVersions = db.versions[doc.id] ?? [];
    for (const ver of docVersions) {
      // 2. 切片索引异步同步：2.5s 后同步完成
      const verChunks = db.chunks[ver.id] ?? [];
      for (const chunk of verChunks) {
        const chunkSim = db.simMeta[`chunk:${chunk.id}`];
        if (chunkSim && now - chunkSim.sim_started_at >= 2500) {
          chunk.index_sync = {
            bm25: 'synced',
            vector: 'synced',
            graph: ver.graph_status === 'disabled' ? 'n/a' : 'synced',
          };
          delete db.simMeta[`chunk:${chunk.id}`];
          mutated = true;
        }
      }

      // 3. 入库版本处理时间线推导
      const sim = db.simMeta[`ver:${ver.id}`];
      if (!sim || ver.processing_status === 'cancelled' || ver.processing_status === 'failed') continue;

      const elapsed = now - sim.sim_started_at;
      const kb = db.kbs.find((k) => k.id === doc.kb_id);
      const graphEnabled = Boolean(kb?.channels.graph);
      const attemptList = db.attempts[ver.id] ?? [];
      const latestAttempt = attemptList[0];

      if (sim.should_fail && elapsed >= 2500) {
        ver.processing_status = 'failed';
        ver.current_stage = 'parse';
        ver.error = { code: 'processing_failed', message: '文件已损坏或无法解析' };
        ver.graph_status = graphEnabled ? 'failed' : 'disabled';
        if (latestAttempt) {
          latestAttempt.status = 'failed';
          latestAttempt.finished_at = new Date(now).toISOString();
          markStage(latestAttempt.stages, 'store', 'succeeded');
          markStage(latestAttempt.stages, 'parse', 'failed', '文件已损坏或无法解析');
        }
        mutated = true;
        continue;
      }

      if (elapsed < 2000) {
        ver.processing_status = 'queued';
        ver.current_stage = 'store';
      } else if (elapsed < 5000) {
        ver.processing_status = 'processing';
        ver.current_stage = sim.has_ocr ? 'ocr' : 'parse';
        ver.progress = { done: Math.min(90, Math.floor((elapsed - 2000) / 30)), total: 100 };
        if (latestAttempt) {
          latestAttempt.status = 'processing';
          markStage(latestAttempt.stages, 'store', 'succeeded');
          markStage(latestAttempt.stages, 'parse', elapsed > 3200 ? 'succeeded' : 'running');
          if (sim.has_ocr) {
            markStage(latestAttempt.stages, 'ocr', elapsed > 3200 ? 'running' : 'pending');
          }
        }
      } else if (elapsed < 8000) {
        ver.processing_status = 'indexing';
        ver.current_stage = 'index_vector';
        ver.progress = { done: 80, total: 100 };
        if (latestAttempt) {
          latestAttempt.status = 'indexing';
          markStage(latestAttempt.stages, 'parse', 'succeeded');
          markStage(latestAttempt.stages, 'chunk', 'succeeded');
          markStage(latestAttempt.stages, 'embed', 'succeeded');
          markStage(latestAttempt.stages, 'index_bm25', 'succeeded');
          markStage(latestAttempt.stages, 'index_vector', 'running');
        }
      } else {
        // >= 8s completed
        if (ver.processing_status !== 'completed') {
          ver.processing_status = 'completed';
          ver.current_stage = null;
          ver.progress = null;
          if (!db.chunks[ver.id] || db.chunks[ver.id]!.length === 0) {
            const generated = buildSimulatedChunks(doc, ver);
            db.chunks[ver.id] = generated;
            ver.chunk_count = generated.length;
          }
          if (latestAttempt) {
            latestAttempt.status = 'completed';
            latestAttempt.finished_at = new Date(now).toISOString();
            for (const s of latestAttempt.stages) {
              if (s.name !== 'graph_extract' && s.name !== 'publish' && s.status !== 'skipped') {
                s.status = 'succeeded';
              }
            }
          }
          mutated = true;
        }

        if (elapsed < 10_000) {
          if (ver.publish_state !== 'publishing') {
            ver.publish_state = 'publishing';
            mutated = true;
          }
        } else if (ver.publish_state !== 'published' && !doc.withdrawn) {
          ver.publish_state = 'published';
          ver.published_at = new Date(now).toISOString();
          for (const prev of docVersions) {
            if (prev.id !== ver.id && prev.publish_state === 'published') {
              prev.publish_state = 'superseded';
            }
          }
          doc.current_version = ver;
          doc.searchable = true;
          if (kb) {
            kb.published_seq += 1;
          }
          if (latestAttempt) {
            markStage(latestAttempt.stages, 'publish', 'succeeded');
          }
          mutated = true;
        }

        if (graphEnabled) {
          if (elapsed < 15_000) {
            if (ver.graph_status !== 'running') {
              ver.graph_status = 'running';
              if (latestAttempt) markStage(latestAttempt.stages, 'graph_extract', 'running');
              mutated = true;
            }
          } else {
            if (ver.graph_status !== 'ready') {
              ver.graph_status = 'ready';
              if (latestAttempt) markStage(latestAttempt.stages, 'graph_extract', 'succeeded');
              delete db.simMeta[`ver:${ver.id}`];
              mutated = true;
            }
          }
        } else if (elapsed >= 10_000) {
          ver.graph_status = 'disabled';
          delete db.simMeta[`ver:${ver.id}`];
          mutated = true;
        }
      }
    }
  }

  if (mutated) {
    // caller saves if needed
  }
}

function markStage(
  stages: Stage[],
  name: Stage['name'],
  status: Stage['status'],
  errMsg?: string,
): void {
  const stage = stages.find((s) => s.name === name);
  if (!stage) return;
  stage.status = status;
  if (errMsg) {
    stage.error = { code: 'processing_failed', message: errMsg };
  }
}

function buildSimulatedChunks(doc: DocumentDetail, ver: VersionSummary): Chunk[] {
  const list: Chunk[] = [];
  for (let i = 1; i <= 5; i += 1) {
    const text = `${doc.title}（v${ver.number}）第 ${i} 片段：系统自动解析与分块生成的检索正文。`;
    list.push({
      id: `${ver.id}-c-${i}`,
      version_id: ver.id,
      document_id: doc.id,
      ordinal: i,
      text,
      char_count: text.length,
      heading_path: [doc.title, `第 ${i} 节`],
      locator:
        ver.format === 'pdf'
          ? { kind: 'pdf', page: i }
          : { kind: 'docx', heading_path: [doc.title, `第 ${i} 节`], paragraph: i },
      status: 'enabled',
      revision: 1,
      edited: false,
      index_sync: {
        bm25: 'synced',
        vector: 'synced',
        graph: ver.graph_status === 'disabled' ? 'n/a' : 'pending',
      },
      editable: true,
      updated_at: new Date().toISOString(),
    });
  }
  return list;
}

export function simulateSearch(
  db: MockDatabase,
  req: SearchRequest,
  requestId: string,
): SearchResponse {
  const kbMap = new Map(db.kbs.map((k) => [k.id, k]));
  const queryLower = req.query.trim().toLowerCase();
  const isDegradedTest = req.query.includes('降级');

  const candidateDocs = db.documents.filter((doc) => {
    if (!req.kb_ids.includes(doc.kb_id)) return false;
    if (!doc.searchable || !doc.current_version || doc.withdrawn) return false;
    if (req.filters?.tags_any && req.filters.tags_any.length > 0) {
      if (!req.filters.tags_any.some((tag) => doc.tags.includes(tag))) return false;
    }
    if (req.filters?.doc_types && req.filters.doc_types.length > 0) {
      const dt = doc.builtin.doc_type ?? '';
      if (!req.filters.doc_types.includes(dt)) return false;
    }
    return true;
  });

  const activeChunks: Array<{ doc: DocumentDetail; chunk: Chunk }> = [];
  for (const doc of candidateDocs) {
    const cur = doc.current_version;
    if (!cur) continue;
    const list = (db.chunks[cur.id] ?? []).filter((c) => c.status === 'enabled');
    for (const chunk of list) {
      activeChunks.push({ doc, chunk });
    }
  }

  // BM25 关键词打分
  const tokens = queryLower.split(/\s+/).filter(Boolean);
  const bm25Ranked = activeChunks
    .map(({ doc, chunk }) => {
      const lower = chunk.text.toLowerCase();
      let hits = 0;
      if (lower.includes(queryLower)) hits += 5;
      for (const tok of tokens) {
        if (lower.includes(tok)) hits += 2;
      }
      // 常用中文关键词兜底匹配
      for (const kw of ['差旅', '报销', '3000', '审批', '住宿', '安全', '采购']) {
        if (req.query.includes(kw) && chunk.text.includes(kw)) hits += 3;
      }
      return { doc, chunk, score: hits };
    })
    .filter((item) => req.channels.bm25 && item.score > 0)
    .sort((a, b) => b.score - a.score);

  // 向量确定性打分（模拟）
  const vectorRanked =
    req.channels.vector && !isDegradedTest
      ? activeChunks
          .map(({ doc, chunk }, idx) => {
            const bonus = chunk.text.includes('差旅') || chunk.text.includes('报销') ? 0.45 : 0;
            const simScore = 0.52 + bonus - ((idx % 17) * 0.015);
            return { doc, chunk, score: Math.max(0.1, Number(simScore.toFixed(4))) };
          })
          .sort((a, b) => b.score - a.score)
      : [];

  // 图谱子串匹配实体并扩展非 Hub 节点
  const matchedEntities: NonNullable<NonNullable<SearchResponse['diagnostics']>['graph']>['matched_entities'] = [];
  const skippedHubs: NonNullable<NonNullable<SearchResponse['diagnostics']>['graph']>['skipped_hubs'] = [];
  const graphChunkIds = new Map<string, string[]>();

  if (req.channels.graph) {
    for (const kbId of req.kb_ids) {
      const kb = kbMap.get(kbId);
      if (!kb?.channels.graph) continue;
      for (const ent of db.entities[kbId] ?? []) {
        const names = [ent.name, ...ent.aliases];
        const hitName = names.find((n) => n.length >= 2 && req.query.includes(n));
        if (!hitName) continue;
        matchedEntities.push({
          id: ent.id,
          name: ent.name,
          type: ent.type,
          matched_text: hitName,
        });
        if (ent.is_hub) {
          skippedHubs.push({ id: ent.id, name: ent.name, degree: ent.degree });
          continue;
        }
        const evList = (db.entityEvidence[ent.id] ?? []).filter((ev) => ev.valid);
        for (const ev of evList) {
          const existing = graphChunkIds.get(ev.chunk_id) ?? [];
          if (!existing.includes(ent.name)) existing.push(ent.name);
          graphChunkIds.set(ev.chunk_id, existing);
        }
      }
    }
  }

  // RRF 融合
  const rrfK = 60;
  const fused = new Map<
    string,
    {
      doc: DocumentDetail;
      chunk: Chunk;
      fusedScore: number;
      bm25?: { rank: number; score: number };
      vector?: { rank: number; score: number };
      graph?: { rank: number; via_entities: string[] };
    }
  >();

  const ensureEntry = (doc: DocumentDetail, chunk: Chunk) => {
    let entry = fused.get(chunk.id);
    if (!entry) {
      entry = { doc, chunk, fusedScore: 0 };
      fused.set(chunk.id, entry);
    }
    return entry;
  };

  bm25Ranked.slice(0, 30).forEach((item, idx) => {
    const entry = ensureEntry(item.doc, item.chunk);
    const rank = idx + 1;
    entry.bm25 = { rank, score: item.score };
    entry.fusedScore += 1 / (rrfK + rank);
  });

  vectorRanked.slice(0, 30).forEach((item, idx) => {
    const entry = ensureEntry(item.doc, item.chunk);
    const rank = idx + 1;
    entry.vector = { rank, score: item.score };
    entry.fusedScore += 1 / (rrfK + rank);
  });

  let graphRank = 1;
  for (const { doc, chunk } of activeChunks) {
    const via = graphChunkIds.get(chunk.id);
    if (!via || via.length === 0) continue;
    const entry = ensureEntry(doc, chunk);
    entry.graph = { rank: graphRank, via_entities: via };
    entry.fusedScore += 1 / (rrfK + graphRank);
    graphRank += 1;
  }

  const sorted = Array.from(fused.values())
    .sort((a, b) => b.fusedScore - a.fusedScore)
    .slice(0, req.top_k);

  const hits: SearchHit[] = sorted.map((entry, idx) => {
    const highlights: Array<[number, number]> = [];
    const pos = entry.chunk.text.toLowerCase().indexOf(queryLower);
    if (pos >= 0 && queryLower.length > 0) {
      highlights.push([pos, pos + queryLower.length]);
    } else {
      for (const kw of ['差旅费', '报销', '3000', '审批']) {
        const kPos = entry.chunk.text.indexOf(kw);
        if (kPos >= 0 && req.query.includes(kw)) {
          highlights.push([kPos, kPos + kw.length]);
        }
      }
    }

    return {
      rank: idx + 1,
      chunk_id: entry.chunk.id,
      document_id: entry.doc.id,
      version_id: entry.chunk.version_id,
      kb_id: entry.doc.kb_id,
      document_title: entry.doc.title,
      version_number: entry.doc.current_version?.number ?? 1,
      text: entry.chunk.text,
      highlights,
      heading_path: entry.chunk.heading_path,
      locator: entry.chunk.locator,
      score: {
        fused: Number(entry.fusedScore.toFixed(5)),
        rerank: req.rerank === 'auto' && !isDegradedTest ? Number((0.95 - idx * 0.04).toFixed(4)) : null,
      },
      channels: {
        bm25: entry.bm25 ?? null,
        vector: entry.vector ?? null,
        graph: entry.graph ?? null,
      },
    };
  });

  const publishedSeq: Record<string, number> = {};
  for (const kbId of req.kb_ids) {
    const kb = kbMap.get(kbId);
    if (kb) publishedSeq[kbId] = kb.published_seq;
  }

  const degraded: NonNullable<SearchResponse['diagnostics']>['degraded'] = [];
  if (isDegradedTest) {
    degraded.push({
      channel: 'embed_query',
      code: 'timeout',
      message: '查询向量化超时，已自动降级为 BM25 关键词与图谱结果',
    });
  }

  return {
    hits,
    request_id: requestId,
    diagnostics: req.debug
      ? {
          published_seq: publishedSeq,
          degraded,
          truncated: false,
          retried_due_to_publish_switch: false,
          timings_ms: {
            total: isDegradedTest ? 185 : 74,
            embed_query: req.channels.vector ? (isDegradedTest ? 120 : 18) : undefined,
            bm25: req.channels.bm25 ? 14 : undefined,
            vector: req.channels.vector && !isDegradedTest ? 22 : undefined,
            graph: req.channels.graph ? 11 : undefined,
            fusion: 3,
            rerank: req.rerank === 'auto' && !isDegradedTest ? 19 : undefined,
            hydrate: 6,
          },
          candidates: {
            bm25: bm25Ranked.length,
            vector: vectorRanked.length,
            graph: graphChunkIds.size,
            after_fusion: fused.size,
            after_filter: fused.size,
            returned: hits.length,
          },
          graph: req.channels.graph
            ? {
                matched_entities: matchedEntities,
                skipped_hubs: skippedHubs,
                expanded_relations: matchedEntities.filter(
                  (m) => !skippedHubs.some((h) => h.id === m.id),
                ).length * 4,
              }
            : null,
          rerank: {
            status: isDegradedTest ? 'failed' : req.rerank === 'off' ? 'disabled' : 'not_configured',
          },
          channel_results: {
            bm25: bm25Ranked.slice(0, 10).map((r, i) => ({
              chunk_id: r.chunk.id,
              rank: i + 1,
              score: r.score,
            })),
            vector: vectorRanked.slice(0, 10).map((r, i) => ({
              chunk_id: r.chunk.id,
              rank: i + 1,
              score: r.score,
            })),
          },
        }
      : undefined,
  };
}

export function shouldTriggerMockChaos(): boolean {
  if (import.meta.env.MODE === 'test') return false;
  try {
    if (typeof localStorage !== 'undefined' && localStorage.getItem('mk.mock.chaos') === '0') {
      return false;
    }
  } catch {
    return false;
  }
  return Math.random() < 0.05;
}
