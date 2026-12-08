import {
  ApprovalCard, Badge, Button, Card, EmptyState, ForgeCard, StateBadge, cockpit, previewURL,
} from "@ayinos/ui-shared";
import type { ApprovalItem, PreviewCandidate } from "@ayinos/ui-shared";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity, ChartNoAxesCombined, CircleDollarSign, Columns2, Columns3, GitBranch, ScanLine, Server, ShieldCheck, Timer,
} from "lucide-react";
import { useState } from "react";
import { TraceDrawer } from "./trace";
import { Feedback, QueryState } from "./ui";

function Unavailable({ demo }: { demo: boolean }) {
  return <EmptyState title={demo ? "只读预览" : "正在连接 Cockpit"}>
    {demo ? "登录获授权的会话后可查看实际数据。" : "连接恢复后会显示当前会话的数据。"}
  </EmptyState>;
}

export function Approvals({ connected, demo }: { connected: boolean; demo: boolean }) {
  const client = useQueryClient();
  const [feedback, setFeedback] = useState("");
  const pending = useQuery({
    queryKey: ["approvals"], queryFn: ({ signal }) => cockpit.approvals(signal), enabled: connected,
    refetchInterval: 15_000,
  });
  const digest = useQuery({ queryKey: ["digest"], queryFn: ({ signal }) => cockpit.digest(signal), enabled: connected });
  const decide = useMutation({
    mutationFn: ({ item, decision }: { item: ApprovalItem; decision: "approve" | "reject" }) => cockpit.decide(item, decision),
    onSuccess: async () => {
      setFeedback("审批决定已提交。");
      await client.invalidateQueries({ queryKey: ["approvals"] });
    },
  });
  const rollback = useMutation({
    mutationFn: cockpit.rollback,
    onSuccess: async () => {
      setFeedback("回滚请求已提交。");
      await client.invalidateQueries({ queryKey: ["digest"] });
    },
  });
  if (!connected) return <Card><Unavailable demo={demo} /></Card>;

  const submitting = decide.isPending || rollback.isPending;
  const approvals = pending.isSuccess
    ? (pending.data.approvals ?? []).filter((item) => item.level === 2 || item.level === "L2") : [];
  return (
    <div className="view-stack">
      <Feedback error={decide.error ?? rollback.error} message={feedback} />
      <div className="two-pane">
        <Card>
          <header className="panel-header"><h2><ShieldCheck size={17} /> 待审批</h2><Badge tone="warning">L2</Badge></header>
          <QueryState query={pending} unavailable="审批接口暂不可用">
            {approvals.length ? (
              <div className="panel-body stack">
                {approvals.map((item) => (
                  <ApprovalCard key={item.approval_id} item={item} pending={submitting}
                    onDecide={(decision) => { rollback.reset(); decide.mutate({ item, decision }); }} />
                ))}
              </div>
            ) : <EmptyState title="当前没有待审事项" />}
          </QueryState>
        </Card>
        <div className="stack">
          <Card>
            <header className="panel-header">
              <h2><ChartNoAxesCombined size={17} /> 空间进化日报</h2>
              {digest.isSuccess && <Badge>{digest.data.date}</Badge>}
            </header>
            <QueryState query={digest} unavailable="进化日报暂不可用">
              {digest.data?.spaces?.length ? (
                <div className="panel-body stack">
                  {digest.data.spaces.map((space) => (
                    <Card className="detail-card" key={space.space_id}>
                      <h3>{space.space_id}</h3>
                      <p className="muted">{space.summary}</p>
                      {space.contracts?.map((contract) => (
                        <div className="contract" key={contract.id}>
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <strong>{contract.title}</strong><StateBadge state={contract.state} />
                          </div>
                          <p>{contract.summary}</p>
                          {contract.rollback_rev && contract.state !== "rolled_back" && (
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <code className="mono muted">{contract.rollback_rev}</code>
                              <Button variant="danger" disabled={submitting}
                                onClick={() => { decide.reset(); rollback.mutate(contract.id); }}>回滚</Button>
                            </div>
                          )}
                        </div>
                      ))}
                    </Card>
                  ))}
                </div>
              ) : <EmptyState title="暂无空间进化记录" />}
            </QueryState>
          </Card>
          {digest.isSuccess && digest.data.forge_board?.length
            ? digest.data.forge_board.map((candidate) => <ForgeCard clearedLink key={candidate.approval_url} candidate={candidate} />)
            : <ForgeCard />}
        </div>
      </div>
    </div>
  );
}

