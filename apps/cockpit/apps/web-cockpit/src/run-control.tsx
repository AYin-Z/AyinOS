import { Button, CopyButton, Drawer, EmptyState, StateBadge, cockpit, shortID } from "@ayinos/ui-shared";
import type { RunNode, TakeoverReceipt } from "@ayinos/ui-shared";
import { useMutation } from "@tanstack/react-query";
import { Cable, Hand, RotateCw, Square, TerminalSquare } from "lucide-react";
import { Suspense, lazy, useState } from "react";
import type { FormEvent } from "react";
import { Feedback } from "./ui";

const RunTerminal = lazy(() => import("./terminal"));

type Operation = "attach" | "handoff" | "cancel";
const labels: Record<Operation, string> = { attach: "接管", handoff: "交接", cancel: "取消执行" };

function TakeoverForm({ run, operation, onClose, onSuccess }: {
  run: RunNode; operation: Operation; onClose: () => void; onSuccess: (receipt?: TakeoverReceipt) => void;
}) {
  const mutation = useMutation({
    mutationFn: async (form: FormData) => {
      const summary = String(form.get("summary") ?? "").trim();
      if (operation === "cancel") {
        await cockpit.cancel(run.id, summary);
        return undefined;
      }
      const epoch = Number(form.get("epoch"));
      const lease = String(form.get("lease_id") ?? "").trim();
      return cockpit[operation](run.id, {
        summary, expected_writer_epoch: epoch, ...(lease ? { lease_id: lease } : {}),
      });
    },
    onSuccess,
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (mutation.isPending) return;
    const data = new FormData(event.currentTarget);
    if (String(data.get("summary")).trim()) mutation.mutate(data);
  }

  return (
    <Drawer modal title={labels[operation]} onClose={() => { if (!mutation.isPending) onClose(); }}>
      <form className="form" onSubmit={submit}>
        <CopyButton className="ref-chip" text={run.id} label="复制执行 ID">{shortID(run.id)}</CopyButton>
        {operation !== "cancel" && (
          <>
            <label>当前 Writer Epoch
              <input name="epoch" type="number" min={1} step={1} required defaultValue={run.writer_epoch} />
            </label>
            <label>租约 ID（可选）
              <input name="lease_id" defaultValue={run.lease_id} placeholder="多租约时填写目标租约" />
            </label>
          </>
        )}
        <label>{operation === "cancel" ? "取消原因" : "交接摘要"}
          <textarea name="summary" rows={3} required maxLength={800} />
        </label>
        <Feedback error={mutation.error} />
        <Button type="submit" disabled={mutation.isPending} variant={operation === "cancel" ? "danger" : "primary"}>
          {mutation.isPending ? "正在提交…" : "确认" + labels[operation]}
        </Button>
      </form>
    </Drawer>
  );
}

export function RunControl({ matter, run, terminalTab, canWrite, onChange }: {
  matter: string;
  run: RunNode;
  terminalTab: boolean;
  canWrite: boolean;
  onChange: (operation: Operation, receipt?: TakeoverReceipt) => void;
}) {
  const [operation, setOperation] = useState<Operation>();
  const [receipt, setReceipt] = useState<TakeoverReceipt>();
  const [status, setStatus] = useState("");
  const [session, setSession] = useState<{ epoch?: number; mode: "pty.read" | "pty.write"; attempt: number }>();
  const terminalRun = run.state === "canceled" || run.state === "failed" || run.state === "succeeded";
  const activeSession = session && session.epoch === run.writer_epoch && !terminalRun ? session : undefined;

  function connect(mode: "pty.read" | "pty.write") {
    setSession((current) => ({ epoch: run.writer_epoch, mode, attempt: (current?.attempt ?? 0) + 1 }));
  }

  const heading = <div className="blackboard-meta">
    <strong>{run.label && run.label !== run.id ? run.label : "当前执行"}</strong>
    <StateBadge state={run.state} />
    <CopyButton className="ref-chip" text={run.id} label="复制执行 ID">{shortID(run.id)}</CopyButton>
  </div>;

  if (terminalTab) {
    return (
      <div className="side-content">
        {heading}
        <div className="flex flex-wrap gap-2">
          <Button disabled={!canWrite || terminalRun} onClick={() => connect("pty.read")}><Cable size={15} /> 只读连接</Button>
          <Button disabled={!canWrite || terminalRun} onClick={() => connect("pty.write")}><TerminalSquare size={15} /> 输入连接</Button>
          {activeSession && <Button variant="ghost" onClick={() => setSession(undefined)}>断开</Button>}
        </div>
        {activeSession && canWrite
          ? <Suspense fallback={<p className="loading">正在加载终端</p>}>
              <RunTerminal key={activeSession.attempt} matter={matter} run={run.id} mode={activeSession.mode} />
            </Suspense>
          : <EmptyState title="终端未连接">请选择读取或输入模式。输入连接需要当前写锁。</EmptyState>}
      </div>
    );
  }

  return (
    <div className="side-content">
      {heading}
      <div className="flex flex-wrap gap-2">
        <Button disabled={!canWrite || terminalRun} onClick={() => setOperation("attach")}><Hand size={15} /> 接管</Button>
        <Button disabled={!canWrite || terminalRun} onClick={() => setOperation("handoff")}><RotateCw size={15} /> 交接</Button>
        <Button disabled={!canWrite || terminalRun} variant="danger" onClick={() => setOperation("cancel")}><Square size={14} /> 取消</Button>
      </div>
      <Feedback message={status} />
      {receipt && (
        <div className="grid gap-2 text-sm">
          <p>Writer Epoch <code>{receipt.writer_epoch}</code></p>
          <p className="mono muted">{receipt.ref_id}</p>
          {!!receipt.dirty_files?.length && (
            <ul className="grid gap-1">
              {receipt.dirty_files.map((file) => <li className="mono" key={file.path}>{file.git_status} · {file.path}</li>)}
            </ul>
          )}
          {receipt.context_pack && <details><summary>交接上下文</summary><pre className="readable-pre">{receipt.context_pack}</pre></details>}
        </div>
      )}
      {operation && (
        <TakeoverForm
          run={run} operation={operation} onClose={() => setOperation(undefined)}
          onSuccess={(result) => {
            onChange(operation, result);
            setSession(undefined);
            setReceipt(result);
            setStatus(operation === "cancel" ? "取消已提交。" : "人工检查点已记录。");
            setOperation(undefined);
          }}
        />
      )}
    </div>
  );
}
