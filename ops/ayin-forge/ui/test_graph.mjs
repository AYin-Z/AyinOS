import assert from 'node:assert/strict';
import { build } from 'esbuild';

const { outputFiles: [bundle] } = await build({
  entryPoints: [new URL('./src/graphBuilder.ts', import.meta.url).pathname],
  platform: 'node',
  format: 'esm',
  bundle: true,
  write: false,
});
const { buildExplorationGraph } = await import(`data:text/javascript;base64,${Buffer.from(bundle.contents).toString('base64')}`);

const intent = (id, stage_id, status, domain_id = 'D0', relation_kind = 'root', extra = {}) => ({
  id, stage_id, status, domain_id, relation_kind, milestone: stage_id, title: id,
  acceptance: [], scopes: [], worker_kind: 'codex', ...extra,
});
const intents = [
  intent('done', 'M0', 'verified'),
  intent('parent', 'M1', 'queued'),
  intent('a', 'M1', 'queued', 'D0', 'subtask', { parent_intent_id: 'parent' }),
  intent('b', 'M1', 'queued', 'D1', 'subtask', { parent_intent_id: 'parent' }),
  intent('old', 'M1', 'superseded', 'D1', 'subtask', { superseded_by: 'a', parent_intent_id: 'parent' }),
  intent('active', 'M2', 'decomposed', 'D1'),
  intent('repair', 'M2', 'awaiting_approval', 'D0', 'repair', { parent_intent_id: 'active' }),
];
const stage = (id, sort_order, status) => {
  const members = intents.filter((item) => item.stage_id === id);
  return {
    id, sort_order, status, title: id,
    counts: { total: members.length, verified: members.filter((item) => item.status === 'verified').length },
    member_intent_ids: members.map((item) => item.id),
  };
};
const fact = (id, intent_id, fact_type, lifecycle, created_at = '2026-12-07T00:00:00Z') => ({
  id, intent_id, fact_type, lifecycle, title: id, body: '', created_at, evidence_ref: '',
  resolved_at: lifecycle === 'resolved' ? created_at : null,
  resolved_by_ref: lifecycle === 'resolved' ? 'receipt:fix' : null,
});
const edge = (kind, from, to) => ({ id: JSON.stringify([kind, from, to]), kind, from, to });

const snap = {
  stages: [stage('M3', 3, 'pending'), stage('M1', 1, 'pending'), stage('M0', 0, 'verified'), stage('M2', 2, 'active')],
  intents,
  active_blockers: [fact('live', 'repair', 'blocker', 'active')],
  facts: [
    fact('proof', 'active', 'test_proof', 'active', '2026-12-07T01:00:00Z'),
    fact('resolved', 'repair', 'blocker', 'resolved'),
    fact('hint', 'active', 'hint', 'active'),
    fact('old-proof', 'active', 'test_proof', 'active'),
  ],
  gate_receipts: [{
    id: 'receipt', intent_id: 'done', gate_id: 'repo_checks',
    result: 'passed', integrated_sha: '1bcd', created_at: '2026-12-07T01:00:00Z',
  }],
  typed_edges: [
    ...intents.map((item) => edge('contains', item.stage_id, item.id)),
    edge('depends', 'done', 'a'),
    edge('depends', 'done', 'b'),
    edge('depends', 'a', 'active'),
    edge('decomposes', 'parent', 'a'),
    edge('decomposes', 'parent', 'b'),
    edge('supersedes', 'a', 'old'),
    edge('repairs', 'repair', 'active'),
    edge('blocks', 'live', 'repair'),
    edge('proves', 'receipt', 'done'),
    edge('proves', 'proof', 'active'),
    edge('proves', 'old-proof', 'active'),
  ],
};

const graph = (focusMode, filterDomain = null, expandedStages = new Set()) => buildExplorationGraph(snap, {
  focusMode, filterDomain, expandedStages, prevPositions: new Map(), preserveDrag: false,
});
const relations = (result, kind) => result.edges.filter((item) => item.data.kind === kind);
const endpoints = (edges) => edges.map(({ source, target }) => [source, target]);

const full = graph(false);
assert.deepEqual(endpoints(relations(full, 'depends')), [
  ['intent:done', 'intent:a'], ['intent:done', 'intent:b'], ['intent:a', 'intent:active'],
]);
assert.equal(relations(full, 'contains').length, intents.length);
assert.deepEqual(endpoints(relations(full, 'decomposes')), [
  ['intent:parent', 'intent:a'], ['intent:parent', 'intent:b'],
]);
assert.deepEqual(endpoints(relations(full, 'repairs')), [['intent:repair', 'intent:active']]);
assert.deepEqual(endpoints(relations(full, 'supersedes')), [['intent:a', 'intent:old']]);
assert.deepEqual(endpoints(relations(full, 'proves')), [['evidence:receipt', 'intent:done'], ['evidence:proof', 'intent:active']]);
assert.deepEqual(endpoints(relations(full, 'blocks')), [['evidence:live', 'intent:repair'], ['evidence:hint', 'intent:active']]);

const focused = graph(true);
const dependencies = relations(focused, 'depends');
assert.deepEqual(endpoints(dependencies), [['stage:M0', 'stage:M1'], ['stage:M1', 'intent:active']]);
assert.deepEqual(dependencies.map(({ data }) => [data.label, data.count]), [['阶段推进', 2], ['依赖', 1]]);
assert.equal(focused.nodes.some((node) => node.id === 'intent:a'), false);

const opened = graph(true, null, new Set(['M1']));
assert.deepEqual(endpoints(relations(opened, 'depends')), [
  ['stage:M0', 'intent:a'], ['stage:M0', 'intent:b'], ['intent:a', 'intent:active'],
]);
assert.equal(relations(opened, 'depends').every((item) => item.data.count === 1), true);

const highlighted = graph(true, 'D0');
const highlightedFull = graph(false, 'D0');
assert.equal(highlightedFull.nodes.length - highlighted.nodes.length, 6);
assert.deepEqual(graph(true, 'D0').nodes.map(({ id }) => id), highlighted.nodes.map(({ id }) => id));
assert.equal(highlightedFull.nodes.find(({ id }) => id === 'intent:b').data.dimmed, true);
assert.equal(highlightedFull.nodes.find(({ id }) => id === 'intent:a').data.dimmed, false);

for (const result of [full, focused, opened, highlighted, highlightedFull]) {
  const ids = new Set(result.nodes.map(({ id }) => id));
  assert(ids.has('evidence:live'), 'the complete active_blockers feed reaches the canvas');
  assert(!ids.has('evidence:resolved'), 'resolved blockers stay off the canvas');
  assert(result.edges.every(({ source, target }) => ids.has(source) && ids.has(target)));
  const stageNodes = result.nodes.filter(({ data }) => data.stageId);
  assert.deepEqual(stageNodes.map(({ id }) => id), ['stage:M0', 'stage:M1', 'stage:M2', 'stage:M3']);
  assert.equal(stageNodes.at(-1).data.subtitle, '空阶段 · 0 意图');
}

console.log('Graph semantics passed');
