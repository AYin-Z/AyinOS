import { MarkerType, type Edge, type Node } from '@xyflow/react';
import type { CurvedEdgeData } from './edges';
import { EDGE_PALETTE, NODE_PALETTE } from './palette';
import type { EdgeSemantic, ForgeNodeData, ForgeSnapshot, IntentItem } from './types';

function makeEdge(
  id: string,
  source: string,
  target: string,
  semantic: EdgeSemantic,
  animated = false,
  dimmed = false,
): Edge<CurvedEdgeData> {
  const spec = EDGE_PALETTE[semantic];
  return {
    id,
    source,
    target,
    type: 'curved',
    animated,
    data: {
      label: spec.label,
      kind: semantic,
      count: 1,
      color: spec.color,
      animated,
      dimmed,
      siblingIndex: 0,
      siblingCount: 1,
    },
    markerEnd: {
      type: MarkerType.ArrowClosed,
      color: spec.color,
      width: 14,
      height: 14,
    },
  };
}

/** Sort outgoing lanes by target Y and separate labels entering the same handle. */
function assignEdgeLanes(
  nodes: Node<ForgeNodeData>[],
  edges: Edge<CurvedEdgeData>[],
): Edge<CurvedEdgeData>[] {
  const centers = new Map(nodes.map((n) => [n.id, {
    x: n.position.x + (n.width ?? 264) / 2,
    y: n.position.y + (n.height ?? 116) / 2,
  }]));
  const outgoing = new Map<string, Edge<CurvedEdgeData>[]>();
  const incoming = new Map<string, Edge<CurvedEdgeData>[]>();
  for (const edge of edges) {
    const source = centers.get(edge.source);
    const target = centers.get(edge.target);
    const dx = (target?.x ?? 0) - (source?.x ?? 0);
    edge.sourceHandle = dx < -64 ? 'left' : 'right';
    edge.targetHandle = dx > 64 ? 'left' : 'right';
    const groupKey = JSON.stringify([edge.target, edge.targetHandle]);
    const siblings = outgoing.get(edge.source) ?? [];
    siblings.push(edge);
    outgoing.set(edge.source, siblings);
    if (!edge.data?.dimmed) {
      const arrivals = incoming.get(groupKey) ?? [];
      arrivals.push(edge);
      incoming.set(groupKey, arrivals);
    }
  }
  for (const group of outgoing.values()) {
    group.sort((a, b) => (centers.get(a.target)?.y ?? 0) - (centers.get(b.target)?.y ?? 0)
      || a.id.localeCompare(b.id));
    group.forEach((edge, index) => {
      if (!edge.data) return;
      edge.data.siblingIndex = index;
      edge.data.siblingCount = group.length;
    });
  }
  for (const group of incoming.values()) {
    group.sort((a, b) => (centers.get(a.source)?.y ?? 0) - (centers.get(b.source)?.y ?? 0)
      || a.id.localeCompare(b.id));
    group.forEach((edge, index) => {
      if (edge.data) edge.data.targetOffset = (index - (group.length - 1) / 2) * 24;
    });
  }
  return edges;
}

function makeNode(id: string, data: ForgeNodeData): Node<ForgeNodeData> {
  const dim = NODE_PALETTE[data.kind];
  return {
    id,
    type: 'forgeCard',
    position: { x: 0, y: 0 },
    width: dim.width,
    height: dim.height,
    initialWidth: dim.width,
    initialHeight: dim.height,
    style: { width: dim.width, height: dim.height },
    data,
  };
}

/**
 * Longest-path topological layered layout with barycenter Y-ordering.
 * Ensures nodes flow horizontally left-to-right with zero vertical pileups or overlapping cards.
 */
