import type { BlackboardEntry, ConversationMessage, Matter, RunNode } from "@ayinos/ui-shared";

export const demoMatters: Matter[] = [
  { id: "matter-demo-console", title: "工作台交付检查", space_id: "project:cockpit", state: "active" },
  { id: "matter-demo-index", title: "资料库索引复核", space_id: "project:research", state: "pending" },
  { id: "matter-demo-pipeline", title: "预览发布流程", space_id: "project:cockpit", state: "done" },
];

export const demoMessages: ConversationMessage[] = [
  { id: "demo-goal", role: "user", text: "检查工作台的交付状态，汇总验证结果和发布前需要我确认的改动。" },
  { id: "demo-plan", role: "assistant", text: "已拆分两条检查链路：接口契约与界面回归。审批和预览隔离单独核验，结果会汇入交付摘要。" },
  { id: "demo-progress", role: "assistant", text: "接口检查已完成，界面回归进行中。发布步骤将等待人工确认。" },
];

export const demoNodes: RunNode[] = [
  { id: "demo-run", kind: "run", label: "工作台交付检查", state: "running" },
  { id: "demo-contract", kind: "step", label: "接口契约", state: "succeeded", parent_id: "demo-run", run_id: "demo-run" },
  { id: "demo-ui", kind: "step", label: "界面回归", state: "running", parent_id: "demo-run", run_id: "demo-run" },
  { id: "demo-review", kind: "step", label: "发布复核", state: "waiting_gate", depends_on: ["demo-contract", "demo-ui"], run_id: "demo-run" },
];

function entry(id: string, kind: string, summary: string, producer = ""): BlackboardEntry {
  return {
    ref_id: id, matter_id: "matter-demo-console", producer_run_id: producer, kind: kind, space_id: "project:cockpit",
    egress_rank: 0, summary: summary, content_uri: "", content_sha256: "", supersedes_ref: "", source_refs: null,
  };
}

export const demoEntries = [
  entry("demo-ref-01", "human_override", "发布前暂停，由负责人确认隔离策略与回退计划。"),
  entry("demo-ref-02", "human_worktree_delta", "接入已有工作树，保留当前界面调整。"),
  entry("demo-ref-03", "verification", "API 请求体与审批摘要绑定已核对。", "demo-run"),
];
