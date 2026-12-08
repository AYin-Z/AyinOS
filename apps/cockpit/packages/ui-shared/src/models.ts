// The current /matters projection is an array of IDs. The tree can enrich it.
export interface Matter {
  id: string;
  title?: string;
  space_id?: string;
  state?: string;
}

export interface EnvoyProfile {
  persona: {
    id: string;
    display_name: string;
    role_prompt: string;
    default_model_route: string;
    preferred_skills: string[] | null;
    response_style: string;
  };
  iam_projection: {
    surface_cap: string;
    default_spaces: string[] | null;
    max_egress_rank: number | null;
    allowed_mcp_tools: string[] | null;
  };
  skipped_skills?: { id: string; reason: string }[];
}

// Axis clears blackboard summaries and content references independently.
export interface BlackboardEntry {
  ref_id: string;
  matter_id: string;
  producer_run_id?: string;
  kind: string;
  space_id: string;
  egress_rank: number;
  summary: string;
  content_uri?: string;
  content_sha256?: string;
  supersedes_ref?: string;
  source_refs?: string[] | null;
}

export interface RunNode {
  id: string;
  kind: "run" | "step";
  label?: string;
  state?: string;
  parent_id?: string;
  run_id?: string;
  depends_on?: string[];
  writer_epoch?: number;
  lease_id?: string;
}

export interface ConversationMessage {
  id: string;
  role: "assistant" | "user" | "system";
  text: string;
}

export interface MatterTree {
  matter?: Matter;
  nodes?: RunNode[] | null;
  messages?: ConversationMessage[] | null;
}

export interface SingleAgentPlan {
  adapter_kind?: "in_process" | "subprocess";
  model?: string;
  dest_clearance?: number;
  soft_prompt_turns?: number;
  read_only?: boolean;
  require_gate?: boolean;
}

export interface StartRunRequest {
  target_envoy?: string;
  run_id?: string;
  matter_id?: string;
  space_id?: string;
  title?: string;
  strategy: "single_agent" | "supervisor_dag";
  egress_rank?: number;
  plan: {
    goal: string;
    single?: SingleAgentPlan;
    dag?: {
      nodes: {
        id: string;
        goal?: string;
        depends_on?: string[];
        worker?: SingleAgentPlan;
      }[];
      join_mode?: "all" | "quorum" | "race";
      quorum?: number;
    };
  };
}

export interface AdoptWorktreeRequest extends StartRunRequest {
  repo_path: string;
  target_envoy: string;
}

export interface StartRunReceipt {
  run_id: string;
  matter_id: string;
  writer_epoch: number;
  children: string[];
  dispatch_error?: string;
}

export interface TakeoverRequest {
  expected_writer_epoch: number;
  lease_id?: string;
  summary: string;
}

export interface TakeoverReceipt {
  writer_epoch: number;
  ref_id: string;
  dirty_files?: { path: string; git_status: string; sha256?: string }[] | null;
  context_pack?: string;
}

export type WSTicketRequest = { matter_id: string; run_id: string } & (
  | { endpoint: "stream"; purpose: "events" }
  | { endpoint: "pty"; purpose: "pty.read" | "pty.write" }
);

export interface StreamEvent {
  state?: string;
  id?: string;
  type: string;
  matter_id?: string;
  run_id?: string;
  step_id?: string;
  delta?: string;
  message_id?: string;
}

// RFC-0005 extensions awaiting server projections.
export interface ApprovalItem {
  approval_id: string;
  action_digest: string;
  title?: string;
  level: 2 | "L2";
  target_host: string;
  target_path: string;
  rollback_plan: string;
  expires_at?: string;
}

export interface ForgeCandidate {
  cleared_summary: string;
  candidate_sha?: string;
  approval_url: string;
}

export interface EvolutionContract {
  id: string;
  title: string;
  summary: string;
  state: string;
  rollback_rev?: string;
}

export interface EvolutionDigest {
  date: string;
  spaces: { space_id: string; summary: string; contracts: EvolutionContract[] }[];
  forge_board?: ForgeCandidate[] | null;
}

export interface LensSummary {
  slo?: { name: string; pass_rate: number }[];
  budget?: { tokens_used: number; tokens_limit: number; cost_microusd: number; limit_microusd: number };
  bandit?: { route: string; weight: number }[];
  circuit_breakers?: { name: string; state: string }[];
  resources?: { rss_bytes: number; rss_limit_bytes: number; disk_used_bytes: number; disk_total_bytes: number };
  runs?: { id: string; state?: string }[];
}

export interface AssetNode {
  id: string;
  name?: string;
  state: string;
  last_seen_at?: string;
}

export interface PreviewCandidate {
  run_id: string;
  preview_id?: string;
  title?: string;
  navigation_url: string;
  state: string;
}

export interface RunTrace {
  events?: { id: string; type: string; at?: string; summary: string; provenance_id?: string }[];
}

export interface Provenance {
  id: string;
  summary?: string;
  source_refs?: string[];
  supersedes_ref?: string;
}