function layoutLayeredDag(
  nodes: Node<ForgeNodeData>[],
  edges: Edge[],
  prevPositions: Map<string, { x: number; y: number }>,
  preserveDrag: boolean,
): Node<ForgeNodeData>[] {
  const nodeMap = new Map(nodes.map((n) => [n.id, n]));
  const inEdges = new Map<string, string[]>();
  const outEdges = new Map<string, string[]>();
  for (const n of nodes) {
    inEdges.set(n.id, []);
    outEdges.set(n.id, []);
  }
  for (const e of edges) {
    if (!nodeMap.has(e.source) || !nodeMap.has(e.target)) continue;
    outEdges.get(e.source)?.push(e.target);
    inEdges.get(e.target)?.push(e.source);
  }

  // Compute longest path depth (layer index) via Kahn's topological order
  const indeg = new Map<string, number>();
  for (const n of nodes) indeg.set(n.id, inEdges.get(n.id)?.length ?? 0);
  const queue: string[] = [];
  for (const [id, d] of indeg) {
    if (d === 0) queue.push(id);
  }
  const rank = new Map<string, number>();
  for (const id of queue) rank.set(id, 0);

  const topoOrder: string[] = [];
  while (queue.length > 0) {
    const u = queue.shift()!;
    topoOrder.push(u);
    const ru = rank.get(u) ?? 0;
    for (const v of outEdges.get(u) ?? []) {
      const nextR = Math.max(rank.get(v) ?? 0, ru + 1);
      rank.set(v, nextR);
      const rem = (indeg.get(v) ?? 1) - 1;
      indeg.set(v, rem);
      if (rem === 0) queue.push(v);
    }
  }
  // Fallback for any unvisited nodes
  for (const n of nodes) {
    if (!rank.has(n.id)) rank.set(n.id, 0);
  }

  const layers = new Map<number, Node<ForgeNodeData>[]>();
  for (const n of nodes) {
    const r = rank.get(n.id) ?? 0;
    const list = layers.get(r) ?? [];
    list.push(n);
    layers.set(r, list);
  }

  const sortedRanks = Array.from(layers.keys()).sort((a, b) => a - b);
  const COL_GAP = 116;
  const ROW_GAP = 28;

  // Compute X per column based on max node width in prior columns
  const colX = new Map<number, number>();
  let curX = 24;
  for (const r of sortedRanks) {
    colX.set(r, curX);
    const maxW = Math.max(...(layers.get(r) ?? []).map((n) => n.width ?? 250));
    curX += maxW + COL_GAP;
  }

  // Order each column by barycenter of parents in previous columns to minimize crossings
  const yCenter = new Map<string, number>();
  const computedPos = new Map<string, { x: number; y: number }>();

  for (const r of sortedRanks) {
    const col = layers.get(r) ?? [];
    col.sort((a, b) => {
      const parentsA = (inEdges.get(a.id) ?? []).map((p) => yCenter.get(p)).filter((v): v is number => v !== undefined);
      const parentsB = (inEdges.get(b.id) ?? []).map((p) => yCenter.get(p)).filter((v): v is number => v !== undefined);
      const baryA = parentsA.length ? parentsA.reduce((s, v) => s + v, 0) / parentsA.length : 0;
      const baryB = parentsB.length ? parentsB.reduce((s, v) => s + v, 0) / parentsB.length : 0;
      if (Math.abs(baryA - baryB) > 1) return baryA - baryB;
      return a.id.localeCompare(b.id);
    });

    const totalH = col.reduce((sum, n) => sum + (n.height ?? 116), 0) + Math.max(0, col.length - 1) * ROW_GAP;
    // Center around average parent barycenter if available, else center around 220
    const allParents = col
      .flatMap((n) => inEdges.get(n.id) ?? [])
      .map((p) => yCenter.get(p))
      .filter((v): v is number => v !== undefined);
    const anchorCenter =
      allParents.length > 0
        ? allParents.reduce((s, v) => s + v, 0) / allParents.length
        : Math.max(220, totalH / 2 + 24);

    let y = Math.max(24, anchorCenter - totalH / 2);
    for (const n of col) {
      const h = n.height ?? 116;
      const x = colX.get(r) ?? 24;
      computedPos.set(n.id, { x, y });
      yCenter.set(n.id, y + h / 2);
      y += h + ROW_GAP;
    }
  }

  return nodes.map((n) => ({
    ...n,
    position: (preserveDrag && prevPositions.get(n.id)) || computedPos.get(n.id) || { x: 0, y: 0 },
  }));
}

export interface ExplorationBuildOptions {
  filterDomain: string | null;
  focusMode: boolean;
  expandedStages: Set<string>;
  prevPositions: Map<string, { x: number; y: number }>;
  preserveDrag: boolean;
}

