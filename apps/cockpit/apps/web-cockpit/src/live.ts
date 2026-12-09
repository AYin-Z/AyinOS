import { cockpit, ticketSocket } from "@ayinos/ui-shared";
import type { ConversationMessage, StreamEvent } from "@ayinos/ui-shared";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";

type Transport = "polling" | "ws" | "sse";

function readEvent(data: string, type?: string): StreamEvent | undefined {
  try {
    const event: unknown = JSON.parse(data);
    if (!event || typeof event !== "object") return undefined;
    const fields = event as Partial<StreamEvent>;
    const kind = type ?? fields.type;
    if (typeof kind === "string") return { ...fields, type: kind };
  } catch {
    return undefined;
  }
  return undefined;
}

export function useRunStream(matter: string, run: string, enabled: boolean, finished: boolean) {
  const client = useQueryClient();
  const scope = JSON.stringify([matter, run]);
  const [connection, setConnection] = useState<{ scope: string; transport: Transport }>();
  const [live, setLive] = useState<{ scope: string; messages: ConversationMessage[] }>();

  useEffect(() => {
    if (!enabled || finished || !matter || !run) return;
    const controller = new AbortController();
    const path = cockpit.eventsPath(matter, run);
    let socket: WebSocket | undefined;
    let events: EventSource | undefined;
    let refreshTimer: number | undefined;
    let reconnectTimer: number | undefined;
    let terminal = false;
    const seen = new Set<string>();

    function refresh(event: StreamEvent) {
      if (event.type === "approval.pending" || event.type === "approval.decided") void client.invalidateQueries({ queryKey: ["approvals"] });
      if (event.type === "lens.metrics") void client.invalidateQueries({ queryKey: ["lens"] });
      if (refreshTimer !== undefined) return;
      refreshTimer = window.setTimeout(() => {
        refreshTimer = undefined;
        void client.invalidateQueries({ queryKey: ["tree", matter] });
        void client.invalidateQueries({ queryKey: ["blackboard", matter] });
      }, 800);
    }

    function receive(data: unknown, eventType?: string) {
      if (controller.signal.aborted || typeof data !== "string") return;
      const event = readEvent(data, eventType);
      if (!event || (event.matter_id && event.matter_id !== matter) || (event.run_id && event.run_id !== run)) return;
      if (typeof event.id === "string") {
        if (seen.has(event.id)) return;
        if (seen.size >= 2048) seen.clear();
        seen.add(event.id);
      }
      if (event.type === "step.delta" && typeof event.delta === "string") {
        const rawId = event.message_id ?? event.step_id;
        const id = typeof rawId === "string" && rawId ? rawId : run;
        const delta = event.delta;
        setLive((state) => {
          const previous = state?.scope === scope ? state.messages : [];
          const current = previous.find((message) => message.id === id);
          const text = ((current?.text ?? "") + delta).slice(-64_000);
          const messages: ConversationMessage[] = current
            ? previous.map((message) => message.id === id ? { ...message, text } : message)
            : [...previous.slice(-99), { id, text, role: "assistant", run_id: run }];
          return { scope, messages };
        });
        return;
      }
      if (event.type === "dag.node_state" && ["succeeded", "failed", "canceled"].includes(event.state ?? "")) terminal = true;
      refresh(event);
    }

    function poll() {
      if (controller.signal.aborted) return;
      setConnection({ scope, transport: "polling" });
      reconnectTimer = window.setTimeout(() => { void connect(); }, 45_000);
    }

    function fallback() {
      if (controller.signal.aborted || terminal) return;
      setConnection({ scope, transport: "polling" });
      if (!("EventSource" in window)) {
        poll();
        return;
      }
      const stream = new EventSource(path);
      events = stream;
      stream.onopen = () => setConnection({ scope, transport: "sse" });
      stream.onmessage = (event) => receive(event.data);
      for (const type of ["step.delta", "dag.node_state", "approval.pending", "lens.metrics"]) {
        stream.addEventListener(type, (event: MessageEvent<string>) => {
          receive(event.data, type);
        });
      }
      stream.onerror = () => {
        stream.close();
        if (!terminal) poll();
      };
    }

    async function connect() {
      try {
        const { ticket } = await cockpit.ticket({ endpoint: "stream", purpose: "events", matter_id: matter, run_id: run }, controller.signal);
        if (controller.signal.aborted) return;
        socket = ticketSocket(path, ticket);
        socket.onopen = () => setConnection({ scope, transport: "ws" });
        socket.onmessage = (event) => receive(event.data);
        socket.onclose = fallback;
      } catch {
        fallback();
      }
    }

    void connect();
    return () => {
      controller.abort();
      socket?.close();
      events?.close();
      window.clearTimeout(refreshTimer);
      window.clearTimeout(reconnectTimer);
    };
  }, [client, matter, run, enabled, finished, scope]);

  return {
    transport: enabled && !finished && connection?.scope === scope ? connection.transport : "polling",
    messages: enabled && !finished && live?.scope === scope ? live.messages : [],
  };
}