export function Previews({ connected, demo }: { connected: boolean; demo: boolean }) {
  const [columns, setColumns] = useState<2 | 3>(2);
  const [slots, setSlots] = useState<string[]>([]);
  const [feedback, setFeedback] = useState("");
  const client = useQueryClient();
  const previews = useQuery({
    queryKey: ["previews"], queryFn: ({ signal }) => cockpit.previews(signal), enabled: connected,
  });
  const decision = useMutation({
    mutationFn: ({ run, action }: { run: string; action: "adopt" | "discard" }) => cockpit.decidePreview(run, action),
    onSuccess: async (_, { action }) => {
      setFeedback(action === "adopt" ? "采纳决定已提交。" : "舍弃决定已提交。");
      await client.invalidateQueries({ queryKey: ["previews"] });
    },
  });
  const candidates = previews.isSuccess ? previews.data.candidates ?? [] : [];
  const reserved = new Set(slots.filter(Boolean));
  const available = candidates.filter((item) => !reserved.has(item.run_id));
  const picks = Array.from({ length: columns }, (_, index) => slots[index] ?? available.shift()?.run_id ?? "");

  return (
    <div className="view-stack">
      <div className="view-toolbar">
        <div role="group" aria-label="对比列数" className="flex gap-2">
          <Button variant={columns === 2 ? "primary" : "secondary"} aria-pressed={columns === 2} onClick={() => setColumns(2)}>
            <Columns2 size={16} /> 2 列</Button>
          <Button variant={columns === 3 ? "primary" : "secondary"} aria-pressed={columns === 3} onClick={() => setColumns(3)}>
            <Columns3 size={16} /> 3 列</Button>
        </div>
        <Feedback error={decision.error} message={feedback} />
      </div>
      {connected ? (
        <QueryState query={previews} unavailable="预览候选接口暂不可用">
          {!candidates.length && <p className="subtle-note">暂无可对比的候选预览。</p>}
        </QueryState>
      ) : <Card><Unavailable demo={demo} /></Card>}
      <div className={`preview-grid preview-grid-${columns}`}>
        {picks.map((run, index) => (
          <PreviewSlot key={index} current={candidates.find((item) => item.run_id === run)} canSelect={connected && candidates.length > 0}
            candidates={candidates.filter((item) => item.run_id === run || !picks.includes(item.run_id))}
            position={index + 1} pending={decision.isPending}
            onSelect={(selected) => setSlots(picks.map((item, slot) => slot === index ? selected : item))}
            onDecide={(action) => decision.mutate({ run, action })} />
        ))}
      </div>
    </div>
  );
}

function PreviewSlot({ current, candidates, position, pending, canSelect, onSelect, onDecide }: {
  current?: PreviewCandidate; candidates: PreviewCandidate[]; position: number; pending: boolean; canSelect: boolean;
  onSelect: (run: string) => void; onDecide: (action: "adopt" | "discard") => void;
}) {
  const href = current && previewURL(current);
  const settled = current?.state === "adopted" || current?.state === "discarded";
  return (
    <Card className="preview-slot">
      <header className="panel-header">
        <select aria-label={`候选 ${position}`} value={current?.run_id ?? ""} disabled={!canSelect}
          onChange={(event) => onSelect(event.target.value)}>
          <option value="">选择候选</option>
          {candidates.map((item) => <option key={item.run_id} value={item.run_id}>{item.title || item.run_id}</option>)}
        </select>
        {current && <StateBadge state={current.state} />}
      </header>
      <div className="preview-frame">
        {href ? (
          <iframe key={href} title={current?.title || `候选 ${position}`} src={href}
            sandbox="allow-scripts allow-same-origin" referrerPolicy="no-referrer" />
        ) : <EmptyState title={current ? "候选的隔离地址不可用" : "未选择候选"}>
          {current ? "预览需要匹配候选的独立 HTTPS 源。" : "选择 Run 后可在此查看预览。"}
        </EmptyState>}
      </div>
      <footer className="decision-bar">
        <Button variant="primary" disabled={!href || pending || settled} onClick={() => onDecide("adopt")}>采纳</Button>
        <Button variant="danger" disabled={!href || pending || settled} onClick={() => onDecide("discard")}>舍弃</Button>
      </footer>
    </Card>
  );
}

const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });
const usd = new Intl.NumberFormat("en", { style: "currency", currency: "USD", maximumFractionDigits: 6 });
const bytes = (value: number) => value >= 2 ** 30
  ? `${number.format(value / 2 ** 30)} GiB` : `${number.format(value / 2 ** 20)} MiB`;

