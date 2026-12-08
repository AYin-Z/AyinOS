import { cockpit, errorText, ticketSocket } from "@ayinos/ui-shared";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import { useEffect, useRef, useState } from "react";
import "@xterm/xterm/css/xterm.css";

export default function RunTerminal({ matter, run, mode }: {
  matter: string; run: string; mode: "pty.read" | "pty.write";
}) {
  const container = useRef<HTMLDivElement>(null);
  const [status, setStatus] = useState("正在申请终端票据…");

  useEffect(() => {
    if (!container.current) return;
    const target = container.current;
    const controller = new AbortController();
    const terminal = new Terminal({
      fontFamily: 'Consolas, "SFMono-Regular", monospace', fontSize: 13, scrollback: 1000,
      theme: { background: "#111217", foreground: "#ececf1", cursor: "#dcf99e", selectionBackground: "#424947" },
      disableStdin: true,
      cursorBlink: mode === "pty.write",
      convertEol: true,
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(target);
    fit.fit();
    const observer = new ResizeObserver(() => fit.fit());
    observer.observe(target);

    let socket: WebSocket | undefined;
    const input = terminal.onData((data) => {
      if (mode !== "pty.write" || socket?.readyState !== WebSocket.OPEN) return;
      const bytes = new TextEncoder().encode(data);
      // Go limits a complete PTY message to 16 KiB. Binary frames preserve UTF-8
      // byte order even when a pasted string spans multiple frames.
      for (let start = 0; start < bytes.length; start += 16384) {
        socket.send(bytes.subarray(start, start + 16384));
      }
    });

    void cockpit.ticket({ endpoint: "pty", purpose: mode, matter_id: matter, run_id: run }, controller.signal)
      .then(({ ticket }) => {
        if (controller.signal.aborted) return;
        socket = ticketSocket(cockpit.ptyPath(run), ticket);
        socket.binaryType = "arraybuffer";
        socket.onopen = () => {
          if (controller.signal.aborted) return;
          terminal.options.disableStdin = mode !== "pty.write";
          setStatus(mode === "pty.write" ? "已连接 · 可输入" : "已连接 · 只读");
        };
        socket.onmessage = (event: MessageEvent<unknown>) => {
          if (controller.signal.aborted) return;
          if (typeof event.data === "string") terminal.write(event.data);
          if (event.data instanceof ArrayBuffer) terminal.write(new Uint8Array(event.data));
        };
        socket.onclose = (event) => {
          if (controller.signal.aborted) return;
          terminal.options.disableStdin = true;
          setStatus(event.code === 1008 ? "连接已撤销，请重新核对授权。" : `终端已断开（${event.code}），可手动重连。`);
        };
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setStatus(errorText(error));
      });

    return () => {
      controller.abort();
      socket?.close();
      observer.disconnect();
      input.dispose();
      terminal.dispose();
    };
  }, [matter, run, mode]);

  return (
    <div className="terminal-shell">
      <p className="mono muted" role="status">{status}</p>
      <div ref={container} className="terminal-viewport" aria-label="PTY 终端" />
    </div>
  );
}
