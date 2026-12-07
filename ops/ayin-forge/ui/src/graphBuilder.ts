import { MarkerType, type Edge, type Node } from '@xyflow/react';
import type { CurvedEdgeData } from './edges';
import { EDGE_PALETTE, NODE_PALETTE } from './palette';
import {
  MILESTONE_TITLES,
  type CardKind,
  type DigestItem,
  type EdgeSemantic,
  type FactItem,
  type ForgeNodeData,
  type ForgeSnapshot,
  type IntentItem,
} from './types';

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

/** Assign siblingIndex/siblingCount per source node sorted by target Y so curves & labels fan smoothly. */
function assignEdgeLanes(
  nodes: Node<ForgeNodeData>[],
  edges: Edge<CurvedEdgeData>[],
): Edge<CurvedEdgeData>[] {
  const yByNode = new Map(nodes.map((n) => [n.id, n.position.y + (n.height ?? 116) / 2]));
  const bySource = new Map<string, Edge<CurvedEdgeData>[]>();
  for (const e of edges) {
    const list = bySource.get(e.source) ?? [];
    list.push(e);
    bySource.set(e.source, list);
  }
  const laneMeta = new Map<string, { idx: number; cnt: number }>();
  for (const group of bySource.values()) {
    group.sort((a, b) => (yByNode.get(a.target) ?? 0) - (yByNode.get(b.target) ?? 0));
    group.forEach((e, idx) => laneMeta.set(e.id, { idx, cnt: group.length }));
  }
  return edges.map((e) => {
    const m = laneMeta.get(e.id);
    if (!m || !e.data) return e;
    return {
      ...e,
      data: { ...e.data, siblingIndex: m.idx, siblingCount: m.cnt },
    };
  });
}

function factToKind(fact: FactItem): { nodeKind: CardKind; edgeKind: EdgeSemantic } {
  if (fact.fact_type === 'test_proof') return { nodeKind: 'proof', edgeKind: 'proves' };
  if (fact.fact_type === 'blocker') return { nodeKind: 'blocker', edgeKind: 'blocks' };
  if (fact.fact_type === 'hint') return { nodeKind: 'hint', edgeKind: 'produces' };
  return { nodeKind: 'fact', edgeKind: 'produces' };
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
  focusMode: boolean; // true = self-organizing progressive view (fold completed digests & future horizons)
  expandedMilestones: Set<string>;
  prevPositions: Map<string, { x: number; y: number }>;
  preserveDrag: boolean;
}

/**
 * Self-organizing ARTEX Exploration Chain Graph:
 * - Completed milestones auto-collapse into crisp Emerald Digest cards (click to expand in-place).
 * - Active frontier milestone(s) bloom open left-to-right: Goal -> Intents -> Sub-Intents -> Facts/Hints/Proofs/Blockers.
 * - Future locked milestones fold into compact Horizon cards until unlocked (or clicked to peek).
 */