function Gauge({ label, value, limit, format }: { label: string; value: number; limit: number; format: (v: number) => string }) {
  if (!Number.isFinite(value) || !Number.isFinite(limit)) return null;
  return (
    <div className="gauge">
      <div className="flex flex-wrap justify-between gap-2">
        <strong>{label}</strong><span className="mono muted">{format(value)} / {limit > 0 ? format(limit) : "—"}</span>
      </div>
      {limit > 0 && <meter min={0} max={limit} value={Math.max(0, Math.min(value, limit))} aria-label={label} />}
    </div>
  );
}

export function Health({ connected, demo }: { connected: boolean; demo: boolean }) {
  const [trace, setTrace] = useState("");
  const lens = useQuery({
    queryKey: ["lens"], queryFn: ({ signal }) => cockpit.lens(signal), enabled: connected, refetchInterval: 20_000,
  });
  const assets = useQuery({
    queryKey: ["assets"], queryFn: ({ signal }) => cockpit.assets(signal), enabled: connected, refetchInterval: 20_000,
  });
  if (!connected) return <Card><Unavailable demo={demo} /></Card>;
  const summary = lens.isSuccess ? lens.data : undefined;
  const { budget, resources } = summary ?? {};

  return (
    <div className="view-stack">
      <Card>
        <header className="panel-header"><h2><Activity size={17} /> Lens 指标</h2></header>
        <QueryState query={lens} unavailable="Lens 指标暂不可用">
          <div className="panel-body metrics">
            <Card className="detail-card"><h3><Timer size={16} /> SLO 通过率</h3>
              {summary?.slo?.length ? summary.slo.map((item) => (
                <Gauge key={item.name} label={item.name} value={item.pass_rate} limit={1} format={(v) => `${number.format(v * 100)}%`} />
              )) : <p className="muted">暂无指标</p>}
            </Card>
            <Card className="detail-card"><h3><CircleDollarSign size={16} /> Token / 费用</h3>
              {budget ? <>
                <Gauge label="Tokens" value={budget.tokens_used} limit={budget.tokens_limit} format={number.format} />
                <Gauge label="费用" value={budget.cost_microusd} limit={budget.limit_microusd} format={(v) => usd.format(v / 1e6)} />
              </> : <p className="muted">暂无预算</p>}
            </Card>
            <Card className="detail-card"><h3><GitBranch size={16} /> Bandit 路由与熔断</h3>
              {summary?.bandit?.map((route) => <Gauge key={route.route} label={route.route} value={route.weight} limit={1}
                format={(v) => number.format(v)} />)}
              {summary?.circuit_breakers?.map((item) => <div className="metric-row" key={item.name}>{item.name} <StateBadge state={item.state} /></div>)}
              {!summary?.bandit?.length && !summary?.circuit_breakers?.length && <p className="muted">暂无路由状态</p>}
            </Card>
            <Card className="detail-card"><h3><Server size={16} /> 宿主机资源</h3>
              {resources ? <>
                <Gauge label="RSS" value={resources.rss_bytes} limit={resources.rss_limit_bytes} format={bytes} />
                <Gauge label="磁盘" value={resources.disk_used_bytes} limit={resources.disk_total_bytes} format={bytes} />
              </> : <p className="muted">暂无资源指标</p>}
            </Card>
          </div>
        </QueryState>
      </Card>
      <div className="two-pane">
        <Card>
          <header className="panel-header"><h2><Server size={17} /> AyinLink 节点</h2></header>
          <QueryState query={assets} unavailable="节点状态暂不可用">
            {assets.data?.nodes?.length ? <ul className="event-list panel-body">
              {assets.data.nodes.map((node) => (
                <li key={node.id} className="metric-row">
                  <div><strong>{node.name || node.id}</strong>
                    {node.last_seen_at && <time className="mono muted" dateTime={node.last_seen_at}>{node.last_seen_at}</time>}</div>
                  <StateBadge state={node.state} />
                </li>
              ))}
            </ul> : <EmptyState title="暂无资产节点" />}
          </QueryState>
        </Card>
        <Card>
          <header className="panel-header"><h2><ScanLine size={17} /> 检查 Run</h2></header>
          <form className="form run-picker panel-body" onSubmit={(event) => {
            event.preventDefault();
            setTrace(String(new FormData(event.currentTarget).get("run")).trim());
          }}>
            <label>Run ID<input name="run" list="lens-runs" required maxLength={300} /></label>
            <datalist id="lens-runs">{summary?.runs?.map(({ id }) => <option key={id} value={id} />)}</datalist>
            <Button type="submit">查看 Trace</Button>
          </form>
        </Card>
      </div>
      {trace && <TraceDrawer key={trace} run={trace} onClose={() => setTrace("")} />}
    </div>
  );
}
