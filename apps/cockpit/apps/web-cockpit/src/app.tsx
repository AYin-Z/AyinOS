import { Badge, Button, authError, cockpit } from "@ayinos/ui-shared";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, ArrowUpRight, Columns3, Crosshair, Layers3, LockKeyhole, RefreshCw, ShieldCheck, Waypoints } from "lucide-react";
import { useEffect, useState } from "react";
import { Approvals, Health, Previews } from "./views";
import { MatterDeck } from "./matter";
import { Feedback } from "./ui";

const views = [
  { id: "matters", title: "事项总控台", icon: Layers3 },
  { id: "approvals", title: "审批与进化日报", icon: ShieldCheck },
  { id: "previews", title: "多版本隔离预览", icon: Columns3 },
  { id: "health", title: "系统健康与预算", icon: Activity },
] as const;

function currentView() {
  return views.find((item) => `#${item.id}` === location.hash) ?? views[0];
}

export function App() {
  const [view, setView] = useState(currentView);
  const client = useQueryClient();
  const matters = useQuery({
    queryKey: ["matters"],
    queryFn: ({ signal }) => cockpit.matters(signal),
    refetchInterval: 20_000,
    networkMode: "always",
  });
  const demo = authError(matters.error);
  const connected = matters.isSuccess;

  useEffect(() => {
    const readHash = () => setView(currentView());
    window.addEventListener("hashchange", readHash);
    return () => window.removeEventListener("hashchange", readHash);
  }, []);
  useEffect(() => {
    if (demo) client.removeQueries({ predicate: (query) => query.queryKey[0] !== "matters" });
  }, [client, demo]);

  return (
    <div className="app">
      <a href="#cockpit-content" className="skip-link" onClick={(event) => {
        event.preventDefault();
        document.getElementById("cockpit-content")?.focus();
      }}>跳至主内容</a>
      <header className="topbar">
        <a href="#matters" className="brand" aria-label="AyinOS 事项总控台">
          <span className="brand-mark"><Waypoints size={22} aria-hidden="true" /></span>
          <span><strong>AyinOS</strong><small>COCKPIT</small></span>
        </a>
        <nav aria-label="Cockpit 视图">
          {views.map(({ id, title, icon: Icon }) => (
            <a href={`#${id}`} key={id} aria-current={view.id === id ? "page" : undefined}>
              <Icon size={17} aria-hidden="true" /> {title}
            </a>
          ))}
        </nav>
        <Button className="icon-button refresh" disabled={matters.isFetching} aria-label="刷新 Cockpit" title="刷新 Cockpit"
          onClick={() => void client.invalidateQueries()}><RefreshCw size={16} /></Button>
      </header>

      <main className="workspace" id="cockpit-content" tabIndex={-1}>
        {demo && (
          <aside className="demo-banner" aria-label="只读预览">
            <LockKeyhole size={16} aria-hidden="true" />
            <div><strong>只读预览</strong><span>当前会话未获授权，正在浏览示例工作区。</span></div>
            <Button variant="ghost" disabled={matters.isFetching} onClick={() => void matters.refetch()}>重新检查会话 <ArrowUpRight size={15} /></Button>
          </aside>
        )}
        {matters.error && !demo && <Feedback error={matters.error} />}
        <div className="page-heading">
          <div className="page-title"><view.icon size={24} aria-hidden="true" /><h1>{view.title}</h1></div>
          <Badge tone={connected ? "success" : demo ? "warning" : "neutral"} dot>
            {connected ? "Cockpit 在线" : demo ? "示例工作区" : matters.isPending ? "连接中" : "连接不可用"}
          </Badge>
        </div>
        {view.id === "matters" && <MatterDeck key={demo ? "demo" : "session"} matters={connected ? matters.data : []} demo={demo} connected={connected} />}
        {view.id === "approvals" && <Approvals key={demo ? "demo" : "session"} connected={connected} demo={demo} />}
        {view.id === "previews" && <Previews key={demo ? "demo" : "session"} connected={connected} demo={demo} />}
        {view.id === "health" && <Health key={demo ? "demo" : "session"} connected={connected} demo={demo} />}
      </main>

      <footer className="footer">
        <span><Crosshair size={14} aria-hidden="true" /> AyinOS v0.2</span>
        <span className="mono">COCKPIT <b>/</b> :8780</span>
      </footer>
    </div>
  );
}
