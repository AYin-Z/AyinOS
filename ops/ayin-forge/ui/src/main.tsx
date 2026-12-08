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
  useEdgesState,
  useNodesState,
  useReactFlow,
  type Edge,
  type Node,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import {
  AlertTriangle,
  Check,
  ChevronDown,
  Compass,
  Eye,
  FileCode2,
  GitBranch,
  Layers,
  LayoutGrid,
  Lightbulb,
  PackageCheck,
  Pause,
  Play,
  Plus,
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
import { EDGE_TYPES } from './edges';
import { buildDomainCoverageGraph, buildExplorationGraph } from './graphBuilder';
import { minimapNodeColor, NODE_TYPES } from './nodes';
import { EDGE_PALETTE, NODE_PALETTE } from './palette';
import {
  STATUS_LABELS,
  type FactItem,
  type ForgeNodeData,
  type ForgeSnapshot,
  type IntentDetail,
  type SearchHit,
  type StageItem,
  type TypedEdgeItem,
} from './types';

type TabId = 'explore' | 'domains' | 'feed';

const app = new App({ name: 'Ayin Forge', version: '0.4.0' }, {});

interface FlowCanvasProps {
  tab: 'explore' | 'domains';
  computedNodes: Node<ForgeNodeData>[];
  computedEdges: Edge[];
  layoutVersion: number;
  focusMode: boolean;
  onToggleFocus: () => void;
  onRelayout: () => void;
  onNodePosChange: (id: string, pos: { x: number; y: number }) => void;
  onNodeClick: (_: React.MouseEvent, node: Node<ForgeNodeData>) => void;
}

function FlowCanvas({
  tab,
  computedNodes,
  computedEdges,
  layoutVersion,
  focusMode,
  onToggleFocus,
  onRelayout,
  onNodePosChange,
  onNodeClick,
}: FlowCanvasProps) {
  const [nodes, setNodes, onNodesChange] = useNodesState<Node<ForgeNodeData>>(computedNodes);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>(computedEdges);
  const [showLegend, setShowLegend] = useState<boolean>(false);
  const { fitView } = useReactFlow();

  useEffect(() => {
    setNodes(computedNodes);
    setEdges(computedEdges);
  }, [computedNodes, computedEdges, setNodes, setEdges]);

  useEffect(() => {
    const id = window.requestAnimationFrame(() => {
      void fitView({ padding: 0.14, maxZoom: 1.0, duration: 240 });
    });
    return () => window.cancelAnimationFrame(id);
  }, [tab, layoutVersion, focusMode, fitView]);

  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={NODE_TYPES}
      edgeTypes={EDGE_TYPES}
      onNodesChange={onNodesChange}
      onEdgesChange={onEdgesChange}
      onNodeDragStop={(_, node) => onNodePosChange(node.id, node.position)}
      onNodeClick={onNodeClick}
      fitView
      fitViewOptions={{ padding: 0.14, maxZoom: 1.0 }}
      minZoom={0.08}
      maxZoom={1.7}
      nodesDraggable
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
        style={{ width: 156, height: 102 }}
        bgColor="var(--minimap-bg)"
        maskColor="var(--minimap-mask)"
        nodeColor={minimapNodeColor}
        nodeStrokeColor="transparent"
        nodeBorderRadius={4}
        pannable
        zoomable
      />

      {tab === 'explore' && (
        <Panel position="top-left">
          {showLegend ? (
            <div className="legend-card">
              <div className="legend-row">
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.digest.color }}><PackageCheck size={9} /></span>摘要
                </span>
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.stage.color }}><Target size={9} /></span>阶段
                </span>
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.intent.color }}><Compass size={9} /></span>意图
                </span>
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.hint.color }}><Lightbulb size={9} /></span>提示
                </span>
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.proof.color }}><ShieldCheck size={9} /></span>证明
                </span>
                <span className="legend-item">
                  <span className="legend-dot" style={{ background: NODE_PALETTE.blocker.color }}><AlertTriangle size={9} /></span>阻塞
                </span>
                <button type="button" className="dom-pill" onClick={() => setShowLegend(false)} title="收起图例">
                  <X size={11} />
                </button>
              </div>
              <div className="legend-row">
                {(['contains', 'decomposes', 'repairs', 'depends', 'supersedes', 'blocks', 'proves'] as const).map((k) => (
                  <span key={k} className="legend-item">
                    <span className="legend-line" style={{ background: EDGE_PALETTE[k].color }} />
                    {EDGE_PALETTE[k].label}
                  </span>
                ))}
              </div>
            </div>
          ) : (
            <button type="button" className="icon-btn" onClick={() => setShowLegend(true)}>
              图例
            </button>
          )}
        </Panel>
      )}

      <Panel position="top-right">
        <div className="canvas-tools">
          {tab === 'explore' && (
            <button
              type="button"
              className={`icon-btn${focusMode ? ' active' : ''}`}
              onClick={onToggleFocus}
              aria-pressed={focusMode}
              title="聚焦前沿会自动折叠已完成摘要和远期阶段，点击折叠卡片可原地展开"
            >
              <Eye size={12} />
              {focusMode ? '聚焦前沿' : '全图展开'}
            </button>
          )}
          <button type="button" className="icon-btn" onClick={onRelayout} title="重新按拓扑层级排版">
            <LayoutGrid size={12} />
            排版
          </button>
        </div>
      </Panel>
    </ReactFlow>
  );
}

