import {
  Badge, BlackboardFeed, Button, EmptyState, StateBadge, cockpit, envoyTitle, errorText,
  humanTitle, shortID, spaceTitle, stateDisplay,
} from "@ayinos/ui-shared";
import type {
  ConversationMessage, EnvoyProfile, Matter, MatterTree, RunNode, StartRunReceipt, TakeoverReceipt,
} from "@ayinos/ui-shared";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check, ClipboardList, FolderGit2, Hand, MessageSquare, PanelLeft, PanelRight,
  Plus, ScanLine, TerminalSquare, Workflow, X,
} from "lucide-react";
import { Suspense, lazy, useEffect, useMemo, useState } from "react";
import { Conversation, EnvoySelect } from "./conversation";
import { Launcher, singleAgentRun } from "./launcher";
import { useRunStream } from "./live";
import { RunControl } from "./run-control";
import { TraceDrawer } from "./trace";
import { QueryState } from "./ui";
import { demoEntries, demoMatters, demoMessages, demoNodes } from "./demo";

const DagMiniGraph = lazy(async () => ({ default: (await import("@ayinos/ui-shared/dag")).DagMiniGraph }));
const inspectorTabs = [
  ["blackboard", "黑板", ClipboardList],
  ["dag", "执行图 (DAG)", Workflow],
  ["control", "直操 & 终端", TerminalSquare],
] as const;

type RunRecord = { matter: string; node: RunNode; message?: ConversationMessage; envoy?: string };
type Side = (typeof inspectorTabs)[number][0];
type RunOperation = "attach" | "handoff" | "cancel";
type StartHandler = (result: StartRunReceipt, goal: string, title?: string, envoy?: string) => void;

function runFinished(run?: RunNode) {
  return ["succeeded", "failed", "canceled"].includes(run?.state ?? "");
}

function SidebarToggle({ open, toggle }: { open: boolean; toggle: () => void }) {
  return <Button variant="ghost" className="icon-button sidebar-toggle" aria-label="对话列表"
    aria-controls="matter-sidebar" aria-expanded={open} onClick={toggle}><PanelLeft size={19} /></Button>;
}

