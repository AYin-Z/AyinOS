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
}

export interface IntentItem {
  id: string;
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
  updated_at: string;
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

export interface FactItem {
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
  dependents: string[];
  runs: WorkerRun[];
  facts: FactItem[];
}

export interface AutopilotState {
  status: string;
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
  domains: DomainSummary[];
  intents: IntentItem[];
  edges: Array<{ from: string; to: string }>;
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

export type CardKind = 'root' | 'milestone' | 'intent' | 'fact' | 'proof' | 'blocker' | 'domain';

export interface ForgeNodeData extends Record<string, unknown> {
  kind: CardKind;
  code: string;
  badge?: string;
  title: string;
  subtitle?: string;
  status?: string;
  progressPct?: number;
  metaRight?: string;
  dimmed?: boolean;
  intentId?: string;
  domainId?: string;
  factId?: string;
  evidenceRef?: string;
}

export const STATUS_LABELS: Record<string, string> = {
  verified: '已验收',
  running: '施工中',
  verifying: '待验收',
  ready: '就绪',
  queued: '排队',
  blocked: '阻塞',
  failed: '失败',
  active: '推进中',
  done: '已达成',
};

export const MILESTONE_TITLES: Record<string, string> = {
  M0: '施工插件与带外操作面原型',
  M1: '散落资产归拢与行为基线',
  M2: '冻结 4 组最小跨域结构契约',
  M3: '打通断电可恢复业务核心闭环',
  M4: '独立上下文统一安全与容灾加固',
  M5: '终审审计与人类交付包',
};
