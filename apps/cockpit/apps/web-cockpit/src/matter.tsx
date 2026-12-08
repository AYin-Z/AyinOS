import {
  Badge, BlackboardFeed, Button, Card, EmptyState, StateBadge, cockpit, errorText,
} from "@ayinos/ui-shared";
import type {
  ConversationMessage, EnvoyProfile, Matter, RunNode, StartRunReceipt, TakeoverReceipt,
} from "@ayinos/ui-shared";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Bot, ChevronRight, CircleDot, ClipboardList, FolderGit2, GitBranch, Hand, List, MessageSquare,
  Plus, ScanLine, TerminalSquare, Workflow,
} from "lucide-react";
import { Suspense, lazy, useMemo, useState } from "react";
import { Launcher, singleAgentRun } from "./launcher";
import { useRunStream } from "./live";
import { RunControl } from "./run-control";
import { TraceDrawer } from "./trace";
import { Feedback, QueryState } from "./ui";
import { demoEntries, demoMatters, demoMessages, demoNodes } from "./demo";

const Conversation = lazy(() => import("./conversation"));
const DagMiniGraph = lazy(async () => ({ default: (await import("@ayinos/ui-shared/dag")).DagMiniGraph }));

type RunRecord = { matter: string; node: RunNode; message?: ConversationMessage };
type Side = "blackboard" | "control" | "terminal";

export function MatterDeck({ matters, demo, connected }: { matters: Matter[]; demo: boolean; connected: boolean }) {
  const [chosen, setChosen] = useState("");
  const [selectedEnvoy, setSelectedEnvoy] = useState("");
  const [launch, setLaunch] = useState<"run" | "adopt">();
  const [records, setRecords] = useState<RunRecord[]>([]);
  const [notification, setNotification] = useState("");
  const client = useQueryClient();
  const catalog = useQuery({
    queryKey: ["envoys"], queryFn: ({ signal }) => cockpit.envoys(signal), enabled: connected,
  });
  const envoys = catalog.isSuccess ? catalog.data.envoys ?? [] : [];
  const envoy = envoys.find(({ persona }) => persona.id === selectedEnvoy);
  const items = demo ? demoMatters : matters;
  const matter = items.find(({ id }) => id === chosen) ?? items[0];

  function started(result: StartRunReceipt, goal: string) {
    setRecords((previous) => [...previous, {
      matter: result.matter_id,
      node: { id: result.run_id, kind: "run", writer_epoch: result.writer_epoch },
      message: { id: `goal-${result.run_id}`, text: goal, role: "user" },
    }, ...result.children.map((id): RunRecord => ({
      matter: result.matter_id, node: { id, kind: "run", parent_id: result.run_id },
    }))]);
    setChosen(result.matter_id);
    setNotification(`Run 已创建 ${result.run_id}${result.dispatch_error ? "。离线派发失败，可按此编号核对。" : ""}`);
    void client.invalidateQueries({ queryKey: ["matters"] });
    void client.invalidateQueries({ queryKey: ["tree", result.matter_id] });
    void client.invalidateQueries({ queryKey: ["blackboard", result.matter_id] });
  }

  function updated(matterId: string, runId: string, operation: "attach" | "handoff" | "cancel", receipt?: TakeoverReceipt) {
    setRecords((previous) => {
      const old = previous.find((record) => record.matter === matterId && record.node.id === runId);
      const node: RunNode = { ...(old?.node ?? { id: runId, kind: "run" }) };
      if (receipt) node.writer_epoch = receipt.writer_epoch;
      if (operation === "cancel") node.state = "canceled";
      return [...previous.filter((record) => record !== old), { matter: matterId, node, message: old?.message }];
    });
    void client.invalidateQueries({ queryKey: ["tree", matterId] });
    void client.invalidateQueries({ queryKey: ["blackboard", matterId] });
  }

  return (
    <>
      {connected && <Feedback message={notification} />}
      <div className="deck">
        <Card className="matter-list">
          <header className="panel-header">
            <h2><List size={17} /> 事项列表</h2>
            <Badge>{items.length}</Badge>
          </header>
          {items.length ? (
            <ul className="matter-items">
              {items.map((item) => (
                <li key={item.id}>
                  <button type="button" className={`matter-item ${matter?.id === item.id ? "matter-selected" : ""}`}
                    aria-current={matter?.id === item.id ? "true" : undefined} onClick={() => setChosen(item.id)}>
                    <CircleDot size={15} aria-hidden="true" />
                    <span><strong>{item.title || item.id}</strong>{item.space_id && <small>{item.space_id}</small>}</span>
                    <ChevronRight size={14} aria-hidden="true" />
                  </button>
                </li>
              ))}
            </ul>
          ) : <EmptyState title={connected ? "暂无可见事项" : "尚未连接 Cockpit"} />}
          <div className="sidebar-controls">
            <label className="form-label" htmlFor="envoy"><Bot size={16} /> Envoy 参谋</label>
            <select id="envoy" value={envoy?.persona.id ?? ""} onChange={(event) => setSelectedEnvoy(event.target.value)}
              disabled={!connected || !envoys.length}>
              <option value="">{demo ? "示例参谋" : "默认路由"}</option>
              {envoys.map(({ persona }) => <option key={persona.id} value={persona.id}>{persona.display_name}</option>)}
            </select>
            {envoy && <p className="mono muted">{envoy.persona.default_model_route || "默认模型路由"}</p>}
            {connected && catalog.error && <p className="muted text-xs">{errorText(catalog.error)}</p>}
            <Button variant="primary" disabled={!connected} onClick={() => setLaunch("run")}><Plus size={16} /> 新建 Run</Button>
            <Button disabled={!connected || !envoys.length} onClick={() => setLaunch("adopt")}><FolderGit2 size={16} /> 纳入工作树</Button>
          </div>
        </Card>

        {matter ? (
          <MatterWorkspace key={matter.id} matter={matter} demo={demo} envoy={envoy}
            records={demo ? [] : records.filter((record) => record.matter === matter.id)}
            onStarted={started} onRunChange={updated} />
        ) : (
          <Card className="deck-empty"><EmptyState title="选择一个事项">已授权的事项会显示于左侧。</EmptyState></Card>
        )}
      </div>
      {launch && connected && (
        <Launcher mode={launch} matter={matter?.id} envoy={envoy} envoys={envoys}
          onClose={() => setLaunch(undefined)} onStarted={started} />
      )}
    </>
  );
}

