import { MarkerType, type Edge, type Node } from '@xyflow/react';
import {
  MILESTONE_TITLES,
  type CardKind,
  type FactItem,
  type ForgeNodeData,
  type ForgeSnapshot,
  type IntentItem,
} from './types';

function makeEdge(
  id: string,
  source: string,
  target: string,
  kind: 'spawn' | 'depends' | 'produces' | 'domain',
  label: string,
  animated = false,
  dimmed = false,
): Edge {
  const palette: Record<typeof kind, string> = {
    spawn: '#10b981',
    depends: '#6366f1',
    produces: '#f59e0b',
    domain: '#38bdf8',
  };
  const stroke = palette[kind];
  return {
    id,
    source,
    target,
    type: 'default',
    animated,
    label,
    style: {
      stroke,
      strokeWidth: animated ? 2.2 : 1.7,
      opacity: dimmed ? 0.18 : 0.85,
      strokeDasharray: animated ? '5 4' : undefined,
    },
    labelStyle: {
      fill: stroke,
      fontSize: 10,
      fontWeight: 600,
      opacity: dimmed ? 0.2 : 0.95,
    },
    labelBgStyle: {
      fill: 'var(--rf-canvas)',
      fillOpacity: 0.88,
    },
    labelBgPadding: [4, 2],
    labelBgBorderRadius: 4,
    markerEnd: {
      type: MarkerType.ArrowClosed,
      color: stroke,
      width: 15,
      height: 15,
    },
  };
}

function factCardKind(fact: FactItem): CardKind {
  if (fact.fact_type === 'test_proof') return 'proof';
  if (fact.fact_type === 'blocker') return 'blocker';
  return 'fact';
}

export function buildExplorationGraph(
  snap: ForgeSnapshot,
  filterDomain: string | null,
): { nodes: Node<ForgeNodeData>[]; edges: Edge[] } {
  const nodes: Node<ForgeNodeData>[] = [];
  const edges: Edge[] = [];

  const milestones = Array.from(new Set(snap.intents.map((i) => i.milestone))).sort();
  const byMilestone = new Map<string, IntentItem[]>();
  for (const m of milestones) byMilestone.set(m, []);
  for (const intent of snap.intents) {
    byMilestone.get(intent.milestone)?.push(intent);
  }

  const factsByIntent = new Map<string, FactItem[]>();
  for (const f of snap.recent_facts) {
    if (!f.intent_id) continue;
    const list = factsByIntent.get(f.intent_id) ?? [];
    list.push(f);
    factsByIntent.set(f.intent_id, list);
  }

  // Layout columns matching ARTEX exploration chain:
  // Col 0: Root | Col 1: Milestone Goals | Col 2: Intents | Col 3: Distilled Facts & Proofs
  const X_ROOT = 20;
  const X_MILE = 320;
  const X_INTENT = 650;
  const X_FACT = 1010;

  const INTENT_H = 128;
  const FACT_H = 108;
  const MILE_GAP = 32;

  let curY = 24;
  const milestoneCenters: number[] = [];

  for (const m of milestones) {
    const mIntents = byMilestone.get(m) ?? [];
    const blockStart = curY;

    const allVerified = mIntents.length > 0 && mIntents.every((i) => i.status === 'verified');
    const anyActive = mIntents.some((i) => i.status === 'running' || i.status === 'ready' || i.status === 'verifying');
    const mStatus = allVerified ? 'done' : anyActive ? 'active' : 'queued';
    const mMatch = !filterDomain || mIntents.some((i) => i.domain_id === filterDomain);

    for (const intent of mIntents) {
      const iFacts = (factsByIntent.get(intent.id) ?? []).slice(0, 3);
      const rowSpan = Math.max(INTENT_H, iFacts.length * FACT_H);
      const intentY = curY + (rowSpan - INTENT_H) / 2;
      const dimmed = Boolean(filterDomain && intent.domain_id !== filterDomain);

      nodes.push({
        id: `intent:${intent.id}`,
        type: 'forgeCard',
        position: { x: X_INTENT, y: intentY },
        data: {
          kind: 'intent',
          code: `#${intent.id}`,
          badge: intent.domain_id,
          title: intent.title,
          subtitle: intent.summary_fact || `${intent.worker_kind}${intent.head_commit ? ` · ${intent.head_commit}` : ''}`,
          status: intent.status,
          metaRight: intent.milestone,
          dimmed,
          intentId: intent.id,
          domainId: intent.domain_id,
        },
      });

      const isActiveEdge = intent.status === 'running' || intent.status === 'ready';
      edges.push(
        makeEdge(
          `e:m:${m}->${intent.id}`,
          `milestone:${m}`,
          `intent:${intent.id}`,
          'spawn',
          '派生',
          isActiveEdge,
          dimmed,
        ),
      );

      iFacts.forEach((fact, idx) => {
        const fy = curY + idx * FACT_H;
        nodes.push({
          id: `fact:${fact.id}`,
          type: 'forgeCard',
          position: { x: X_FACT, y: fy },
          data: {
            kind: factCardKind(fact),
            code: `#${fact.id}`,
            badge: fact.fact_type,
            title: fact.title,
            subtitle: fact.body,
            metaRight: fact.domain_id || intent.domain_id,
            dimmed,
            intentId: intent.id,
            factId: fact.id,
            evidenceRef: fact.evidence_ref,
          },
        });
        edges.push(
          makeEdge(
            `e:f:${intent.id}->${fact.id}`,
            `intent:${intent.id}`,
            `fact:${fact.id}`,
            'produces',
            fact.fact_type === 'test_proof' ? '证明' : '产出',
            false,
            dimmed,
          ),
        );
      });

      curY += rowSpan + 14;
    }

    const blockEnd = Math.max(blockStart + 100, curY - 14);
    const mY = (blockStart + blockEnd) / 2 - 52;
    milestoneCenters.push(mY);

    const verifiedCount = mIntents.filter((i) => i.status === 'verified').length;
    nodes.push({
      id: `milestone:${m}`,
      type: 'forgeCard',
      position: { x: X_MILE, y: mY },
      data: {
        kind: 'milestone',
        code: `#${m}`,
        badge: `${verifiedCount}/${mIntents.length}`,
        title: MILESTONE_TITLES[m] ?? m,
        status: mStatus,
        dimmed: !mMatch,
      },
    });

    edges.push(
      makeEdge(
        `e:root->${m}`,
        'root:v0.1',
        `milestone:${m}`,
        'spawn',
        '目标',
        mStatus === 'active',
        !mMatch,
      ),
    );

    curY = blockEnd + MILE_GAP;
  }

  // Add intent-to-intent dependency edges only within cross-milestone or explicit deps
  // To avoid spaghetti, connect inter-intent deps across adjacent intents when helpful
  const intentMap = new Map(snap.intents.map((i) => [i.id, i]));
  for (const e of snap.edges) {
    const src = intentMap.get(e.from);
    const dst = intentMap.get(e.to);
    if (!src || !dst) continue;
    // Same-milestone dependencies show explicitly on intent column
    if (src.milestone === dst.milestone) {
      const dimmed = Boolean(filterDomain && src.domain_id !== filterDomain && dst.domain_id !== filterDomain);
      edges.push(
        makeEdge(
          `e:dep:${e.from}->${e.to}`,
          `intent:${e.from}`,
          `intent:${e.to}`,
          'depends',
          '依赖',
          dst.status === 'ready' || dst.status === 'running',
          dimmed,
        ),
      );
    }
  }

  // Root node centered vertically
  const rootY =
    milestoneCenters.length > 0
      ? (milestoneCenters[0] + milestoneCenters[milestoneCenters.length - 1]) / 2
      : 120;

  nodes.unshift({
    id: 'root:v0.1',
    type: 'forgeCard',
    position: { x: X_ROOT, y: rootY },
    data: {
      kind: 'root',
      code: '#v0.1',
      badge: `${snap.summary.verified}/${snap.summary.total_intents}`,
      title: 'AyinOS Checkpoint v0.1',
      subtitle: `${snap.repo.branch}@${snap.repo.head_short} · 先建业务闭环，M4 统一加固`,
      status: snap.summary.running > 0 ? 'running' : 'active',
    },
  });

  return { nodes, edges };
}