export function buildExplorationGraph(
  snap: ForgeSnapshot,
  opts: ExplorationBuildOptions,
): { nodes: Node<ForgeNodeData>[]; edges: Edge<CurvedEdgeData>[] } {
  const nodes: Node<ForgeNodeData>[] = [];
  const edges: Edge<CurvedEdgeData>[] = [];

  const milestones = Array.from(new Set(snap.intents.map((i) => i.milestone))).sort();
  const byMilestone = new Map<string, IntentItem[]>();
  for (const m of milestones) byMilestone.set(m, []);
  for (const intent of snap.intents) {
    byMilestone.get(intent.milestone)?.push(intent);
  }

  const digestMap = new Map<string, DigestItem>();
  for (const d of snap.digests ?? []) {
    if (d.active) digestMap.set(d.milestone, d);
  }

  const factsByIntent = new Map<string, FactItem[]>();
  for (const f of snap.recent_facts) {
    if (!f.intent_id) continue;
    const list = factsByIntent.get(f.intent_id) ?? [];
    list.push(f);
    factsByIntent.set(f.intent_id, list);
  }

  // Root node
  nodes.push(
    makeNode('root:v0.1', {
      kind: 'root',
      code: '#v0.1',
      badge: `${snap.summary.verified}/${snap.summary.total_intents}`,
      title: 'AyinOS Checkpoint v0.1',
      subtitle: `${snap.repo.branch}@${snap.repo.head_short} · 先建业务闭环，M4 统一加固`,
      status: snap.summary.running > 0 ? 'running' : 'active',
    }),
  );

  // Determine which milestones are completed, active frontier, or future horizon
  const milestoneMeta = milestones.map((m) => {
    const items = byMilestone.get(m) ?? [];
    const allVerified = items.length > 0 && items.every((i) => i.status === 'verified');
    const isFrontier = items.some((i) =>
      ['running', 'verifying', 'ready', 'blocked', 'failed'].includes(i.status),
    );
    const verifiedCount = items.filter((i) => i.status === 'verified').length;
    return { m, items, allVerified, isFrontier, verifiedCount };
  });

  // Fan out milestones/digests cleanly from Root into Column 1 (matching ARTEX's compact 3-4 column silhouette!)
  let futureCollapsedShown = 0;
  const visibleIntentIds = new Set<string>();

  for (const info of milestoneMeta) {
    const { m, items, allVerified, isFrontier, verifiedCount } = info;
    const matchedItems = opts.filterDomain ? items.filter((i) => i.domain_id === opts.filterDomain) : items;
    const domainMatches = !opts.filterDomain || matchedItems.length > 0;
    const userExpanded = opts.expandedMilestones.has(m);

    // Case 1: Completed milestone folded into a Digest card in focusMode (respects focusMode even under domain filter!)
    if (allVerified && opts.focusMode && !userExpanded) {
      const dg = digestMap.get(m);
      const id = `digest:${m}`;
      const badgeText = opts.filterDomain
        ? `${opts.filterDomain} · ${matchedItems.length}/${items.length}`
        : `${verifiedCount}/${items.length}`;
      nodes.push(
        makeNode(id, {
          kind: 'digest',
          code: `#${m} 摘要`,
          badge: badgeText,
          title: dg?.title ?? `${m} · ${MILESTONE_TITLES[m] ?? m}`,
          subtitle: dg?.summary ?? `已完成 ${verifiedCount} 项意图（点击展开明细）`,
          status: 'done',
          dimmed: !domainMatches,
          collapsible: true,
          expanded: false,
          milestoneId: m,
        }),
      );
      edges.push(makeEdge(`e:root->${id}`, 'root:v0.1', id, 'goal', false, !domainMatches));
      continue;
    }

    // Case 2: Future locked milestone folded into Horizon card in focusMode (respects focusMode even under domain filter!)
    if (!allVerified && !isFrontier && opts.focusMode && !userExpanded) {
      futureCollapsedShown += 1;
      // Without domain filter show next 1 horizon cleanly; with domain filter keep any horizon that matches the domain
      if (!opts.filterDomain && futureCollapsedShown > 1) continue;
      if (opts.filterDomain && !domainMatches && futureCollapsedShown > 1) continue;
      const id = `milestone:${m}`;
      const badgeText = opts.filterDomain
        ? `${opts.filterDomain} · ${matchedItems.length} 意图`
        : `${items.length} 意图`;
      nodes.push(
        makeNode(id, {
          kind: 'milestone',
          code: `#${m}`,
          badge: badgeText,
          title: MILESTONE_TITLES[m] ?? m,
          subtitle: `待前序完成后自动展开（点击预览）`,
          status: 'horizon',
          dimmed: !domainMatches,
          collapsible: true,
          expanded: false,
          milestoneId: m,
        }),
      );
      edges.push(makeEdge(`e:root->${id}`, 'root:v0.1', id, 'goal', false, !domainMatches));
      continue;
    }

    // Case 3: Expanded Milestone (Active Frontier, user-expanded, or Full Graph mode)
    const mNodeId = `milestone:${m}`;
    nodes.push(
      makeNode(mNodeId, {
        kind: 'milestone',
        code: `#${m}`,
        badge: `${verifiedCount}/${items.length}`,
        title: MILESTONE_TITLES[m] ?? m,
        subtitle: allVerified ? '点击收起为阶段摘要' : isFrontier ? '当前活跃推进前沿' : '点击收起',
        status: allVerified ? 'done' : isFrontier ? 'active' : 'queued',
        dimmed: !domainMatches,
        collapsible: opts.focusMode && !isFrontier,
        expanded: true,
        milestoneId: m,
      }),
    );
    edges.push(
      makeEdge(
        `e:root->${mNodeId}`,
        'root:v0.1',
        mNodeId,
        'goal',
        isFrontier,
        !domainMatches,
      ),
    );

    // Add all intents belonging to this expanded milestone
    for (const intent of items) {
      const dimmed = Boolean(opts.filterDomain && intent.domain_id !== opts.filterDomain);
      const iNodeId = `intent:${intent.id}`;
      visibleIntentIds.add(intent.id);

      nodes.push(
        makeNode(iNodeId, {
          kind: 'intent',
          code: `#${intent.id}`,
          badge: intent.domain_id,
          priority: `P${intent.priority ?? 6}`,
          title: intent.title,
          subtitle:
            intent.summary_fact ||
            (intent.last_error
              ? `错误: ${intent.last_error.slice(0, 64)}`
              : `${intent.worker_kind}${intent.head_commit ? ` · ${intent.head_commit}` : ''}`),
          status: intent.status,
          metaRight: intent.origin && intent.origin !== 'seed' ? intent.origin : intent.worker_kind,
          dimmed,
          intentId: intent.id,
          domainId: intent.domain_id,
        }),
      );

      // Connect from parent sub-intent if dynamically spawned, else from milestone if no in-milestone dependency
      const hasParentInView = Boolean(
        intent.parent_intent_id && items.some((x) => x.id === intent.parent_intent_id),
      );
      const sameMilestoneDeps = intent.depends_on.filter((d) => items.some((x) => x.id === d));

      if (hasParentInView && intent.parent_intent_id) {
        edges.push(
          makeEdge(
            `e:sub:${intent.parent_intent_id}->${intent.id}`,
            `intent:${intent.parent_intent_id}`,
            iNodeId,
            'spawn',
            intent.status === 'running' || intent.status === 'ready',
            dimmed,
          ),
        );
      } else if (sameMilestoneDeps.length === 0) {
        edges.push(
          makeEdge(
            `e:m:${m}->${intent.id}`,
            mNodeId,
            iNodeId,
            'spawn',
            intent.status === 'running' || intent.status === 'ready',
            dimmed,
          ),
        );
      }

      // Attach distilled Facts / Hints / Proofs / Blockers branching out to the right
      const iFacts = (factsByIntent.get(intent.id) ?? []).slice(0, 3);
      for (const fact of iFacts) {
        const { nodeKind, edgeKind } = factToKind(fact);
        const fNodeId = `fact:${fact.id}`;
        nodes.push(
          makeNode(fNodeId, {
            kind: nodeKind,
            code: `#${fact.id}`,
            badge: fact.fact_type,
            title: fact.title,
            subtitle: fact.body,
            metaRight: fact.domain_id || intent.domain_id,
            dimmed,
            intentId: intent.id,
            factId: fact.id,
            evidenceRef: fact.evidence_ref,
          }),
        );
        edges.push(makeEdge(`e:f:${intent.id}->${fact.id}`, iNodeId, fNodeId, edgeKind, false, dimmed));
      }
    }
  }

  // Add real dependency edges ONLY between visible intents in the SAME milestone (cross-milestone deps are carried cleanly by the Milestone spine!)
  const intentById = new Map(snap.intents.map((i) => [i.id, i]));
  for (const e of snap.edges) {
    if (!visibleIntentIds.has(e.from) || !visibleIntentIds.has(e.to)) continue;
    const src = intentById.get(e.from);
    const dst = intentById.get(e.to);
    if (!src || !dst || src.milestone !== dst.milestone) continue;
    const dimmed = Boolean(opts.filterDomain && src.domain_id !== opts.filterDomain && dst.domain_id !== opts.filterDomain);
    edges.push(
      makeEdge(
        `e:dep:${e.from}->${e.to}`,
        `intent:${e.from}`,
        `intent:${e.to}`,
        'depends',
        dst.status === 'running' || dst.status === 'ready',
        dimmed,
      ),
    );
  }

  const laidOut = layoutLayeredDag(nodes, edges, opts.prevPositions, opts.preserveDrag);
  return { nodes: laidOut, edges: assignEdgeLanes(laidOut, edges) };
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
