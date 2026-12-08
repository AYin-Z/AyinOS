import { Badge, Button, Card, EmptyState, ForgeCard, StateBadge, cockpit, errorText, normalizeMatters } from "@ayinos/ui-shared";
import type { ForgeCandidate, Matter } from "@ayinos/ui-shared";
import { App as MCPApp } from "@modelcontextprotocol/ext-apps";
import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import "./styles.css";

interface Summary {
  matters: Matter[];
  active?: string;
  forge?: ForgeCandidate[];
}

function readSummary(value: unknown): Summary {
  if (!value || typeof value !== "object" || !("matters" in value) ||
    (value.matters !== null && !Array.isArray(value.matters))) {
    throw new Error("Expected a Matter summary");
  }
  const snapshot = value as {
    matters: (Matter | string)[] | null;
    active_matter_id?: string;
    forge_board?: ForgeCandidate[];
  };
  return { matters: normalizeMatters(snapshot.matters), active: snapshot.active_matter_id, forge: snapshot.forge_board };
}

function Sidebar() {
  const app = useRef<MCPApp>(null);
  const directRequest = useRef<AbortController>(null);
  const [summary, setSummary] = useState<Summary>();
  const [status, setStatus] = useState("");
  const [loading, setLoading] = useState(true);
  const embedded = window.parent !== window;

  function receive(data: unknown) {
    try {
      setSummary(readSummary(data));
      setStatus("");
    } catch {
      setSummary(undefined);
      setStatus("宿主未提供可读取的事项摘要。");
    }
  }

  async function refresh() {
    setLoading(true);
    setStatus("");
    try {
      if (embedded) {
        if (!app.current) throw new Error("MCP host unavailable");
        const result = await app.current.callServerTool({ name: "cockpit_summary", arguments: {} });
        if (result.isError) throw new Error("MCP tool failed");
        receive(result.structuredContent);
      } else {
        directRequest.current?.abort();
        const controller = new AbortController();
        directRequest.current = controller;
        const matters = await cockpit.matters(controller.signal);
        if (controller.signal.aborted) return;
        const digest = await cockpit.digest(controller.signal).catch(() => undefined);
        if (!controller.signal.aborted) setSummary({ matters, forge: digest?.forge_board ?? undefined });
      }
    } catch (error) {
      setSummary(undefined);
      setStatus(embedded ? "MCP 事项摘要暂不可用。" : errorText(error));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    if (!embedded) {
      void refresh();
      return () => directRequest.current?.abort();
    }

    const connection = new MCPApp({ name: "AyinOS Cockpit Sidebar", version: "0.2.0" }, {});
    let live = true;
    connection.ontoolresult = (result) => {
      if (!live) return;
      if (result.isError) {
        setSummary(undefined);
        setStatus("MCP 事项摘要暂不可用。");
      } else {
        receive(result.structuredContent);
      }
      setLoading(false);
    };
    void connection.connect().then(() => {
      if (!live) return;
      app.current = connection;
      setLoading(false);
    }).catch(() => {
      if (!live) return;
      setLoading(false);
      setStatus("无法连接 IDE 的 MCP 宿主。");
    });
    return () => {
      live = false;
      app.current = null;
      void connection.close().catch(() => undefined);
    };
  }, [embedded]);

  const active = summary?.matters.find(({ id }) => id === summary.active)
    ?? summary?.matters.find(({ state }) => state === "active" || state === "running")
    ?? summary?.matters[0];

  async function openForge(url: string) {
    try {
      const result = await app.current?.openLink({ url });
      if (!result || result.isError) setStatus("IDE 宿主无法打开 Forge 链接。");
    } catch {
      setStatus("IDE 宿主无法打开 Forge 链接。");
    }
  }

  return (
    <main className="mx-auto grid max-w-lg gap-3 p-3">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-lg">AyinOS</h1>
        <Button disabled={loading} onClick={() => void refresh()}>刷新</Button>
      </header>
      {status && <p className="text-sm muted" role="status">{status}</p>}
      <Card className="detail-card">
        <div className="flex flex-wrap items-center gap-2"><h2>当前事项</h2><Badge>Cockpit · :8780</Badge></div>
        {active ? (
          <>
            <h3>{active.title || active.id}</h3>
            {active.title && <p className="mono muted">{active.id}</p>}
            {active.space_id && <p className="mono muted">{active.space_id}</p>}
            {active.state && <StateBadge state={active.state} />}
          </>
        ) : <EmptyState title={loading ? "正在读取事项" : "暂无事项摘要"} />}
      </Card>
      {summary?.forge?.length
        ? summary.forge.map((candidate) => <ForgeCard key={candidate.candidate_sha} candidate={candidate}
          onOpen={embedded ? (url) => { void openForge(url); } : undefined} />)
        : <ForgeCard />}
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<Sidebar />);