export function MatterDeck({ matters, demo, connected }: { matters: Matter[]; demo: boolean; connected: boolean }) {
  const [chosen, setChosen] = useState("");
  const [selectedEnvoy, setSelectedEnvoy] = useState("");
  const [launch, setLaunch] = useState<"run" | "adopt" | "execute">();
  const [records, setRecords] = useState<RunRecord[]>([]);
  const [pendingMatter, setPendingMatter] = useState<Matter>();
  const [notification, setNotification] = useState<{ message: string; warning: boolean }>();
  const [sidebar, setSidebar] = useState(false);
  const [inspector, setInspector] = useState(false);
  const client = useQueryClient();
  const catalog = useQuery({
    queryKey: ["envoys"], queryFn: ({ signal }) => cockpit.envoys(signal), enabled: connected,
  });
  const envoys = catalog.data?.envoys ?? [];
  const envoy = envoys.find(({ persona }) => persona.id === selectedEnvoy);
  const items = demo ? demoMatters : pendingMatter && !matters.some(({ id }) => id === pendingMatter.id)
    ? [pendingMatter, ...matters] : matters;
  const matter = items.find(({ id }) => id === chosen) ?? items[0];
  const tree = useQuery({
    queryKey: ["tree", matter?.id], queryFn: ({ signal }) => cockpit.tree(matter.id, signal),
    enabled: connected && !!matter,
    refetchInterval: 10_000,
  });
  const treeData = tree.isSuccess && connected ? tree.data : undefined;
  const detail = matter && matterDetail(matter, treeData);
  const envoyProps = { envoys, value: envoy?.persona.id ?? "", onChange: setSelectedEnvoy };

  useEffect(() => {
    if (!notification) return;
    const timer = window.setTimeout(() => setNotification(undefined), 3000);
    return () => window.clearTimeout(timer);
  }, [notification]);
  useEffect(() => {
    if (pendingMatter && matters.some(({ id }) => id === pendingMatter.id)) setPendingMatter(undefined);
  }, [matters, pendingMatter]);

  function choose(id: string) {
    setChosen(id);
    setSidebar(false);
  }

  function toggleSidebar() {
    if (!sidebar) setInspector(false);
    setSidebar(!sidebar);
  }

  const started: StartHandler = (result, goal, title, name) => {
    setRecords((previous) => [...previous, {
      matter: result.matter_id,
      node: { id: result.run_id, kind: "run", label: name ? `对话 · ${envoyTitle(name)}` : undefined,
        state: result.dispatch_error ? "failed" : "running", writer_epoch: result.writer_epoch },
      message: { id: `goal-${result.run_id}`, text: goal, role: "user", run_id: result.run_id },
      envoy: name,
    }, ...result.children.map((id): RunRecord => ({
      matter: result.matter_id, node: { id, kind: "run", parent_id: result.run_id },
    }))]);
    if (!items.some(({ id }) => id === result.matter_id)) {
      setPendingMatter({ id: result.matter_id, title, preview: goal, space_id: "owner:personal", state: "open" });
    }
    choose(result.matter_id);
    setNotification({ message: result.dispatch_error ? "已创建，派发失败" : "已发送", warning: !!result.dispatch_error });
    void client.invalidateQueries({ queryKey: ["matters"] });
    void client.invalidateQueries({ queryKey: ["tree", result.matter_id] });
    void client.invalidateQueries({ queryKey: ["blackboard", result.matter_id] });
  };

  function updated(matterId: string, runId: string, operation: RunOperation, receipt?: TakeoverReceipt) {
    setRecords((previous) => {
      const old = previous.find((record) => record.matter === matterId && record.node.id === runId);
      const node: RunNode = { ...(old?.node ?? { id: runId, kind: "run" }) };
      if (receipt) node.writer_epoch = receipt.writer_epoch;
      if (operation === "cancel") node.state = "canceled";
      const changed = { ...old, matter: matterId, node };
      return old ? previous.map((record) => record === old ? changed : record) : [...previous, changed];
    });
    void client.invalidateQueries({ queryKey: ["tree", matterId] });
    void client.invalidateQueries({ queryKey: ["blackboard", matterId] });
  }

  const titleCounts = new Map<string, number>();
  for (const item of items) {
    const title = humanTitle(detail?.id === item.id ? detail : item);
    titleCounts.set(title, (titleCounts.get(title) ?? 0) + 1);
  }

  return (
    <div className={`deck${sidebar ? " sidebar-open" : ""}${inspector && detail ? " inspector-open" : ""}`}
      onKeyDown={(event) => {
        if (event.key !== "Escape" || event.defaultPrevented) return;
        if (sidebar) setSidebar(false);
        else if (inspector) setInspector(false);
      }}>
      <aside className="matter-list" id="matter-sidebar" aria-label="对话列表">
        <header className="sidebar-heading">
          <h2>对话</h2>
          <Button className="icon-button sidebar-toggle" variant="ghost" aria-label="关闭对话列表"
            onClick={() => setSidebar(false)}><X size={18} /></Button>
        </header>
        <div className="sidebar-actions">
          <Button className="new-chat" variant="primary" disabled={!connected} onClick={() => setLaunch("run")}>
            <Plus size={17} /> 新建对话
          </Button>
          <EnvoySelect {...envoyProps} disabled={!connected || !envoys.length} />
          {connected && catalog.error && <p className="muted text-xs">{errorText(catalog.error)}</p>}
        </div>
        <div className="sidebar-history">
          <h3>事项</h3>
          {items.length ? (
            <ul className="matter-items">
              {items.map((item) => {
                const active = detail?.id === item.id;
                const entry = active ? detail : item;
                const title = humanTitle(entry);
                const space = spaceTitle(entry.space_id);
                const [status, tone] = stateDisplay(entry.state);
                const suffix = (titleCounts.get(title) ?? 0) > 1;
                return <li key={item.id}>
                  <button type="button" className={`matter-item${active ? " matter-selected" : ""}`}
                    aria-current={active ? "true" : undefined} onClick={() => choose(item.id)} title={title}>
                    <span className={`matter-dot badge-${tone}`} title={status} aria-label={status} />
                    <strong>{title}</strong>
                    {(space || suffix) && <span className="matter-meta">
                      {space && <span className="space-pill">{space}</span>}
                      {suffix && <span className="mono muted">{shortID(item.id)}</span>}
                    </span>}
                  </button>
                </li>;
              })}
            </ul>
          ) : <p className="sidebar-note">{connected ? "暂无对话" : "正在连接工作区"}</p>}
        </div>
        <div className="sidebar-footer">
          <Button variant="ghost" disabled={!connected || !envoys.length} onClick={() => setLaunch("adopt")}>
            <FolderGit2 size={17} /> 纳入工作树
          </Button>
        </div>
      </aside>

      {sidebar && <button type="button" tabIndex={-1} className="panel-scrim sidebar-scrim" aria-label="关闭对话菜单"
        onClick={() => setSidebar(false)} />}
      {inspector && detail && <button type="button" tabIndex={-1} className="panel-scrim inspector-scrim" aria-label="关闭检查器"
        onClick={() => setInspector(false)} />}

      {detail ? (
        <MatterWorkspace key={detail.id} matter={detail} demo={demo} tree={treeData} treeError={tree.error}
          envoy={envoy} envoyProps={envoyProps} records={records.filter((record) => record.matter === detail.id)}
          sidebar={sidebar} toggleSidebar={toggleSidebar} inspector={inspector}
          toggleInspector={() => { setSidebar(false); setInspector(!inspector); }}
          onStarted={started} onRunChange={updated} onExecute={() => setLaunch("execute")} />
      ) : (
        <div className="matter-center">
          <header className="conversation-header">
            <SidebarToggle open={sidebar} toggle={toggleSidebar} /><h1>事项总控台</h1>
          </header>
          <div className="deck-empty">
            <span className="empty-glyph"><MessageSquare size={22} aria-hidden="true" /></span>
            <h2>开始一段对话</h2>
            <Button variant="primary" disabled={!connected} onClick={() => setLaunch("run")}><Plus size={17} /> 新建对话</Button>
          </div>
        </div>
      )}

      {notification && <div className="send-toast" role="status">
        {!notification.warning && <Check size={15} aria-hidden="true" />}{notification.message}
      </div>}
      {launch && connected && (
        <Launcher mode={launch} matter={launch === "execute" ? detail : undefined} envoy={envoy} envoys={envoys}
          onClose={() => setLaunch(undefined)} onStarted={started} />
      )}
    </div>
  );
}

