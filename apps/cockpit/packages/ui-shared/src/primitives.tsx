import { ArrowUpRight, CircleHelp, GitCommitHorizontal, ShieldCheck, X } from "lucide-react";
import { useEffect, useId, useRef } from "react";
import type { ButtonHTMLAttributes, HTMLAttributes, ReactNode } from "react";
import { forgeURL } from "./api";
import type { ApprovalItem, BlackboardEntry, ForgeCandidate } from "./models";

type Tone = "neutral" | "success" | "warning" | "danger" | "accent";

export function Button({
  variant = "secondary", className = "", type = "button", ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: "primary" | "secondary" | "ghost" | "danger" }) {
  return <button type={type} className={`button button-${variant} ${className}`} {...props} />;
}

export function Badge({ tone = "neutral", dot, children }: { tone?: Tone; dot?: boolean; children: ReactNode }) {
  return <span className={`badge badge-${tone}`}>{dot && <i aria-hidden="true" />}{children}</span>;
}

const states: Record<string, [string, Tone]> = {
  running: ["运行中", "accent"], active: ["活跃", "accent"], online: ["在线", "success"],
  pending: ["待处理", "warning"], waiting_gate: ["等待审批", "warning"], open: ["开放", "success"],
  queued: ["排队中", "neutral"], failed: ["失败", "danger"], offline: ["离线", "danger"],
  canceled: ["已取消", "neutral"], succeeded: ["已完成", "success"], done: ["已完成", "success"],
  closed: ["闭合", "success"], half_open: ["半开", "warning"], tripped: ["已熔断", "danger"],
};

export function StateBadge({ state }: { state?: string }) {
  const [label, tone]: [string, Tone] = state && Object.hasOwn(states, state) ? states[state] : [state || "状态未知", "neutral"];
  return <Badge tone={tone} dot>{label}</Badge>;
}

export function Card({ className = "", ...props }: HTMLAttributes<HTMLElement>) {
  return <section className={`card ${className}`} {...props} />;
}

export function EmptyState({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty-state">
      <CircleHelp size={19} aria-hidden="true" />
      <strong>{title}</strong>
      {children && <p>{children}</p>}
    </div>
  );
}

export function Drawer({
  title, onClose, children, modal = false,
}: { title: string; onClose: () => void; children: ReactNode; modal?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null);
  const label = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    dialog.showModal();
    return () => { dialog.close(); };
  }, []);
  return (
    <dialog
      ref={ref}
      className={modal ? "overlay-modal" : "overlay-drawer"}
      aria-labelledby={label}
      onCancel={(event) => { event.preventDefault(); onClose(); }}
      onClick={(event) => { if (event.target === event.currentTarget) onClose(); }}
    >
      <div className="overlay-inner">
        <header className="panel-header">
          <h2 id={label}>{title}</h2>
          <Button className="icon-button" variant="ghost" aria-label="关闭" onClick={onClose}><X size={18} /></Button>
        </header>
        <div className="overlay-content">{children}</div>
      </div>
    </dialog>
  );
}

export function BlackboardFeed({ entries }: { entries: readonly BlackboardEntry[] }) {
  if (!entries.length) return <EmptyState title="暂无黑板条目">参谋摘要和人工变更会显示在这里。</EmptyState>;
  return (
    <ol className="blackboard" aria-label="黑板条目">
      {entries.map((entry) => {
        const human = entry.kind === "human_override" || entry.kind === "human_worktree_delta";
        return (
          <li key={entry.ref_id} className={human ? "blackboard-human" : ""}>
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={human ? "warning" : "neutral"}>
                {human ? `Tier-1 · ${entry.kind === "human_override" ? "人工接管" : "工作树变更"}` : entry.kind}
              </Badge>
              <span className="mono muted">{entry.ref_id}</span>
            </div>
            <p className="whitespace-pre-wrap">{entry.summary}</p>
            {entry.producer_run_id && <span className="mono muted">{entry.producer_run_id}</span>}
            {entry.supersedes_ref && <small className="muted">替代 {entry.supersedes_ref}</small>}
          </li>
        );
      })}
    </ol>
  );
}

export function ApprovalCard({
  item, pending, onDecide,
}: { item: ApprovalItem; pending: boolean; onDecide: (decision: "approve" | "reject") => void }) {
  const expiresAt = item.expires_at ? Date.parse(item.expires_at) : undefined;
  const expired = expiresAt !== undefined && expiresAt <= Date.now();
  const disabled = pending || expired || !item.action_digest || !item.approval_id
    || (item.level !== 2 && item.level !== "L2");
  return (
    <Card className="detail-card">
      <div className="flex items-center justify-between gap-3">
        <h3>{item.title || "外部动作"}</h3><Badge tone="warning">{expired ? "已过期" : "L2 · 待审批"}</Badge>
      </div>
      <dl className="metadata">
        <dt>审批编号</dt><dd className="mono">{item.approval_id}</dd>
        <dt>动作摘要</dt><dd className="mono">{item.action_digest}</dd>
        <dt>目标</dt><dd>{item.target_host} {item.target_path}</dd>
        <dt>回退计划</dt><dd>{item.rollback_plan}</dd>
        {item.expires_at && <><dt>过期时间</dt><dd><time dateTime={item.expires_at}>{item.expires_at}</time></dd></>}
      </dl>
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" disabled={disabled} onClick={() => onDecide("approve")}>批准</Button>
        <Button variant="danger" disabled={disabled} onClick={() => onDecide("reject")}>驳回</Button>
      </div>
    </Card>
  );
}

export function ForgeCard({
  candidate, onOpen, clearedLink = false,
}: { candidate?: ForgeCandidate; clearedLink?: boolean; onOpen?: (url: string) => void }) {
  const href = candidate && (clearedLink || /^[a-f0-9]{40}$/i.test(candidate.candidate_sha ?? "")) ? forgeURL(candidate.approval_url) : undefined;
  return (
    <Card className="detail-card forge-card">
      <div className="flex items-center gap-3">
        <ShieldCheck size={19} aria-hidden="true" className="text-primary" />
        <h3>Forge Board</h3>
        <Badge>Ring-0 · 只读</Badge>
      </div>
      {candidate ? (
        <>
          <p>{candidate.cleared_summary}</p>
          {candidate.candidate_sha && <p className="flex items-center gap-2 muted"><GitCommitHorizontal size={16} aria-hidden="true" />
            <code>{candidate.candidate_sha}</code>
          </p>}
          {href && (onOpen
            ? <Button className="w-fit" onClick={() => onOpen(href)}>打开 Forge <ArrowUpRight size={15} /></Button>
            : <a className="button button-secondary w-fit" href={href} target="_blank" rel="noopener noreferrer">
              打开 Forge <ArrowUpRight size={15} />
            </a>)}
        </>
      ) : <p className="muted">暂无可显示的已清关候选。</p>}
    </Card>
  );
}