function MatterWorkspace({ matter, demo, envoy, records, onStarted, onRunChange }: {
  matter: Matter; demo: boolean; envoy?: EnvoyProfile; records: RunRecord[];
  onStarted: (result: StartRunReceipt, goal: string) => void;
  onRunChange: (matter: string, run: string, operation: "attach" | "handoff" | "cancel", receipt?: TakeoverReceipt) => void;
}) {
  const id = matter.id;
  const [tab, setTab] = useState<Side>("blackboard");
  const [selected, setSelected] = useState("");
  const [manualRun, setManualRun] = useState("");
  const [trace, setTrace] = useState("");
  const tree = useQuery({
    queryKey: ["tree", id], queryFn: ({ signal }) => cockpit.tree(id, signal), enabled: !demo,
    refetchInterval: 10_000,
  });
  const blackboard = useQuery({
    queryKey: ["blackboard", id], queryFn: ({ signal }) => cockpit.blackboard(id, signal), enabled: !demo,
    refetchInterval: 10_000,
  });
  const launch = useMutation({
    mutationFn: (goal: string) => cockpit.startRun({ ...singleAgentRun(goal), target_envoy: envoy?.persona.id, matter_id: id }),
    onSuccess: (receipt, goal) => { onStarted(receipt, goal); setSelected(receipt.run_id); setManualRun(""); },
  });
  const showcase = demo && id === demoMatters[0].id;
  const treeData = tree.isSuccess ? tree.data : undefined;
  const boardData = blackboard.isSuccess ? blackboard.data.entries : undefined;
  const nodes = useMemo(() => {
    if (demo) return showcase ? demoNodes : [];
    const map = new Map<string, RunNode>();
    for (const entry of boardData ?? []) {
      if (entry.producer_run_id) map.set(entry.producer_run_id, { id: entry.producer_run_id, kind: "run" });
    }
    for (const node of treeData?.nodes ?? []) map.set(node.id, node);
    for (const { node } of records) {
      const known = map.get(node.id);
      map.set(node.id, {
        ...node, ...known,
        writer_epoch: Math.max(node.writer_epoch ?? 0, known?.writer_epoch ?? 0) || undefined,
        state: node.state === "canceled" ? node.state : known?.state ?? node.state,
      });
    }
    return [...map.values()];
  }, [demo, showcase, boardData, treeData, records]);
  const runNodes = nodes.filter((node) => node.kind === "run");
  const selectedNode = nodes.find((node) => node.id === selected);
  const runId = manualRun || (selectedNode?.kind === "step" ? selectedNode.run_id : selected) || runNodes[0]?.id || "";
  const run = runNodes.find((node) => node.id === runId) ?? (runId ? { id: runId, kind: "run" as const } : undefined);
  const live = useRunStream(id, runId, !demo, ["succeeded", "failed", "canceled"].includes(run?.state ?? ""));
  const messages = new Map<string, ConversationMessage>();
  const entries = demo ? showcase ? demoEntries : [] : boardData ?? [];
  for (const { message } of records) if (message) messages.set(message.id, message);
  for (const message of [...(showcase ? demoMessages : treeData?.messages ?? []), ...live.messages]) {
    const previous = messages.get(message.id);
    if (!previous || (message.role === "assistant" && message.text.length > previous.text.length)) {
      messages.set(message.id, message);
    }
  }
  const detail = treeData?.matter ?? matter;

  return (
    <>
      <div className="matter-center">
        <Card className="thread-card">
          <header className="panel-header">
            <h2><MessageSquare size={16} /> 参谋对话</h2>
            <Badge tone={live.transport === "polling" ? "neutral" : "success"} dot>
              {demo ? "示例记录" : live.transport === "polling" ? "轮询" : live.transport.toUpperCase()}
            </Badge>
          </header>
          <div className="matter-heading">
            <h3>{detail.title || detail.id}</h3>
            {detail.state && <StateBadge state={detail.state} />}
          </div>
          <Suspense fallback={<p className="loading" role="status">正在加载对话</p>}>
            <Conversation messages={[...messages.values()]} disabled={demo || launch.isPending}
              submit={(goal) => launch.mutate(goal)} />
          </Suspense>
          <Feedback error={launch.error} />
        </Card>

        <Card className="dag-card">
          <header className="panel-header">
            <h2><Workflow size={17} /> Run / Step 编排</h2>
            <span className="mono muted">{nodes.length} 个节点</span>
          </header>
          <Suspense fallback={<p className="loading" role="status">正在加载编排图</p>}>
            <DagMiniGraph items={nodes} selected={selected || runId}
              onSelect={(node) => { setSelected(node.id); setManualRun(""); }} />
          </Suspense>
          {tree.error && <p className="subtle-note">事项树暂不可用。{errorText(tree.error)}</p>}
        </Card>
      </div>

      <Card className="matter-details">
        <header className="panel-header">
          <h2><GitBranch size={17} /> 事项上下文</h2>
          <Button className="icon-button" variant="ghost" aria-label="查看 Trace 与溯源" title="查看 Trace 与溯源"
            disabled={!runId || demo} onClick={() => setTrace(runId)}><ScanLine size={17} /></Button>
        </header>
        <div className="side-tabs" role="group" aria-label="事项上下文">
          {([
            ["blackboard", "黑板", ClipboardList],
            ["control", "直操", Hand],
            ["terminal", "终端", TerminalSquare],
          ] as const).map(([key, label, Icon]) => (
            <button type="button" key={key} aria-pressed={tab === key} onClick={() => setTab(key)}>
              <Icon size={15} aria-hidden="true" /> {label}
            </button>
          ))}
        </div>
        {tab === "blackboard" ? (
          demo ? <BlackboardFeed entries={entries} /> : <QueryState query={blackboard} unavailable="黑板暂不可用">
            <BlackboardFeed entries={entries} />
          </QueryState>
        ) : (
          <>
            {!demo && (
              <form className="form run-picker" onSubmit={(event) => {
                event.preventDefault();
                setManualRun(String(new FormData(event.currentTarget).get("run")).trim());
                setSelected("");
              }}>
                <label>Run ID<input name="run" defaultValue={runId} key={runId} required maxLength={300} /></label>
                <Button type="submit">载入 Run</Button>
              </form>
            )}
            {run ? (
              <RunControl key={run.id} matter={id} run={run} terminalTab={tab === "terminal"} canWrite={!demo}
                onChange={(operation, receipt) => onRunChange(id, run.id, operation, receipt)} />
            ) : <EmptyState title="尚未选择 Run">从编排图选择或填写 Run ID。</EmptyState>}
          </>
        )}
      </Card>
      {trace && !demo && <TraceDrawer run={trace} onClose={() => setTrace("")} />}
    </>
  );
}