function matterDetail(matter: Matter, tree?: MatterTree): Matter {
  const detail = { ...matter, ...tree?.matter };
  const first = tree?.messages?.find((message) => message.role === "user");
  if (!detail.preview && first) {
    detail.preview = first.text.trim().replace(/^@(?:envoy|秘书|架构师|项目经理|老师|secretary|architect|pm|teacher)(?:[\s:：,，]+|$)/i, "");
  }
  return detail;
}

function MatterWorkspace({ matter, demo, tree, treeError, envoy, envoyProps, records, sidebar, toggleSidebar,
  inspector, toggleInspector, onStarted, onRunChange, onExecute }: {
  matter: Matter; demo: boolean; tree?: MatterTree; treeError: unknown; envoy?: EnvoyProfile; records: RunRecord[];
  envoyProps: { envoys: EnvoyProfile[]; value: string; onChange: (id: string) => void };
  sidebar: boolean; toggleSidebar: () => void;
  inspector: boolean; toggleInspector: () => void;
  onStarted: StartHandler;
  onRunChange: (matter: string, run: string, operation: RunOperation, receipt?: TakeoverReceipt) => void;
  onExecute: () => void;
}) {
  const id = matter.id;
  const [tab, setTab] = useState<Side>("blackboard");
  const [selected, setSelected] = useState("");
  const [manualRun, setManualRun] = useState("");
  const [terminal, setTerminal] = useState(false);
  const [trace, setTrace] = useState("");
  const blackboard = useQuery({
    queryKey: ["blackboard", id], queryFn: ({ signal }) => cockpit.blackboard(id, signal), enabled: !demo,
    refetchInterval: 10_000,
  });
  const launch = useMutation({
    mutationFn: ({ goal, profile }: { goal: string; profile?: EnvoyProfile }) =>
      cockpit.startRun({ ...singleAgentRun(goal), target_envoy: profile?.persona.id, matter_id: id }),
    onSuccess: (receipt, { goal, profile }) => {
      onStarted(receipt, goal, undefined, profile?.persona.display_name ?? "秘书");
      setSelected(receipt.run_id);
      setManualRun("");
    },
  });
  const showcase = demo && id === demoMatters[0].id;
  const boardData = blackboard.isSuccess ? blackboard.data.entries : undefined;
  const nodes = useMemo(() => {
    if (demo) return showcase ? demoNodes : [];
    const map = new Map<string, RunNode>();
    if (!tree?.nodes) {
      for (const entry of boardData ?? []) {
        if (entry.producer_run_id) map.set(entry.producer_run_id, { id: entry.producer_run_id, kind: "run" });
      }
    }
    for (const node of tree?.nodes ?? []) map.set(node.id, node);
    for (const { node } of records) {
      const known = map.get(node.id);
      map.set(node.id, {
        ...node, ...known,
        writer_epoch: Math.max(node.writer_epoch ?? 0, known?.writer_epoch ?? 0) || undefined,
        state: node.state === "canceled" ? node.state : known?.state ?? node.state,
      });
    }
    return [...map.values()];
  }, [demo, showcase, boardData, tree, records]);
  const runNodes = nodes.filter((node) => node.kind === "run");
  const selectedNode = nodes.find((node) => node.id === selected);
  const chatRecord = records.filter(({ message }) => !!message).at(-1);
  const chatRun = runNodes.find(({ id }) => id === chatRecord?.node.id)
    ?? runNodes.filter((node) => node.state === "running").at(-1);
  const runId = manualRun || (selectedNode?.kind === "step" ? selectedNode.run_id : selected)
    || chatRun?.id || runNodes.at(-1)?.id || "";
  const run = runNodes.find((node) => node.id === runId) ?? (runId ? { id: runId, kind: "run" as const } : undefined);
  const live = useRunStream(id, chatRun?.id ?? "", !demo, runFinished(chatRun));
  const running = !demo && !!chatRun && !runFinished(chatRun) && chatRun.state !== "waiting_gate";
  const messages = new Map<string, ConversationMessage>();
  const names = new Map(records.map(({ node, envoy }) => [node.id, envoy]));
  for (const message of showcase ? demoMessages : tree?.messages ?? []) {
    messages.set(message.id, { ...message, envoy: message.envoy ?? names.get(message.run_id ?? "") });
  }
  for (const { message } of records) if (message && !messages.has(message.id)) messages.set(message.id, message);
  for (const message of live.messages) {
    if (!messages.has(message.id)) {
      messages.set(message.id, { ...message, envoy: message.envoy ?? names.get(message.run_id ?? "") });
    }
  }
  const entries = demo ? showcase ? demoEntries : [] : boardData ?? [];
  const title = humanTitle(matter);
  const space = spaceTitle(matter.space_id);

  return (
    <>
      <section className="matter-center" aria-label="事项对话">
        <header className="conversation-header">
          <SidebarToggle open={sidebar} toggle={toggleSidebar} />
          <div className="conversation-title">
            <h1 title={title}>{title}</h1>
            {space && <span className="space-pill">{space}</span>}
          </div>
          <div className="conversation-tools">
            {running && live.transport !== "polling" && <Badge tone="success" dot>实时</Badge>}
            <Button className="icon-button" variant="ghost" aria-label="查看 Trace 与溯源" title="查看 Trace 与溯源"
              disabled={!runId || demo} onClick={() => setTrace(runId)}><ScanLine size={18} /></Button>
            <Button className="icon-button inspector-toggle" variant="ghost" aria-label="事项检查器" title="事项检查器"
              aria-expanded={inspector} aria-controls="matter-inspector" onClick={toggleInspector}><PanelRight size={19} /></Button>
          </div>
        </header>
        <Conversation messages={[...messages.values()]} disabled={demo || launch.isPending} running={running}
          error={launch.error} {...envoyProps} submit={(goal) => launch.mutateAsync({ goal, profile: envoy })} />
      </section>

      {inspector && (
        <aside className="matter-details" id="matter-inspector" aria-label="事项检查器">
          <header className="inspector-heading">
            <h2>事项检查器</h2>
            {matter.state && <StateBadge state={matter.state} />}
            <Button className="icon-button" variant="ghost" aria-label="收起检查器" onClick={toggleInspector}><X size={18} /></Button>
          </header>
          <div className="side-tabs" role="group" aria-label="检查器视图">
            {inspectorTabs.map(([key, label, Icon]) => (
              <button type="button" key={key} aria-pressed={tab === key} onClick={() => setTab(key)}>
                <Icon size={14} aria-hidden="true" /> {label}
              </button>
            ))}
          </div>
          <div className={`inspector-content inspector-${tab}`}>
            {tab === "blackboard" && (demo ? <BlackboardFeed entries={entries} /> : (
              <QueryState query={blackboard} unavailable="黑板暂不可用"><BlackboardFeed entries={entries} /></QueryState>
            ))}
            {tab === "dag" && (
              <>
                {treeError && <p className="subtle-note">事项树暂不可用。{errorText(treeError)}</p>}
                <div className="inspector-toolbar">
                  <span className="muted">{nodes.length} 个节点</span>
                  <Button variant="ghost" disabled={demo} onClick={onExecute}><Plus size={15} /> 新建执行</Button>
                </div>
                <Suspense fallback={<p className="loading" role="status">正在加载执行图</p>}>
                  <DagMiniGraph items={nodes} selected={selected || runId}
                    onSelect={(node) => { setSelected(node.id); setManualRun(""); }} />
                </Suspense>
              </>
            )}
            {tab === "control" && (
              <>
                {!demo && <div className="run-selection">
                  {!!runNodes.length && <label>选择执行
                    <select value={manualRun ? "" : runId} onChange={(event) => {
                      setSelected(event.target.value); setManualRun("");
                    }}>
                      {manualRun && <option value="" disabled>已载入指定执行</option>}
                      {runNodes.map((node) => <option key={node.id} value={node.id}>
                        {node.label && node.label !== node.id ? node.label : "执行"} · {shortID(node.id)}
                      </option>)}
                    </select>
                  </label>}
                  <details open={runNodes.length ? undefined : true}>
                    <summary>按 ID 载入</summary>
                    <form className="form run-picker" onSubmit={(event) => {
                      event.preventDefault();
                      const value = String(new FormData(event.currentTarget).get("run")).trim();
                      if (value) { setManualRun(value); setSelected(""); }
                    }}>
                      <label>Run ID<input name="run" defaultValue={manualRun} key={manualRun} required maxLength={300} /></label>
                      <Button type="submit">载入</Button>
                    </form>
                  </details>
                </div>}
                <div className="control-tabs" role="group" aria-label="直操或终端">
                  <Button variant="ghost" aria-pressed={!terminal} onClick={() => setTerminal(false)}><Hand size={15} /> 直操</Button>
                  <Button variant="ghost" aria-pressed={terminal} onClick={() => setTerminal(true)}><TerminalSquare size={15} /> 终端</Button>
                </div>
                {run ? (
                  <RunControl key={run.id} matter={id} run={run} terminalTab={terminal} canWrite={!demo}
                    onChange={(operation, receipt) => onRunChange(id, run.id, operation, receipt)} />
                ) : <EmptyState title="尚未选择执行">从执行图选择或填写 Run ID。</EmptyState>}
              </>
            )}
          </div>
        </aside>
      )}
      {trace && !demo && <TraceDrawer run={trace} onClose={() => setTrace("")} />}
    </>
  );
}
