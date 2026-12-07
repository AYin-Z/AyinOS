import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps';
import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  Panel,
  ReactFlow,
  ReactFlowProvider,
  type Node,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import {
  Compass,
  FileCode2,
  Flag,
  FlaskConical,
  GitBranch,
  Layers,
  Pause,
  Play,
  RefreshCw,
  Search,
  ShieldCheck,
  Sparkles,
  Target,
  X,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { z } from 'zod';
import { buildDomainCoverageGraph, buildExplorationGraph } from './graphBuilder';
import { minimapNodeColor, NODE_TYPES } from './nodes';
import {
  STATUS_LABELS,
  type ForgeNodeData,
  type ForgeSnapshot,
  type IntentDetail,
  type SearchHit,
} from './types';

type TabId = 'explore' | 'domains' | 'feed';

const app = new App({ name: 'Ayin Forge', version: '0.2.0' }, {});

function AyinForgeApp() {
  const [snapshot, setSnapshot] = useState<ForgeSnapshot | null>(null);
  const [bootError, setBootError] = useState<string | null>(null);
  const [tab, setTab] = useState<TabId>('explore');
  const [filterDomain, setFilterDomain] = useState<string | null>(null);
  const [selectedDetail, setSelectedDetail] = useState<IntentDetail | null>(null);
  const [showLegend, setShowLegend] = useState<boolean>(true);
  const [autoPoll, setAutoPoll] = useState<boolean>(false);
  const [targetMilestone, setTargetMilestone] = useState<string>('M3');
  const [canMessage, setCanMessage] = useState<boolean>(false);
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [toast, setToast] = useState<string>('');
  const toastTimer = useRef<number | null>(null);

  const notify = useCallback((msg: string) => {
    setToast(msg);
    if (toastTimer.current !== null) window.clearTimeout(toastTimer.current);
    toastTimer.current = window.setTimeout(() => setToast(''), 2600);
  }, []);

  const fetchIntentDetail = useCallback(async (intentId: string) => {
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_intent_detail',
        arguments: { intent_id: intentId },
      });
      const detail = res.structuredContent as IntentDetail | undefined;
      if (detail?.id) setSelectedDetail(detail);
    } catch (err) {
      notify(`加载详情失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [notify]);

  const fetchSnapshot = useCallback(async () => {
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_snapshot',
        arguments: {},
      });
      const sc = res.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) {
        setSnapshot(sc);
      }
    } catch (err) {
      notify(`刷新失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [notify]);

  useEffect(() => {
    let alive = true;
    app.ontoolresult = (result) => {
      if (!alive) return;
      const sc = result.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) {
        setSnapshot(sc);
        if (sc.selected_intent_id) {
          void fetchIntentDetail(sc.selected_intent_id);
        }
      }
    };

    app.onhostcontextchanged = (ctx) => {
      if (ctx.theme) {
        applyDocumentTheme(ctx.theme);
        document.documentElement.setAttribute('data-theme', ctx.theme);
      }
      if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
    };

    (async () => {
      try {
        await app.connect();
        if (!alive) return;
        const ctx = app.getHostContext();
        if (ctx?.theme) {
          applyDocumentTheme(ctx.theme);
          document.documentElement.setAttribute('data-theme', ctx.theme);
        }
        if (ctx?.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
        const caps = app.getHostCapabilities();
        setCanMessage(Boolean(caps && 'message' in caps && caps.message));
        await fetchSnapshot();
      } catch (err) {
        if (alive) {
          setBootError(err instanceof Error ? err.message : String(err));
        }
      }
    })();

    return () => {
      alive = false;
    };
  }, [fetchIntentDetail, fetchSnapshot]);

  const isAutopilotRunning = Boolean(
    snapshot?.autopilot &&
      (snapshot.autopilot.status === 'running' || snapshot.autopilot.status === 'pausing'),
  );

  useEffect(() => {
    if (!autoPoll && !isAutopilotRunning) return;
    const id = window.setInterval(() => {
      void fetchSnapshot();
    }, 4000);
    return () => window.clearInterval(id);
  }, [autoPoll, isAutopilotRunning, fetchSnapshot]);

  const startAutopilot = useCallback(async () => {
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_autopilot_start',
        arguments: { target_milestone: targetMilestone, max_parallel: 2 },
      });
      const sc = res.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) setSnapshot(sc);
      notify(`已启动 ARTEX 自动推进 → 目标 ${targetMilestone}`);
    } catch (err) {
      notify(`启动失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [notify, targetMilestone]);

  const stopAutopilot = useCallback(async () => {
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_autopilot_stop',
        arguments: {},
      });
      const sc = res.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) setSnapshot(sc);
      notify('已发送暂停指令（停止派发新意图，等待在途工蜂收尾）');
    } catch (err) {
      notify(`暂停失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [notify]);

  const openWorkspaceFile = useCallback(
    async (relOrAbs: string) => {
      if (!snapshot) return;
      const trimmed = relOrAbs.replace(/\/$/, '');
      const fullPath = trimmed.startsWith('/') ? trimmed : `${snapshot.repo.repo}/${trimmed}`;
      try {
        const req = {
          method: 'com.google.antigravity/toggle-aux-pane',
          params: { tabType: 'fileView', uri: `file://${fullPath}` },
        } as unknown as Parameters<typeof app.request>[0];
        const res = await app.request(req, z.object({ isError: z.boolean().optional() }).passthrough());
        if (res.isError) notify(`当前视图不支持打开文件: ${trimmed}`);
      } catch {
        notify(`工作区路径: ${trimmed}`);
      }
    },
    [notify, snapshot],
  );

  const handleStatusChange = useCallback(
    async (intentId: string, status: string) => {
      try {
        const res = await app.callServerTool({
          name: 'forge_ui_set_status',
          arguments: { intent_id: intentId, status },
        });
        const sc = res.structuredContent as { detail?: IntentDetail; snapshot?: ForgeSnapshot } | undefined;
        if (sc?.snapshot) setSnapshot(sc.snapshot);
        if (sc?.detail) setSelectedDetail(sc.detail);
        notify(`${intentId} → ${STATUS_LABELS[status] ?? status}`);
      } catch (err) {
        notify(`更新失败: ${err instanceof Error ? err.message : String(err)}`);
      }
    },
    [notify],
  );

  const askPlannerAdvance = useCallback(
    async (detail: IntentDetail) => {
      if (!canMessage) return;
      try {
        await app.sendMessage({
          role: 'user',
          content: [
            {
              type: 'text',
              text: `请在 Ayin Forge 中推进意图 ${detail.id}（${detail.title}，域 ${detail.domain_id}），完成后更新状态并刷新看板。`,
            },
          ],
        });
        notify(`已通知 Planner 推进 ${detail.id}`);
      } catch (err) {
        notify(`发送失败: ${err instanceof Error ? err.message : String(err)}`);
      }
    },
    [canMessage, notify],
  );

  const runSearch = useCallback(
    async (q: string) => {
      if (!q.trim()) {
        setSearchHits([]);
        return;
      }
      try {
        const res = await app.callServerTool({
          name: 'forge_ui_search',
          arguments: { query: q, limit: 24 },
        });
        const sc = res.structuredContent as { hits?: SearchHit[] } | undefined;
        setSearchHits(sc?.hits ?? []);
      } catch (err) {
        notify(`检索失败: ${err instanceof Error ? err.message : String(err)}`);
      }
    },
    [notify],
  );

  const exploreGraph = useMemo(
    () => (snapshot ? buildExplorationGraph(snapshot, filterDomain) : { nodes: [], edges: [] }),
    [snapshot, filterDomain],
  );

  const domainGraph = useMemo(
    () => (snapshot ? buildDomainCoverageGraph(snapshot) : { nodes: [], edges: [] }),
    [snapshot],
  );

  const onNodeClick = useCallback(
    (_: React.MouseEvent, node: Node<ForgeNodeData>) => {
      const data = node.data;
      if (data.intentId) {
        void fetchIntentDetail(data.intentId);
        return;
      }
      if (data.kind === 'domain' && data.domainId) {
        setFilterDomain(data.domainId);
        setTab('explore');
        notify(`已切换至探索链路并筛选 ${data.domainId}`);
      }
    },
    [fetchIntentDetail, notify],
  );

  if (bootError) {
    return (
      <div className="boot">
        <div style={{ color: 'var(--err)', fontWeight: 700 }}>Ayin Forge 连接失败</div>
        <pre className="log-pre" style={{ maxWidth: 460 }}>{bootError}</pre>
      </div>
    );
  }

  if (!snapshot) {
    return <div className="boot">正在加载 Ayin Forge 探索链路图...</div>;
  }

  const s = snapshot.summary;

  return (
    <div className="app-shell">
      <div className="header-bar">
        <div className="header-left">
          <span className="brand-mark">
            <Sparkles size={15} color="#60a5fa" />
            Ayin Forge
          </span>
          <span className="pill mono">
            <GitBranch size={11} />
            {snapshot.repo.branch}@{snapshot.repo.head_short}
          </span>
          <span className="pill ok">已验 {s.verified}/{s.total_intents}</span>
          {s.running > 0 && <span className="pill run">施工中 {s.running}</span>}
          {s.ready > 0 && <span className="pill warn">就绪 {s.ready}</span>}
        </div>

        <div className="header-right">
          <div className="segmented">
            <button
              type="button"
              className={`seg-btn${tab === 'explore' ? ' active' : ''}`}
              onClick={() => setTab('explore')}
            >
              <Compass size={13} />
              探索链路
            </button>
            <button
              type="button"
              className={`seg-btn${tab === 'domains' ? ' active' : ''}`}
              onClick={() => setTab('domains')}
            >
              <Layers size={13} />
              施工域图
            </button>
            <button
              type="button"
              className={`seg-btn${tab === 'feed' ? ' active' : ''}`}
              onClick={() => setTab('feed')}
            >
              <Search size={13} />
              事实与检索
            </button>
          </div>

          <select
            className="target-select"
            value={targetMilestone}
            onChange={(e) => setTargetMilestone(e.target.value)}
            title="选择自动推进目标里程碑"
          >
            <option value="M2">目标 M2</option>
            <option value="M3">目标 M3</option>
            <option value="M4">目标 M4</option>
            <option value="M5">目标 M5</option>
          </select>

          {isAutopilotRunning ? (
            <button
              type="button"
              className="icon-btn warn"
              onClick={() => void stopAutopilot()}
              title="暂停自动编排（不再派发新意图）"
            >
              <Pause size={12} />
              暂停推进
            </button>
          ) : (
            <button
              type="button"
              className="icon-btn primary"
              onClick={() => void startAutopilot()}
              title="启动 ARTEX 自主编排闭环（自动派发、验收、合入并解锁下游）"
            >
              <Play size={12} />
              自动推进
            </button>
          )}

          <button
            type="button"
            className={`icon-btn${autoPoll || isAutopilotRunning ? ' active' : ''}`}
            onClick={() => setAutoPoll((v) => !v)}
            title="每 4 秒自动刷新状态"
          >
            {autoPoll || isAutopilotRunning ? '实时' : '轮询'}
          </button>
          <button
            type="button"
            className="icon-btn"
            onClick={() => void fetchSnapshot()}
            title="立即刷新"
          >
            <RefreshCw size={12} />
          </button>
        </div>
      </div>

      {snapshot.autopilot && (
        <div className="autopilot-ticker">
          <div className="autopilot-ticker-left">
            {isAutopilotRunning && <span className="live-dot" />}
            <span className={`pill${isAutopilotRunning ? ' run' : snapshot.autopilot.status === 'completed' ? ' ok' : ''}`}>
              Autopilot: {snapshot.autopilot.status} → {snapshot.autopilot.target_milestone}
            </span>
            <span>{snapshot.autopilot.last_event || '待机中'}</span>
          </div>
          <span className="pill mono">并发≤{snapshot.autopilot.max_parallel} · 重试≤{snapshot.autopilot.max_retries}</span>
        </div>
      )}

      {tab !== 'feed' ? (
        <div className="canvas-stage">
          <ReactFlowProvider>
            <ReactFlow
              key={tab}
              nodes={tab === 'explore' ? exploreGraph.nodes : domainGraph.nodes}
              edges={tab === 'explore' ? exploreGraph.edges : domainGraph.edges}
              nodeTypes={NODE_TYPES}
              onNodeClick={onNodeClick}
              fitView
              fitViewOptions={{ padding: 0.16, maxZoom: 1 }}
              minZoom={0.25}
              maxZoom={1.7}
              nodesDraggable={false}
              nodesConnectable={false}
              proOptions={{ hideAttribution: true }}
            >
              <Background
                variant={BackgroundVariant.Dots}
                gap={20}
                size={1.2}
                color="var(--dot-color)"
              />
              <Controls showInteractive={false} position="bottom-left" />
              <MiniMap
                position="bottom-right"
                nodeColor={minimapNodeColor}
                maskColor="rgba(15, 23, 42, 0.35)"
                pannable
                zoomable
              />

              {tab === 'explore' && (
                <Panel position="top-left">
                  {showLegend ? (
                    <div className="legend-panel">
                      <div className="legend-row">
                        <span className="legend-item">
                          <span className="legend-dot" style={{ background: '#64748b' }}><Flag size={9} /></span>起点
                        </span>
                        <span className="legend-item">
                          <span className="legend-dot" style={{ background: '#10b981' }}><Target size={9} /></span>目标
                        </span>
                        <span className="legend-item">
                          <span className="legend-dot" style={{ background: '#3b82f6' }}><Compass size={9} /></span>意图
                        </span>
                        <span className="legend-item">
                          <span className="legend-dot" style={{ background: '#f59e0b' }}><FlaskConical size={9} /></span>事实
                        </span>
                        <span className="legend-item">
                          <span className="legend-dot" style={{ background: '#14b8a6' }}><ShieldCheck size={9} /></span>证明
                        </span>
                        <button
                          type="button"
                          className="dom-pill"
                          onClick={() => setShowLegend(false)}
                          title="收起图例"
                        >
                          <X size={11} />
                        </button>
                      </div>
                      <div className="legend-row">
                        <span className="legend-item"><span className="legend-line" style={{ background: '#10b981' }} />派生</span>
                        <span className="legend-item"><span className="legend-line" style={{ background: '#6366f1' }} />依赖</span>
                        <span className="legend-item"><span className="legend-line" style={{ background: '#f59e0b' }} />产出/证明</span>
                      </div>
                    </div>
                  ) : (
                    <button type="button" className="icon-btn" onClick={() => setShowLegend(true)}>
                      图例
                    </button>
                  )}
                </Panel>
              )}

              {tab === 'explore' && (
                <Panel position="top-right">
                  <div className="domain-filter-panel">
                    <button
                      type="button"
                      className={`dom-pill${filterDomain === null ? ' active' : ''}`}
                      onClick={() => setFilterDomain(null)}
                    >
                      全部
                    </button>
                    {snapshot.domains.map((d) => (
                      <button
                        key={d.id}
                        type="button"
                        className={`dom-pill${filterDomain === d.id ? ' active' : ''}`}
                        onClick={() => setFilterDomain(filterDomain === d.id ? null : d.id)}
                        title={`${d.name} (${d.counts.verified}/${d.counts.total})`}
                      >
                        {d.code}
                        <span style={{ opacity: 0.65 }}>{d.counts.verified}/{d.counts.total}</span>
                      </button>
                    ))}
                  </div>
                </Panel>
              )}
            </ReactFlow>
          </ReactFlowProvider>

          {selectedDetail && (
            <aside className="drawer">
              <div className="drawer-head">
                <div>
                  <div className="chip-row" style={{ marginBottom: 6 }}>
                    <span className="pill mono">{selectedDetail.id}</span>
                    <span className="pill mono">{selectedDetail.domain_id}</span>
                    <span className={`status-chip st-${selectedDetail.status}`}>
                      <span className="status-chip-dot" />
                      {STATUS_LABELS[selectedDetail.status] ?? selectedDetail.status}
                    </span>
                  </div>
                  <div style={{ fontWeight: 700, fontSize: 13.5 }}>{selectedDetail.title}</div>
                </div>
                <button
                  type="button"
                  className="icon-btn"
                  onClick={() => setSelectedDetail(null)}
                >
                  <X size={13} />
                </button>
              </div>

              <div className="drawer-body">
                {canMessage && (
                  <button
                    type="button"
                    className="icon-btn primary"
                    style={{ justifyContent: 'center', padding: '7px 12px' }}
                    onClick={() => void askPlannerAdvance(selectedDetail)}
                  >
                    <Play size={13} />
                    让 Planner 推进此意图
                  </button>
                )}

                <div style={{ color: 'var(--fg-2)', fontSize: 12.5 }}>{selectedDetail.goal}</div>

                <div className="chip-row">
                  <span className="pill mono">worker: {selectedDetail.worker_kind}</span>
                  {selectedDetail.base_commit && (
                    <span className="pill mono">base: {selectedDetail.base_commit}</span>
                  )}
                  {selectedDetail.head_commit && (
                    <span className="pill mono">head: {selectedDetail.head_commit}</span>
                  )}
                </div>

                {selectedDetail.summary_fact && (
                  <div className="info-card">
                    <div className="section-label">压缩结论</div>
                    <div style={{ fontSize: 12, color: 'var(--fg-1)' }}>{selectedDetail.summary_fact}</div>
                  </div>
                )}

                {selectedDetail.acceptance.length > 0 && (
                  <div>
                    <div className="section-label">验收标准</div>
                    <ul className="checklist">
                      {selectedDetail.acceptance.map((c, idx) => (
                        <li key={idx}>{c}</li>
                      ))}
                    </ul>
                  </div>
                )}

                {selectedDetail.files_touched.length > 0 && (
                  <div>
                    <div className="section-label">关联文件（点击侧边打开）</div>
                    <div className="chip-row">
                      {selectedDetail.files_touched.map((f) => (
                        <button
                          key={f}
                          type="button"
                          className="file-chip"
                          onClick={() => void openWorkspaceFile(f)}
                        >
                          <FileCode2 size={11} />
                          {f}
                        </button>
                      ))}
                    </div>
                  </div>
                )}

                <div>
                  <div className="section-label">快速状态切换</div>
                  <div className="chip-row">
                    {(['ready', 'running', 'verifying', 'verified', 'blocked'] as const).map((st) => (
                      <button
                        key={st}
                        type="button"
                        className={`icon-btn${selectedDetail.status === st ? ' active' : ''}`}
                        onClick={() => void handleStatusChange(selectedDetail.id, st)}
                      >
                        {STATUS_LABELS[st]}
                      </button>
                    ))}
                  </div>
                </div>

                {selectedDetail.facts.length > 0 && (
                  <div>
                    <div className="section-label">已沉淀事实 ({selectedDetail.facts.length})</div>
                    <div className="feed-grid">
                      {selectedDetail.facts.map((f) => (
                        <div key={f.id} className="info-card">
                          <div style={{ fontWeight: 600, fontSize: 12 }}>{f.title}</div>
                          <div style={{ fontSize: 11.5, color: 'var(--fg-2)', marginTop: 3 }}>{f.body}</div>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                <div>
                  <div className="section-label">工蜂运行日志 ({selectedDetail.runs.length})</div>
                  {selectedDetail.runs.length > 0 ? (
                    <div className="feed-grid">
                      {selectedDetail.runs.map((r) => (
                        <div key={r.id} className="info-card">
                          <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 11.5 }}>
                            <strong>{r.id} · {r.worker_kind}</strong>
                            <span className="pill">{r.status}{r.pid_alive ? ' · LIVE' : ''}</span>
                          </div>
                          {r.diff_stat && <div style={{ fontFamily: 'var(--mono)', fontSize: 11, marginTop: 4 }}>{r.diff_stat}</div>}
                          {r.stdout_tail && <pre className="log-pre">{r.stdout_tail}</pre>}
                        </div>
                      ))}
                    </div>
                  ) : (
                    <div style={{ color: 'var(--fg-3)', fontSize: 12 }}>暂无独立工蜂运行记录</div>
                  )}
                </div>
              </div>
            </aside>
          )}
        </div>
      ) : (
        <div className="feed-page">
          <form
            className="search-row"
            onSubmit={(e) => {
              e.preventDefault();
              void runSearch(searchQuery);
            }}
          >
            <input
              className="search-input"
              type="search"
              placeholder="FTS5 跨工蜂检索：输入关键词（如 CAS / Authelia / idempotency / M1）..."
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
            />
            <button type="submit" className="icon-btn primary">
              <Search size={13} />
              检索
            </button>
          </form>

          {searchHits.length > 0 && (
            <div>
              <div className="section-label">检索命中 ({searchHits.length})</div>
              <div className="feed-grid">
                {searchHits.map((h) => (
                  <div
                    key={`${h.kind}-${h.ref_id}`}
                    className="feed-card"
                    onClick={() => {
                      if (h.intent_id) {
                        setTab('explore');
                        void fetchIntentDetail(h.intent_id);
                      }
                    }}
                  >
                    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                      <strong>{h.title}</strong>
                      <div className="chip-row">
                        <span className="pill">{h.kind}</span>
                        {h.intent_id && <span className="pill mono">{h.intent_id}</span>}
                      </div>
                    </div>
                    <div style={{ color: 'var(--fg-2)', fontSize: 12, marginTop: 4 }}>{h.excerpt}</div>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div>
            <div className="section-label">已沉淀压缩事实 ({snapshot.recent_facts.length})</div>
            <div className="feed-grid">
              {snapshot.recent_facts.map((f) => (
                <div
                  key={f.id}
                  className="feed-card"
                  onClick={() => {
                    if (f.intent_id) {
                      setTab('explore');
                      void fetchIntentDetail(f.intent_id);
                    }
                  }}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                    <strong>{f.title}</strong>
                    <div className="chip-row">
                      {f.intent_id && <span className="pill mono">{f.intent_id}</span>}
                      <span className="pill">{f.fact_type}</span>
                    </div>
                  </div>
                  <div style={{ color: 'var(--fg-2)', fontSize: 12, marginTop: 4 }}>{f.body}</div>
                  {f.evidence_ref && (
                    <div style={{ marginTop: 6 }}>
                      <button
                        type="button"
                        className="file-chip"
                        onClick={(ev) => {
                          ev.stopPropagation();
                          void openWorkspaceFile(f.evidence_ref);
                        }}
                      >
                        <FileCode2 size={11} />
                        {f.evidence_ref}
                      </button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {toast && <div className="toast">{toast}</div>}
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(<AyinForgeApp />);
}