// The App snapshot has no gate catalog. These IDs mirror store.py's GATE_REGISTRY.
const GATE_IDS = [
  'repo_checks', 'forge_tests', 'specs_present', 'go_all', 'go_axis',
  'go_strata_lens', 'go_strata', 'go_web_lens', 'go_resilience_and_repo',
];
const MANUAL_STATUSES = ['queued', 'ready', 'blocked', 'failed'] as const;

function GoalPopover({ label, value, options, onChange }: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return (
    <div className="dropdown-wrap goal-picker" onBlur={(event) => {
      if (!event.currentTarget.contains(event.relatedTarget)) setOpen(false);
    }} onKeyDown={(event) => {
      if (event.key === 'Escape' && open) {
        setOpen(false);
        trigger.current?.focus();
      }
    }}>
      <button type="button" ref={trigger} className="icon-btn" aria-expanded={open}
        onClick={() => setOpen((current) => !current)}>
        {label} · {options.find((option) => option.value === value)?.label ?? value}
        <ChevronDown size={12} />
      </button>
      {open && (
        <div className="dropdown-menu">
          {options.map((option) => (
            <button key={option.value} type="button"
              className={`dropdown-item${option.value === value ? ' selected' : ''}`}
              onClick={() => {
                onChange(option.value);
                setOpen(false);
                trigger.current?.focus();
              }}>
              <span>{option.label}</span>
              {option.value === value && <Check size={13} />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function EvidenceSection({ title, facts }: { title: string; facts: FactItem[] }) {
  return (
    <section>
      <div className="section-label">{title} ({facts.length})</div>
      {facts.length ? (
        <div className="feed-grid">
          {facts.map((fact) => (
            <div key={fact.id} className={`info-card evidence-${fact.lifecycle} evidence-${fact.fact_type}`}>
              <strong>{fact.title}</strong>
              <div className="evidence-body">{fact.body}</div>
              {fact.evidence_ref && <code>{fact.evidence_ref}</code>}
              {fact.resolved_at && <div>解决时间 {fact.resolved_at}</div>}
              {fact.resolved_by_ref && <div>解决依据 <code>{fact.resolved_by_ref}</code></div>}
            </div>
          ))}
        </div>
      ) : <div className="evidence-body">暂无记录</div>}
    </section>
  );
}

function toolContent(result: Awaited<ReturnType<typeof app.callServerTool>>): unknown {
  if (result.isError) {
    const message = result.content.find((item) => item.type === 'text');
    throw new Error(message?.text || '服务端拒绝操作');
  }
  return result.structuredContent;
}

function normalizeSnapshot(raw: unknown): { snap: ForgeSnapshot | null; staleServer: boolean } {
  if (!raw || typeof raw !== 'object') return { snap: null, staleServer: false };
  const sc = raw as Partial<ForgeSnapshot>;
  if (Array.isArray(sc.stages)) return { snap: sc as ForgeSnapshot, staleServer: false };
  if (!Array.isArray(sc.domains) || !Array.isArray(sc.intents)) return { snap: null, staleServer: false };
  const stageMap = new Map<string, StageItem>();
  for (const intent of sc.intents) {
    const sid = intent.stage_id || intent.milestone || 'M0';
    let st = stageMap.get(sid);
    if (!st) {
      const ord = Number.parseInt(sid.replace(/\D+/g, ''), 10);
      st = {
        id: sid,
        title: sid,
        sort_order: Number.isFinite(ord) ? ord : 99,
        status: 'verified',
        counts: { total: 0, verified: 0 },
        member_intent_ids: [],
      };
      stageMap.set(sid, st);
    }
    st.member_intent_ids.push(intent.id);
    st.counts.total += 1;
    if (intent.status === 'verified') st.counts.verified += 1;
    else st.status = 'active';
  }
  const stages = [...stageMap.values()].sort((a, b) => a.sort_order - b.sort_order || a.id.localeCompare(b.id));
  const typed_edges: TypedEdgeItem[] = [
    ...stages.flatMap((s) =>
      s.member_intent_ids.map((id) => ({ id: `c:${s.id}:${id}`, from: s.id, to: id, kind: 'contains' as const })),
    ),
    ...(sc.edges ?? []).map((e) => ({ id: `d:${e.from}:${e.to}`, from: e.from, to: e.to, kind: 'depends' as const })),
  ];
  const intents = sc.intents.map((i) => ({
    ...i,
    stage_id: i.stage_id || i.milestone,
    relation_kind: i.relation_kind || (i.parent_intent_id ? 'subtask' : 'root'),
    revision: i.revision ?? 1,
    active_run_id: i.active_run_id ?? null,
    superseded_by: i.superseded_by ?? null,
    gate_id: i.gate_id ?? '',
    candidate_sha: i.candidate_sha ?? '',
    scopes: i.scopes ?? [],
    pending_approval: i.pending_approval ?? 0,
    verification_source: i.verification_source ?? 'legacy',
  }));
  const facts: FactItem[] = (sc.facts ?? sc.recent_facts ?? []).map((f) => ({
    ...f,
    lifecycle: f.lifecycle ?? 'active',
  }));
  return {
    staleServer: true,
    snap: {
      ...(sc as ForgeSnapshot),
      graph_revision: sc.graph_revision ?? 0,
      stages,
      intents,
      typed_edges,
      facts,
      active_blockers: sc.active_blockers ?? [],
      gate_receipts: sc.gate_receipts ?? [],
    },
  };
}

function AyinForgeApp() {
  const [snapshot, setSnapshot] = useState<ForgeSnapshot | null>(null);
  const [staleServer, setStaleServer] = useState<boolean>(false);
  const [bootError, setBootError] = useState<string | null>(null);
  const [tab, setTab] = useState<TabId>('explore');
  const [filterDomain, setFilterDomain] = useState<string | null>(null);
  const [focusMode, setFocusMode] = useState<boolean>(true);
  const [expandedStages, setExpandedStages] = useState<Set<string>>(() => new Set());
  const [layoutVersion, setLayoutVersion] = useState<number>(1);
  const [preserveDrag, setPreserveDrag] = useState<boolean>(true);
  const prevPositionsRef = useRef<Map<string, { x: number; y: number }>>(new Map());

  const detailRequest = useRef(0);
  const snapshotRequest = useRef(0);
  const selectedIntent = useRef<string | null>(null);
  const writeInFlight = useRef(false);
  const [writing, setWriting] = useState(false);
  const [selectedDetail, setSelectedDetail] = useState<IntentDetail | null>(null);
  const [autoPoll, setAutoPoll] = useState<boolean>(false);
  const [targetMilestone, setTargetMilestone] = useState<string>('M3');
  const [autopilotMode, setAutopilotMode] = useState<'planner' | 'static'>('planner');
  const [menuOpen, setMenuOpen] = useState<boolean>(false);
  const [goalModalOpen, setGoalModalOpen] = useState<boolean>(false);
  const [newIntentId, setNewIntentId] = useState<string>('');
  const [newIntentTitle, setNewIntentTitle] = useState<string>('');
  const [newIntentGoal, setNewIntentGoal] = useState<string>('');
  const [newStage, setNewStage] = useState('');
  const [newScopes, setNewScopes] = useState('');
  const [newGate, setNewGate] = useState('');
  const [newIntentDomain, setNewIntentDomain] = useState<string>('D0');

  const [canMessage, setCanMessage] = useState<boolean>(false);
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [toast, setToast] = useState<string>('');
  const toastTimer = useRef<number | null>(null);
  const dropdownRef = useRef<HTMLDivElement | null>(null);

  const notify = useCallback((msg: string) => {
    setToast(msg);
    if (toastTimer.current !== null) window.clearTimeout(toastTimer.current);
    toastTimer.current = window.setTimeout(() => setToast(''), 2600);
  }, []);

  // Close custom dropdown when clicking outside
  useEffect(() => {
    const handler = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as globalThis.Node)) {
        setMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', handler);
    return () => document.removeEventListener('mousedown', handler);
  }, []);

  const fetchIntentDetail = useCallback(
    async (intentId: string) => {
      const request = ++detailRequest.current;
      if (selectedIntent.current !== intentId) setSelectedDetail(null);
      selectedIntent.current = intentId;
      try {
        const res = await app.callServerTool({
          name: 'forge_ui_intent_detail',
          arguments: { intent_id: intentId },
        });
        const detail = toolContent(res) as IntentDetail | undefined;
        if (request === detailRequest.current && detail?.id === intentId) setSelectedDetail(detail);
      } catch (err) {
        if (request !== detailRequest.current) return;
        notify(`加载详情失败: ${err instanceof Error ? err.message : String(err)}`);
      }
    },
    [notify],
  );

  const fetchSnapshot = useCallback(async () => {
    if (writeInFlight.current) return;
    const request = ++snapshotRequest.current;
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_snapshot',
        arguments: {},
      });
      if (request !== snapshotRequest.current) return;
      const { snap: sc, staleServer: isStale } = normalizeSnapshot(toolContent(res));
      if (sc) {
        setStaleServer(isStale);
        setSnapshot(sc);
        if (sc.autopilot?.target_milestone) setTargetMilestone(sc.autopilot.target_milestone);
        if (sc.autopilot?.mode === 'static' || sc.autopilot?.mode === 'planner') {
          setAutopilotMode(sc.autopilot.mode);
        }
        if (selectedIntent.current) void fetchIntentDetail(selectedIntent.current);
      } else {
        setBootError('MCP 服务端返回了不兼容的快照结构，请在插件管理重新启用 ayin-forge 后再打开。');
      }
    } catch (err) {
      if (request !== snapshotRequest.current) return;
      notify(`刷新失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [fetchIntentDetail, notify]);

  useEffect(() => {
    let alive = true;
    app.ontoolresult = (result) => {
      if (!alive) return;
      const { snap: sc, staleServer: isStale } = normalizeSnapshot(result.structuredContent);
      if (sc) {
        setStaleServer(isStale);
        if (sc.filters?.domain_id) setFilterDomain(sc.filters.domain_id);
        if (sc.filters?.domain_id || sc.filters?.milestone) {
          void fetchSnapshot();
        } else {
          setSnapshot(sc);
        }
        if (sc.selected_intent_id) void fetchIntentDetail(sc.selected_intent_id);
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
        if (alive) setBootError(err instanceof Error ? err.message : String(err));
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
        arguments: { target_milestone: targetMilestone, mode: autopilotMode, max_parallel: 2 },
      });
      const sc = res.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) setSnapshot(sc);
      notify(`已启动 ARTEX 自主编排（${autopilotMode === 'planner' ? '自组织规划' : '静态DAG'} → ${targetMilestone}）`);
    } catch (err) {
      notify(`启动失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [autopilotMode, notify, targetMilestone]);

  const stopAutopilot = useCallback(async () => {
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_autopilot_stop',
        arguments: {},
      });
      const sc = res.structuredContent as ForgeSnapshot | undefined;
      if (sc && Array.isArray(sc.domains)) setSnapshot(sc);
      notify('已发送暂停指令：停止派发新意图，等待在途工蜂收尾');
    } catch (err) {
      notify(`暂停失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }, [notify]);

  const submitNewGoal = async () => {
    if (writeInFlight.current) return;
    const id = newIntentId.trim() || `RFC-${Date.now().toString(36).slice(-4).toUpperCase()}`;
    const title = newIntentTitle.trim();
    const goal = newIntentGoal.trim() || title;
    if (!title) {
      notify('请输入意图标题');
      return;
    }
    const scopes = [...new Set(newScopes.split(/[,，]/).map((path) => path.trim()).filter(Boolean))];
    ++snapshotRequest.current;
    writeInFlight.current = true;
    setWriting(true);
    try {
      const res = await app.callServerTool({
        name: 'forge_ui_submit_goal',
        arguments: {
          intent_id: id,
          title,
          goal,
          domain_id: newIntentDomain,
          milestone: targetMilestone,
          worker_kind: 'codex',
          priority: 8,
          ...(newStage && { stage_id: newStage }),
          ...(scopes.length && { scopes }),
          ...(newGate && { gate_id: newGate }),
        },
      });
      const sc = toolContent(res) as ForgeSnapshot | undefined;
      if (!sc || !Array.isArray(sc.stages)) throw new Error('服务端未返回快照');
      setSnapshot(sc);
      setNewStage('');
      setNewScopes('');
      setNewGate('');
      setGoalModalOpen(false);
      setNewIntentId('');
      setNewIntentTitle('');
      setNewIntentGoal('');
      prevPositionsRef.current.clear();
      setLayoutVersion((v) => v + 1);
      notify(`已注入新意图 ${id}`);
    } catch (err) {
      notify(`注入失败: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      writeInFlight.current = false;
      setWriting(false);
    }
  };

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

  const updateIntent = async (
    detail: IntentDetail,
    operation: { status: (typeof MANUAL_STATUSES)[number] },
  ) => {
    if (writeInFlight.current) return;
    ++snapshotRequest.current;
    writeInFlight.current = true;
    setWriting(true);
    try {
      const result = await app.callServerTool({
        name: 'forge_ui_set_status',
        arguments: { intent_id: detail.id, ...operation },
      });
      const content = toolContent(result);
      const next = (content as { snapshot?: ForgeSnapshot } | undefined)?.snapshot;
      if (!next || !Array.isArray(next.stages)) throw new Error('服务端未返回快照');
      setSnapshot(next);
      if (selectedIntent.current === detail.id) await fetchIntentDetail(detail.id);
      notify('状态已更新');
    } catch (err) {
      notify(`操作失败 · ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      writeInFlight.current = false;
      setWriting(false);
    }
  };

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
    () =>
      snapshot
        ? buildExplorationGraph(snapshot, {
            filterDomain,
            focusMode,
            expandedStages,
            prevPositions: prevPositionsRef.current,
            preserveDrag,
          })
        : { nodes: [], edges: [] },
    [snapshot, filterDomain, focusMode, expandedStages, preserveDrag, layoutVersion],
  );

  const domainGraph = useMemo(
    () =>
      snapshot
        ? buildDomainCoverageGraph(snapshot, prevPositionsRef.current, preserveDrag)
        : { nodes: [], edges: [] },
    [snapshot, preserveDrag, layoutVersion],
  );

  const handleRelayout = useCallback(() => {
    prevPositionsRef.current.clear();
    setPreserveDrag(false);
    setLayoutVersion((v) => v + 1);
    window.setTimeout(() => setPreserveDrag(true), 80);
  }, []);

  const handleToggleFocus = useCallback(() => {
    prevPositionsRef.current.clear();
    setFocusMode((f) => !f);
    setLayoutVersion((v) => v + 1);
  }, []);

  const onNodeClick = useCallback(
    (_: React.MouseEvent, node: Node<ForgeNodeData>) => {
      const data = node.data;
      if (data.collapsible && data.stageId) {
        const mid = data.stageId;
        prevPositionsRef.current.clear();
        setExpandedStages((prev) => {
          const next = new Set(prev);
          if (next.has(mid)) next.delete(mid);
          else next.add(mid);
          return next;
        });
        setLayoutVersion((v) => v + 1);
        return;
      }
      if (data.intentId) {
        void fetchIntentDetail(data.intentId);
        return;
      }
      if (data.kind === 'domain' && data.domainId) {
        prevPositionsRef.current.clear();
        setFilterDomain(data.domainId);
        setTab('explore');
        setLayoutVersion((v) => v + 1);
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
    return <div className="boot">正在加载 Ayin Forge 自组织图谱...</div>;
  }

  const s = snapshot.summary;
  const currentIntent = snapshot.intents.find((intent) => intent.id === selectedDetail?.id);
  const detailIsCurrent = currentIntent?.revision === selectedDetail?.revision
    && currentIntent?.status === selectedDetail?.status
    && currentIntent?.candidate_sha === selectedDetail?.candidate_sha;
  const canSetStatus = selectedDetail && detailIsCurrent && !currentIntent?.active_run_id
    && MANUAL_STATUSES.some((status) => status === selectedDetail.status)
    && !snapshot.intents.some((intent) => intent.parent_intent_id === selectedDetail.id
      && intent.relation_kind === 'repair' && !['verified', 'superseded'].includes(intent.status));
  const detailFacts = selectedDetail ? [...new Map([
    ...selectedDetail.facts,
    ...snapshot.facts.filter((fact) => fact.intent_id === selectedDetail.id),
    ...snapshot.active_blockers.filter((fact) => fact.intent_id === selectedDetail.id),
  ].map((fact) => [fact.id, fact])).values()] : [];
  const activeEvidence = detailFacts.filter((fact) => fact.lifecycle === 'active'
    && (fact.fact_type === 'blocker' || fact.fact_type === 'hint'));
  const historicalEvidence = detailFacts.filter((fact) => fact.lifecycle === 'resolved'
    || (fact.fact_type !== 'blocker' && fact.fact_type !== 'hint'));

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
          {s.blocked > 0 && <span className="pill err">阻塞 {s.blocked}</span>}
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

          <div className="dropdown-wrap" ref={dropdownRef}>
            <button
              type="button"
              className="icon-btn"
              onClick={() => setMenuOpen((o) => !o)}
              aria-expanded={menuOpen}
            >
              <span style={{ fontFamily: 'var(--mono)' }}>
                {targetMilestone} · {autopilotMode === 'planner' ? '自组织' : '静态'}
              </span>
              <ChevronDown size={12} />
            </button>
            {menuOpen && (
              <div className="dropdown-menu">
                <div className="dropdown-group-label">推进目标阶段</div>
                {(snapshot.stages.length > 0
                  ? snapshot.stages.map((s) => s.id)
                  : ['M2', 'M3', 'M4', 'M5', 'M6']
                ).map((m) => (
                  <button
                    key={m}
                    type="button"
                    className={`dropdown-item${targetMilestone === m ? ' selected' : ''}`}
                    onClick={() => {
                      setTargetMilestone(m);
                      setMenuOpen(false);
                    }}
                  >
                    <span>目标 {m}</span>
                    {targetMilestone === m && <Check size={13} />}
                  </button>
                ))}
                <div className="dropdown-divider" />
                <div className="dropdown-group-label">编排模式</div>
                <button
                  type="button"
                  className={`dropdown-item${autopilotMode === 'planner' ? ' selected' : ''}`}
                  onClick={() => {
                    setAutopilotMode('planner');
                    setMenuOpen(false);
                  }}
                >
                  <span>ARTEX 自组织（含 Planner）</span>
                  {autopilotMode === 'planner' && <Check size={13} />}
                </button>
                <button
                  type="button"
                  className={`dropdown-item${autopilotMode === 'static' ? ' selected' : ''}`}
                  onClick={() => {
                    setAutopilotMode('static');
                    setMenuOpen(false);
                  }}
                >
                  <span>确定性执行（仅 DAG）</span>
                  {autopilotMode === 'static' && <Check size={13} />}
                </button>
              </div>
            )}
          </div>

          <button type="button" className="icon-btn" onClick={() => setGoalModalOpen(true)}>
            <Plus size={12} />
            新意图
          </button>

          {isAutopilotRunning ? (
            <button type="button" className="icon-btn warn" onClick={() => void stopAutopilot()}>
              <Pause size={12} />
              暂停推进
            </button>
          ) : (
            <button type="button" className="icon-btn primary" onClick={() => void startAutopilot()}>
              <Play size={12} />
              自动推进
            </button>
          )}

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

      <div className="sub-strip">
        <div className="sub-strip-left">
          {staleServer && (
            <span className="pill warn" title="当前 MCP 后端仍为旧进程，请在插件管理关闭再启用 ayin-forge 以加载 v0.4 后端">
              MCP 为旧版进程 · 请重载插件
            </span>
          )}
          {isAutopilotRunning && <span className="live-dot" />}
          <span
            className={`pill${isAutopilotRunning ? ' run' : snapshot.autopilot?.status === 'completed' ? ' ok' : ''}`}
          >
            {snapshot.autopilot?.status ?? 'idle'} → {snapshot.autopilot?.target_milestone ?? targetMilestone}
          </span>
          <span className="ticker-text" title={snapshot.autopilot?.last_event ?? ''}>
            {snapshot.autopilot?.last_event || '待机中，点击「自动推进」启动 ARTEX 自主编排'}
          </span>
        </div>

        {tab === 'explore' && (
          <div className="filter-strip">
            <button
              type="button"
              className={`dom-pill${filterDomain === null ? ' active' : ''}`}
              onClick={() => {
                prevPositionsRef.current.clear();
                setFilterDomain(null);
                setLayoutVersion((v) => v + 1);
              }}
            >
              全部
            </button>
            {snapshot.domains.map((d) => (
              <button
                key={d.id}
                type="button"
                className={`dom-pill${filterDomain === d.id ? ' active' : ''}`}
                onClick={() => {
                  prevPositionsRef.current.clear();
                  setFilterDomain(filterDomain === d.id ? null : d.id);
                  setLayoutVersion((v) => v + 1);
                }}
                title={`${d.name} (${d.counts.verified}/${d.counts.total})`}
              >
                {d.code}
                <span style={{ opacity: 0.65 }}>{d.counts.verified}/{d.counts.total}</span>
              </button>
            ))}
          </div>
        )}
      </div>

      {tab !== 'feed' ? (
        <div className="canvas-stage">
          <ReactFlowProvider>
            <FlowCanvas
              tab={tab}
              computedNodes={tab === 'explore' ? exploreGraph.nodes : domainGraph.nodes}
              computedEdges={tab === 'explore' ? exploreGraph.edges : domainGraph.edges}
              layoutVersion={layoutVersion}
              focusMode={focusMode}
              onToggleFocus={handleToggleFocus}
              onRelayout={handleRelayout}
              onNodePosChange={(id, pos) => prevPositionsRef.current.set(id, pos)}
              onNodeClick={onNodeClick}
            />
          </ReactFlowProvider>

          {selectedDetail && (
            <aside className="drawer">
              <div className="drawer-head">
                <div>
                  <div className="chip-row" style={{ marginBottom: 6 }}>
                    <span className="pill mono">{selectedDetail.id}</span>
                    <span className="pill mono">{selectedDetail.domain_id}</span>
                    {selectedDetail.priority && (
                      <span className="forge-prio-pill">P{selectedDetail.priority}</span>
                    )}
                    <span className={`status-chip st-${selectedDetail.status}`}>
                      <span className="status-chip-dot" />
                      {STATUS_LABELS[selectedDetail.status] ?? selectedDetail.status}
                    </span>
                  </div>
                  <div style={{ fontWeight: 700, fontSize: 13.5 }}>{selectedDetail.title}</div>
                </div>
                <button type="button" className="icon-btn" aria-label="关闭详情" onClick={() => {
                  ++detailRequest.current;
                  selectedIntent.current = null;
                  setSelectedDetail(null);
                }}>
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
                  {selectedDetail.base_commit && <span className="pill mono">base: {selectedDetail.base_commit}</span>}
                  {selectedDetail.head_commit && <span className="pill mono">head: {selectedDetail.head_commit}</span>}
                </div>

                <dl className="intent-meta">
                  <dt>阶段</dt><dd>{selectedDetail.stage_id || '—'}</dd>
                  <dt>关系</dt><dd>{selectedDetail.relation_kind}</dd>
                  <dt>修订</dt><dd>{selectedDetail.revision}</dd>
                  <dt>门禁</dt><dd>{selectedDetail.gate_id || '—'}</dd>
                  <dt>候选 SHA</dt><dd><code>{selectedDetail.candidate_sha || '—'}</code></dd>
                  {selectedDetail.superseded_by && <><dt>替代意图</dt><dd>{selectedDetail.superseded_by}</dd></>}
                </dl>
                <section>
                  <div className="section-label">作用域路径</div>
                  {selectedDetail.scopes.length ? (
                    <ul className="checklist">{selectedDetail.scopes.map((path) => (
                      <li key={path}><code>{path}</code></li>
                    ))}</ul>
                  ) : <div className="evidence-body">未指定</div>}
                </section>

                {selectedDetail.status === 'awaiting_approval' && Boolean(selectedDetail.pending_approval)
                  && selectedDetail.candidate_sha && selectedDetail.review_base_sha && selectedDetail.review_tree_sha && (() => {
                    const cliCmd = `python3 ops/ayin-forge/cli.py approve-candidate ${selectedDetail.id} --sha ${selectedDetail.candidate_sha} --base-sha ${selectedDetail.review_base_sha} --tree-sha ${selectedDetail.review_tree_sha}`;
                    return (
                      <div className="info-card" style={{ borderColor: 'var(--warn)' }}>
                        <div className="section-label" style={{ color: 'var(--warn)' }}>
                          <ShieldCheck size={12} style={{ verticalAlign: -2, marginRight: 4 }} />
                          受保护路径需本地终端人工审批（MCP 通道禁批）
                        </div>
                        <pre className="log-pre" style={{ userSelect: 'all', marginTop: 6 }}>{cliCmd}</pre>
                        <div className="chip-row" style={{ marginTop: 8 }}>
                          <button
                            type="button"
                            className="icon-btn warn"
                            disabled={!detailIsCurrent}
                            onClick={() => {
                              void navigator.clipboard?.writeText(cliCmd).then(
                                () => notify('已复制终端审批命令，请在本地终端执行'),
                                () => notify('请手动选中上方命令并在本地终端执行'),
                              );
                            }}
                          >
                            复制终端审批命令
                          </button>
                          <button type="button" className="icon-btn" onClick={() => void fetchSnapshot()}>
                            审批后刷新
                          </button>
                        </div>
                      </div>
                    );
                  })()}

                <section>
                  <div className="section-label">门禁回执 ({selectedDetail.receipts.length})</div>
                  <div className="evidence-body">验证来源 {
                    selectedDetail.verification_source === 'legacy' ? '历史记录（legacy）'
                      : selectedDetail.verification_source === 'gate' ? '门禁回执（gate）' : '待验证'
                  }</div>
                  <div className="feed-grid">
                    {selectedDetail.receipts.map((receipt) => (
                      <div className="info-card" key={receipt.id}>
                        <strong>{receipt.gate_id} · {receipt.result}</strong>
                        <dl className="intent-meta">
                          <dt>修订</dt><dd>{receipt.intent_revision}</dd>
                          <dt>候选</dt><dd><code>{receipt.candidate_sha}</code></dd>
                          <dt>目标基线</dt><dd><code>{receipt.target_base_sha}</code></dd>
                          <dt>集成提交</dt><dd><code>{receipt.integrated_sha}</code></dd>
                          <dt>证据</dt><dd><code>{receipt.evidence_ref}</code></dd>
                          <dt>时间</dt><dd>{receipt.created_at}</dd>
                        </dl>
                      </div>
                    ))}
                  </div>
                </section>

                {selectedDetail.summary_fact && (
                  <div className="info-card">
                    <div className="section-label">压缩结论</div>
                    <div style={{ fontSize: 12, color: 'var(--fg-1)' }}>{selectedDetail.summary_fact}</div>
                  </div>
                )}

                {selectedDetail.last_error && (
                  <div className="info-card" style={{ borderColor: 'var(--err)' }}>
                    <div className="section-label" style={{ color: 'var(--err)' }}>最近报错</div>
                    <pre className="log-pre">{selectedDetail.last_error}</pre>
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
                        <button key={f} type="button" className="file-chip" onClick={() => void openWorkspaceFile(f)}>
                          <FileCode2 size={11} />
                          {f}
                        </button>
                      ))}
                    </div>
                  </div>
                )}

                {canSetStatus && (
                  <section>
                    <div className="section-label">手动状态</div>
                    <div className="chip-row">
                      {MANUAL_STATUSES.map((status) => (
                        <button key={status} type="button" className="icon-btn"
                          disabled={writing || selectedDetail.status === status}
                          onClick={() => void updateIntent(selectedDetail, { status })}>
                          {STATUS_LABELS[status]}
                        </button>
                      ))}
                    </div>
                  </section>
                )}

                <EvidenceSection title="当前活跃阻塞与提示" facts={activeEvidence} />
                <EvidenceSection title="已解决／历史证据" facts={historicalEvidence} />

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
              className="field-input"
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

      {goalModalOpen && (
        <div className="modal-backdrop" onClick={() => setGoalModalOpen(false)}>
          <div className="modal-card" onClick={(e) => e.stopPropagation()}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <strong>注入新开发 / 自维护意图（归属 {newStage || targetMilestone}）</strong>
              <button type="button" className="icon-btn" onClick={() => setGoalModalOpen(false)}>
                <X size={12} />
              </button>
            </div>
            <div className="chip-row">
              {snapshot.domains.map((d) => (
                <button
                  key={d.id}
                  type="button"
                  className={`dom-pill${newIntentDomain === d.id ? ' active' : ''}`}
                  onClick={() => setNewIntentDomain(d.id)}
                >
                  {d.code} · {d.name}
                </button>
              ))}
            </div>
            <input
              className="field-input"
              placeholder="可选编号（留空自动生成 RFC-XXXX）"
              value={newIntentId}
              onChange={(e) => setNewIntentId(e.target.value)}
            />
            <input
              className="field-input"
              placeholder="意图标题（如：修复微信桥接哈希漂移）"
              value={newIntentTitle}
              onChange={(e) => setNewIntentTitle(e.target.value)}
            />
            <textarea
              className="field-textarea"
              rows={3}
              placeholder="具体目标与验收边界..."
              value={newIntentGoal}
              onChange={(e) => setNewIntentGoal(e.target.value)}
            />
            <div className="goal-options">
              <GoalPopover label="阶段" value={newStage} onChange={setNewStage}
                options={[{ value: '', label: `默认 ${targetMilestone}` },
                  ...[...snapshot.stages].sort((a, b) => a.sort_order - b.sort_order).map((stage) => ({
                    value: stage.id, label: `${stage.id} · ${stage.title}`,
                  }))]} />
              <GoalPopover label="门禁" value={newGate} onChange={setNewGate}
                options={[{ value: '', label: '默认' }, ...GATE_IDS.map((id) => ({ value: id, label: id }))]} />
            </div>
            <label className="goal-scope">
              <span>作用域路径（可选，逗号分隔）</span>
              <input className="field-input" placeholder="例如 ops/ayin-forge/ui/, docs/specs/"
                value={newScopes} onChange={(event) => setNewScopes(event.target.value)} />
            </label>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button type="button" className="icon-btn" onClick={() => setGoalModalOpen(false)}>取消</button>
              <button type="button" className="icon-btn primary" disabled={writing} onClick={() => void submitNewGoal()}>注入到画布</button>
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