export function buildExplorationGraph(
  snap: ForgeSnapshot,
  opts: ExplorationBuildOptions,
): { nodes: Node<ForgeNodeData>[]; edges: Edge<CurvedEdgeData>[] } {
  const stages = [...snap.stages].sort((a, b) => a.sort_order - b.sort_order || a.id.localeCompare(b.id));
  const members = new Map<string | null, IntentItem[]>();
  for (const intent of snap.intents) {
    const group = members.get(intent.stage_id) ?? [];
    group.push(intent);
    members.set(intent.stage_id, group);
  }

  // Materialize the logical graph independently of its visible projection.
  const logicalNodes = new Map<string, Node<ForgeNodeData>>();
  const stageByNode = new Map<string, string>();
  const folded = new Set<string>();
  const logicalEdges = [...snap.typed_edges];
  const evidenceByIntent = new Map<string, Node<ForgeNodeData>[]>();
  const facts = new Map(snap.facts.map((fact) => [fact.id, fact]));
  for (const fact of snap.active_blockers) facts.set(fact.id, fact);
  const typedEvidence = new Set(logicalEdges.map(({ kind, from, to }) => JSON.stringify([kind, from, to])));

  const addEvidence = (id: string, intentId: string, data: ForgeNodeData, kind: 'blocks' | 'proves') => {
    const node = makeNode(`evidence:${id}`, data);
    logicalNodes.set(node.id, node);
    const group = evidenceByIntent.get(intentId) ?? [];
    group.push(node);
    evidenceByIntent.set(intentId, group);
    if (!typedEvidence.has(JSON.stringify([kind, id, intentId]))) {
      logicalEdges.push({ id: JSON.stringify([kind, id, intentId]), from: id, to: intentId, kind });
    }
  };

  const proofs = new Map<string, { id: string; time: string; title: string; subtitle: string }>();
  for (const fact of facts.values()) {
    if (!fact.intent_id || fact.lifecycle !== 'active') continue;
    if (fact.fact_type === 'blocker' || fact.fact_type === 'hint') {
      addEvidence(fact.id, fact.intent_id, {
        kind: fact.fact_type, code: fact.id, title: fact.title, subtitle: fact.body,
        intentId: fact.intent_id, factId: fact.id, evidenceRef: fact.evidence_ref,
      }, 'blocks');
    } else if (fact.fact_type === 'test_proof' && !proofs.has(fact.intent_id)) {
      // Facts arrive newest first, including ties within the same second.
      proofs.set(fact.intent_id, { id: fact.id, time: fact.created_at, title: fact.title, subtitle: fact.body });
    }
  }
  for (const receipt of snap.gate_receipts) {
    const previous = proofs.get(receipt.intent_id);
    if (previous && previous.time > receipt.created_at) continue;
    proofs.set(receipt.intent_id, {
      id: receipt.id, time: receipt.created_at, title: receipt.gate_id,
      subtitle: `${receipt.result} · ${receipt.integrated_sha.slice(0, 12)}`,
    });
  }
  for (const [intentId, proof] of proofs) {
    addEvidence(proof.id, intentId, {
      kind: 'proof', code: proof.id, title: proof.title, subtitle: proof.subtitle, intentId,
    }, 'proves');
  }

  // Stage columns preserve sort_order even when orthogonal relations form cycles.
  let x = 24;
  for (const stage of stages) {
    const id = `stage:${stage.id}`;
    const items = members.get(stage.id) ?? [];
    const collapsible = opts.focusMode && stage.status !== 'active' && stage.counts.total > 0;
    const expanded = !collapsible || opts.expandedStages.has(stage.id);
    if (!expanded) folded.add(id);
    const activeEvidence = items.reduce((count, intent) => count +
      (evidenceByIntent.get(intent.id) ?? []).filter((node) => node.data.kind !== 'proof').length, 0);
    const digest = snap.digests?.find((item) => item.active && item.milestone === stage.id);
    const stageNode = makeNode(id, {
      kind: !expanded && stage.status === 'verified' ? 'digest' : 'stage',
      code: stage.id,
      title: stage.title,
      badge: stage.counts.total ? `${stage.counts.verified}/${stage.counts.total}` : undefined,
      subtitle: stage.counts.total === 0 ? '空阶段 · 0 意图'
        : expanded ? undefined
        : activeEvidence ? `${activeEvidence} 条活跃阻塞或提示 · 点击展开`
        : stage.status === 'verified' ? digest?.summary ?? '点击展开已完成意图'
        : '后续阶段 · 点击预览',
      status: stage.status === 'pending' ? 'horizon' : stage.status,
      dimmed: Boolean(opts.filterDomain && !items.some((item) => item.domain_id === opts.filterDomain)),
      stageId: stage.id, collapsible, expanded,
    });
    stageNode.position = { x, y: 24 };
    logicalNodes.set(id, stageNode);

    let y = 178;
    for (const intent of items) {
      const node = makeNode(`intent:${intent.id}`, {
        kind: 'intent', code: intent.id, title: intent.title, badge: intent.domain_id,
        priority: `P${intent.priority ?? 6}`,
        subtitle: intent.summary_fact || intent.last_error || intent.worker_kind,
        status: intent.status, intentId: intent.id, domainId: intent.domain_id,
        dimmed: Boolean(opts.filterDomain && intent.domain_id !== opts.filterDomain),
      });
      node.position = { x: x + 310, y };
      logicalNodes.set(node.id, node);
      stageByNode.set(node.id, id);
      const evidence = evidenceByIntent.get(intent.id) ?? [];
      for (const [index, item] of evidence.entries()) {
        item.position = { x, y: y + index * 132 };
        item.data.dimmed = node.data.dimmed;
        stageByNode.set(item.id, id);
      }
      y += Math.max(156, evidence.length * 132);
    }
    x += expanded && items.length ? 760 : 390;
  }

  // Project hidden endpoints onto stage cards and omit relations internal to a folded card.
  const visibleId = (id: string) => {
    if (!logicalNodes.has(id)) return undefined;
    const stage = stageByNode.get(id);
    return stage && folded.has(stage) ? stage : id;
  };
  const nodes = [...logicalNodes.values()]
    .filter((node) => visibleId(node.id) === node.id)
    .filter((node) => node.data.kind === 'stage' || node.data.kind === 'digest' || stageByNode.has(node.id))
    .map((node) => ({ ...node, position: (opts.preserveDrag && opts.prevPositions.get(node.id)) || node.position }));
  const visibleNodes = new Map(nodes.map((node) => [node.id, node]));
  const projected = new Map<string, Edge<CurvedEdgeData>>();
  for (const relation of logicalEdges) {
    const { kind, from, to } = relation;
    const originalSource = kind === 'contains' ? `stage:${from}`
      : kind === 'blocks' || kind === 'proves' ? `evidence:${from}` : `intent:${from}`;
    const originalTarget = `intent:${to}`;
    const source = visibleId(originalSource);
    const target = visibleId(originalTarget);
    if (!source || !target || source === target || !visibleNodes.has(source) || !visibleNodes.has(target)) continue;

    const changed = source !== originalSource || target !== originalTarget;
    const key = changed ? JSON.stringify([source, target, kind]) : relation.id;
    const dimmed = Boolean(logicalNodes.get(originalSource)?.data.dimmed && logicalNodes.get(originalTarget)?.data.dimmed);
    const existing = projected.get(key);
    if (existing?.data) {
      existing.data.count += 1;
      existing.data.dimmed &&= dimmed;
      continue;
    }
    const targetStatus = visibleNodes.get(target)?.data.status;
    const edge = makeEdge(key, source, target, kind, kind === 'depends' && targetStatus === 'running', dimmed);
    if (edge.data && kind === 'depends' && folded.has(source) && folded.has(target)) {
      edge.data.label = '阶段推进';
    }
    projected.set(key, edge);
  }
  return { nodes, edges: assignEdgeLanes(nodes, [...projected.values()]) };
}