export function buildDomainCoverageGraph(
  snap: ForgeSnapshot,
): { nodes: Node<ForgeNodeData>[]; edges: Edge[] } {
  const positions: Record<string, { x: number; y: number }> = {
    D0: { x: 40, y: 170 },
    D1: { x: 370, y: 20 },
    D2: { x: 370, y: 165 },
    D4: { x: 370, y: 310 },
    D3: { x: 710, y: 95 },
    D5: { x: 710, y: 250 },
  };

  const nodes: Node<ForgeNodeData>[] = snap.domains.map((d, idx) => {
    const pos = positions[d.id] ?? { x: 40 + (idx % 3) * 320, y: 40 + Math.floor(idx / 3) * 160 };
    const status =
      d.counts.verified === d.counts.total && d.counts.total > 0
        ? 'verified'
        : d.counts.running > 0
          ? 'running'
          : d.counts.ready > 0
            ? 'ready'
            : 'queued';
    return {
      id: `domain:${d.id}`,
      type: 'forgeCard',
      position: pos,
      data: {
        kind: 'domain',
        code: d.code,
        badge: `${d.counts.verified}/${d.counts.total}`,
        title: d.name,
        subtitle: d.summary,
        status,
        progressPct: d.progress_pct,
        metaRight: d.milestone_scope,
        domainId: d.id,
      },
    };
  });

  const domainLinks: Array<[string, string, string]> = [
    ['D0', 'D1', '归拢与盘点'],
    ['D0', 'D2', '结构契约'],
    ['D0', 'D4', '8条不变量'],
    ['D1', 'D3', '能力清册'],
    ['D2', 'D3', '会话交接'],
    ['D2', 'D5', '动作审批'],
    ['D4', 'D5', '记忆留痕'],
    ['D3', 'D5', '受限执行'],
  ];

  const valid = new Set(snap.domains.map((d) => d.id));
  const edges: Edge[] = domainLinks
    .filter(([s, t]) => valid.has(s) && valid.has(t))
    .map(([s, t, label]) =>
      makeEdge(`e:dom:${s}->${t}`, `domain:${s}`, `domain:${t}`, 'domain', label, false, false),
    );

  return { nodes, edges };
}
