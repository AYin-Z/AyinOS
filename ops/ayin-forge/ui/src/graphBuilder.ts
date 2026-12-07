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
    const dy = (target?.y ?? 0) - (source?.y ?? 0);
    const mostlyVertical = Math.abs(dy) > Math.abs(dx) * 1.15 && Math.abs(dy) > 68;
    if (mostlyVertical) {
      edge.sourceHandle = dy >= 0 ? 'bottom' : 'top';
      edge.targetHandle = dy >= 0 ? 'top' : 'bottom';
    } else {
      edge.sourceHandle = dx < -64 ? 'left' : 'right';
      edge.targetHandle = dx > 64 ? 'left' : 'right';
    }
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

  // Plan A: Compact 3-per-row serpentine wrap for folded stages + dynamic topological horizontal swimlanes for expanded stages.
  const FOLDED_PER_ROW = 3;
  const FOLDED_COL_STEP = 344;
  const FOLDED_ROW_STEP = 186;
  const INTENT_COL_STEP = 344;
  const INTENT_ROW_GAP = 26;
  const EVIDENCE_GAP_X = 96;
  const EVIDENCE_ROW_STEP = 114;
  const STAGE_BAND_GAP = 64;
  const ORIGIN_X = 24;

  // Helper: compute internal longest-path topological rank for intents inside one expanded stage
  const computeInternalRanks = (items: IntentItem[]): Map<string, number> => {
    const idSet = new Set(items.map((i) => i.id));
    const indeg = new Map<string, number>();
    const out = new Map<string, string[]>();
    for (const item of items) {
      indeg.set(item.id, 0);
      out.set(item.id, []);
    }
    for (const rel of logicalEdges) {
      if (rel.kind !== 'depends' && rel.kind !== 'decomposes' && rel.kind !== 'repairs') continue;
      if (!idSet.has(rel.from) || !idSet.has(rel.to) || rel.from === rel.to) continue;
      // Avoid duplicate edges
      const list = out.get(rel.from)!;
      if (!list.includes(rel.to)) {
        list.push(rel.to);
        indeg.set(rel.to, (indeg.get(rel.to) ?? 0) + 1);
      }
    }
    const queue = items.filter((i) => (indeg.get(i.id) ?? 0) === 0).map((i) => i.id);
    const rank = new Map<string, number>();
    for (const id of queue) rank.set(id, 0);
    while (queue.length > 0) {
      const u = queue.shift()!;
      const ru = rank.get(u) ?? 0;
      for (const v of out.get(u) ?? []) {
        rank.set(v, Math.max(rank.get(v) ?? 0, ru + 1));
        const rem = (indeg.get(v) ?? 1) - 1;
        indeg.set(v, rem);
        if (rem === 0) queue.push(v);
      }
    }
    for (const item of items) {
      if (!rank.has(item.id)) rank.set(item.id, 0);
    }
    return rank;
  };

  let cursorY = 24;
  let foldedRunIndex = 0;
  let foldedRowStartY = cursorY;

  const flushFoldedRun = () => {
    if (foldedRunIndex === 0) return;
    const rowsUsed = Math.ceil(foldedRunIndex / FOLDED_PER_ROW);
    cursorY = foldedRowStartY + rowsUsed * FOLDED_ROW_STEP + 24;
    foldedRunIndex = 0;
  };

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
    logicalNodes.set(id, stageNode);

    if (!expanded || items.length === 0) {
      // Compact 3-per-row true serpentine (Row 0 L->R, Row 1 R->L, Row 2 L->R...)
      if (foldedRunIndex === 0) foldedRowStartY = cursorY;
      const row = Math.floor(foldedRunIndex / FOLDED_PER_ROW);
      const colInRow = foldedRunIndex % FOLDED_PER_ROW;
      const col = row % 2 === 0 ? colInRow : FOLDED_PER_ROW - 1 - colInRow;
      stageNode.position = {
        x: ORIGIN_X + col * FOLDED_COL_STEP,
        y: foldedRowStartY + row * FOLDED_ROW_STEP,
      };
      foldedRunIndex += 1;

      // Keep hidden member nodes registered under stage for collapse projection
      for (const intent of items) {
        const node = makeNode(`intent:${intent.id}`, {
          kind: 'intent', code: intent.id, title: intent.title, badge: intent.domain_id,
          priority: `P${intent.priority ?? 6}`,
          subtitle: intent.summary_fact || intent.last_error || intent.worker_kind,
          status: intent.status, intentId: intent.id, domainId: intent.domain_id,
          dimmed: Boolean(opts.filterDomain && intent.domain_id !== opts.filterDomain),
        });
        node.position = { ...stageNode.position };
        logicalNodes.set(node.id, node);
        stageByNode.set(node.id, id);
        for (const ev of evidenceByIntent.get(intent.id) ?? []) {
          ev.position = { ...stageNode.position };
          ev.data.dimmed = node.data.dimmed;
          stageByNode.set(ev.id, id);
        }
      }
      continue;
    }

    // Expanded stage: flush any preceding folded serpentine block, then lay out as compact horizontal topological band
    flushFoldedRun();
    const bandTopY = cursorY;
    const ranks = computeInternalRanks(items);
    const byRank = new Map<number, IntentItem[]>();
    for (const item of items) {
      const r = ranks.get(item.id) ?? 0;
      const list = byRank.get(r) ?? [];
      list.push(item);
      byRank.set(r, list);
    }
    const sortedRanks = [...byRank.keys()].sort((a, b) => a - b);
    const intentStartX = ORIGIN_X + 320;
    const intentPosY = new Map<string, number>();

    let maxBandHeight = stageNode.height ?? 112;
    let maxRightX = intentStartX;

    for (const r of sortedRanks) {
      const colItems = (byRank.get(r) ?? []).sort((a, b) => a.id.localeCompare(b.id));
      const colX = intentStartX + r * INTENT_COL_STEP;
      let colY = bandTopY;
      for (const intent of colItems) {
        const node = makeNode(`intent:${intent.id}`, {
          kind: 'intent', code: intent.id, title: intent.title, badge: intent.domain_id,
          priority: `P${intent.priority ?? 6}`,
          subtitle: intent.summary_fact || intent.last_error || intent.worker_kind,
          status: intent.status, intentId: intent.id, domainId: intent.domain_id,
          dimmed: Boolean(opts.filterDomain && intent.domain_id !== opts.filterDomain),
        });
        node.position = { x: colX, y: colY };
        logicalNodes.set(node.id, node);
        stageByNode.set(node.id, id);
        intentPosY.set(intent.id, colY);
        const h = node.height ?? 124;
        colY += h + INTENT_ROW_GAP;
        maxRightX = Math.max(maxRightX, colX + (node.width ?? 272));
      }
      maxBandHeight = Math.max(maxBandHeight, colY - bandTopY - INTENT_ROW_GAP);
    }

    // On-demand right-side evidence column (ONLY allocates space when evidence actually exists!)
    const allStageEvidence: Array<{ intentId: string; ev: Node<ForgeNodeData>; baseY: number }> = [];
    for (const intent of items) {
      const evs = evidenceByIntent.get(intent.id) ?? [];
      const baseY = intentPosY.get(intent.id) ?? bandTopY;
      const dimmed = Boolean(opts.filterDomain && intent.domain_id !== opts.filterDomain);
      for (const ev of evs) {
        ev.data.dimmed = dimmed;
        stageByNode.set(ev.id, id);
        allStageEvidence.push({ intentId: intent.id, ev, baseY });
      }
    }
    if (allStageEvidence.length > 0) {
      allStageEvidence.sort((a, b) => a.baseY - b.baseY || a.ev.id.localeCompare(b.ev.id));
      const evX = maxRightX + EVIDENCE_GAP_X;
      let evCursorY = bandTopY;
      for (const entry of allStageEvidence) {
        const y = Math.max(entry.baseY, evCursorY);
        entry.ev.position = { x: evX, y };
        evCursorY = y + EVIDENCE_ROW_STEP;
      }
      maxBandHeight = Math.max(maxBandHeight, evCursorY - bandTopY - 12);
    }

    // Vertically center the Stage header card alongside its expanded intent band
    stageNode.position = {
      x: ORIGIN_X,
      y: bandTopY + Math.max(0, Math.round((maxBandHeight - (stageNode.height ?? 112)) / 2)),
    };
    cursorY = bandTopY + maxBandHeight + STAGE_BAND_GAP;
  }
  flushFoldedRun();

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