export function buildDomainCoverageGraph(
  snap: ForgeSnapshot,
  prevPositions: Map<string, { x: number; y: number }>,
  preserveDrag: boolean,
): { nodes: Node<ForgeNodeData>[]; edges: Edge<CurvedEdgeData>[] } {
  const nodes: Node<ForgeNodeData>[] = snap.domains.map((d) => {
    const status =
      d.counts.verified === d.counts.total && d.counts.total > 0
        ? 'verified'
        : d.counts.running > 0
          ? 'running'
          : d.counts.ready > 0
            ? 'ready'
            : 'queued';
    const cov = d.real_coverage;
    const covText = cov
      ? `实仓 ${cov.total_files} 文件 · 代码 ${cov.code_files} · 测试 ${cov.test_files}`
      : d.milestone_scope;
    return makeNode(`domain:${d.id}`, {
      kind: 'domain',
      code: d.code,
      badge: `${d.counts.verified}/${d.counts.total}`,
      title: d.name,
      subtitle: d.summary,
      coverageText: covText,
      status,
      progressPct: d.progress_pct,
      metaRight: d.milestone_scope,
      domainId: d.id,
    });
  });

  const domainLinks: Array<[string, string]> = [
    ['D0', 'D1'],
    ['D0', 'D2'],
    ['D0', 'D4'],
    ['D1', 'D3'],
    ['D2', 'D3'],
    ['D2', 'D5'],
    ['D4', 'D5'],
    ['D3', 'D5'],
  ];

  const valid = new Set(snap.domains.map((d) => d.id));
  const edges: Edge<CurvedEdgeData>[] = domainLinks
    .filter(([s, t]) => valid.has(s) && valid.has(t))
    .map(([s, t]) => makeEdge(`e:dom:${s}->${t}`, `domain:${s}`, `domain:${t}`, 'domain', false, false));

  const laidOut = layoutLayeredDag(nodes, edges, prevPositions, preserveDrag);
  return { nodes: laidOut, edges: assignEdgeLanes(laidOut, edges) };
}
