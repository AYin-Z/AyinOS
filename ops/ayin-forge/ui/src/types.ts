export interface RealCoverage {
  total_files: number;
  code_files: number;
  test_files: number;
  doc_files: number;
}

export interface DomainSummary {
  id: string;
  code: string;
  name: string;
  milestone_scope: string;
  owner_paths: string[];
  summary: string;
  counts: {
    total: number;
    verified: number;
    running: number;
    ready: number;
    blocked: number;
  };
  progress_pct: number;
  real_coverage?: RealCoverage;
}

export interface IntentItem {
  id: string;
  stage_id: string | null;
  relation_kind: 'root' | 'subtask' | 'repair';
  revision: number;
  active_run_id: string | null;
  superseded_by: string | null;
  gate_id: string;
  candidate_sha: string;
  pending_approval: number;
  verification_source: '' | 'legacy' | 'gate';
  scopes: string[];
  domain_id: string;
  milestone: string;
  title: string;
  goal: string;
  acceptance: string[];
  status: string;
  worker_kind: string;
  assigned_model: string;
  worktree_path: string;
  branch_name: string;
  base_commit: string;
  head_commit: string;
  files_touched: string[];
  summary_fact: string;
  depends_on: string[];
  priority?: number;
  parent_intent_id?: string;
  origin?: string;
  retry_count?: number;
  last_error?: string;
  updated_at: string;
}

export interface DigestItem {
  id: string;
  milestone: string;
  title: string;
  summary: string;
  member_intent_ids: string[];
  fact_count: number;
  active: number;
  created_at: string;
}

export interface WorkerRun {
  id: string;
  intent_id: string;
  worker_kind: string;
  model: string;
  status: string;
  exit_code: number | null;
  started_at: string;
  finished_at: string;
  diff_stat: string;
  stdout_tail?: string;
  pid_alive?: boolean;
}

export interface StageItem {
  id: string;
  title: string;
  sort_order: number;
  status: 'verified' | 'active' | 'pending';
  counts: Record<string, number> & { total: number; verified: number };
  member_intent_ids: string[];
}

export interface TypedEdgeItem {
  id: string;
  from: string;
  to: string;
  kind: 'contains' | 'decomposes' | 'repairs' | 'depends' | 'supersedes' | 'blocks' | 'proves';
}

export interface GateReceiptItem {
  id: string;
  intent_id: string;
  intent_revision: number;
  candidate_sha: string;
  target_base_sha: string;
  gate_id: string;
  result: string;
  evidence_ref: string;
  integrated_sha: string;
  created_at: string;
}

export interface FactItem {
  lifecycle: 'active' | 'resolved';
  resolved_at: string | null;
  resolved_by_ref: string | null;
  id: string;
  intent_id: string;
  domain_id: string;
  fact_type: string;
  title: string;
  body: string;
  evidence_ref: string;
  created_at: string;
}

export interface IntentDetail extends IntentItem {
  review_base_sha: string;
  review_tree_sha: string;
  receipts: GateReceiptItem[];
  dependents: string[];
  runs: WorkerRun[];
  facts: FactItem[];
}

export interface AutopilotState {
  status: string;
  mode: string;
  target_milestone: string;
  target_branch: string;
  max_parallel: number;
  max_retries: number;
  pid: number;
  pid_alive?: boolean;
  started_at: string;
  updated_at: string;
  last_event: string;
}

export interface ForgeSnapshot {
  generated_at: string;
  repo: {
    repo: string;
    branch: string;
    head_short: string;
    dirty: boolean;
    recent_commits: Array<{ hash: string; date: string; subject: string }>;
  };
  summary: {
    total_intents: number;
    verified: number;
    running: number;
    ready: number;
    verifying: number;
    blocked: number;
    total_facts: number;
  };
  filters: { domain_id: string; milestone: string };
  domains: DomainSummary[];
  intents: IntentItem[];
  edges: Array<{ from: string; to: string }>;
  digests?: DigestItem[];
  stages: StageItem[];
  typed_edges: TypedEdgeItem[];
  facts: FactItem[];
  active_blockers: FactItem[];
  gate_receipts: GateReceiptItem[];
  graph_revision: number;
  recent_facts: FactItem[];
  recent_runs: WorkerRun[];
  autopilot?: AutopilotState;
  selected_intent_id?: string;
}

export interface SearchHit {
  kind: string;
  ref_id: string;
  intent_id: string;
  domain_id: string;
  title: string;
  excerpt: string;
}

export type CardKind =
  | 'digest'
  | 'stage'
  | 'intent'
  | 'hint'
  | 'proof'
  | 'blocker'
  | 'domain';

export type EdgeSemantic = TypedEdgeItem['kind'] | 'domain';

export interface ForgeNodeData extends Record<string, unknown> {
  kind: CardKind;
  code: string;
  badge?: string;
  priority?: string;
  title: string;
  subtitle?: string;
  status?: string;
  progressPct?: number;
  metaRight?: string;
  dimmed?: boolean;
  collapsible?: boolean;
  expanded?: boolean;
  intentId?: string;
  stageId?: string;
  domainId?: string;
  factId?: string;
  evidenceRef?: string;
  coverageText?: string;
}

export const STATUS_LABELS: Record<string, string> = {
  verified: '已验',
  decomposed: '已拆解',
  superseded: '已替代',
  awaiting_approval: '待审批',
  running: '施工中',
  verifying: '校验中',
  ready: '就绪',
  queued: '待解锁',
  blocked: '阻塞',
  failed: '失败',
  active: '推进中',
  done: '已达成',
  horizon: '后续阶段',
};
