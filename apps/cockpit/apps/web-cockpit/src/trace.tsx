import { Button, CopyButton, Drawer, EmptyState, cockpit, shortID } from "@ayinos/ui-shared";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { QueryState } from "./ui";

export function TraceDrawer({ run, onClose }: { run: string; onClose: () => void }) {
  const [ref, setRef] = useState("");
  const trace = useQuery({
    queryKey: ["trace", run], queryFn: ({ signal }) => cockpit.trace(run, signal),
  });
  const provenance = useQuery({
    queryKey: ["provenance", ref], queryFn: ({ signal }) => cockpit.provenance(ref, signal), enabled: !!ref,
  });

  return (
    <Drawer title="Trace / 溯源" onClose={onClose}>
      <CopyButton className="ref-chip" text={run} label="复制执行 ID">{shortID(run)}</CopyButton>
      <QueryState query={trace} unavailable="Trace 暂不可用">
        {trace.data?.events?.length ? (
          <ol className="event-list">
            {trace.data.events.map((event) => (
              <li key={event.id}>
                <strong>{event.type}</strong>
                {event.at && <time className="mono muted" dateTime={event.at}>{event.at}</time>}
                <p>{event.summary}</p>
                {event.provenance_id && <Button onClick={() => setRef(event.provenance_id ?? "")}>查看来源</Button>}
              </li>
            ))}
          </ol>
        ) : <EmptyState title="暂无 Trace 事件" />}
      </QueryState>

      <form className="form" onSubmit={(event) => {
        event.preventDefault();
        setRef(String(new FormData(event.currentTarget).get("ref")).trim());
      }}>
        <label>溯源引用 ID<input name="ref" required maxLength={300} placeholder="输入引用 ID" /></label>
        <Button type="submit">查询来源</Button>
      </form>
      {ref && (
        <QueryState query={provenance} unavailable="来源暂不可用">
          <dl className="metadata">
            <dt>引用 ID</dt><dd className="mono">{provenance.data?.id}</dd>
            <dt>摘要</dt><dd>{provenance.data?.summary || "—"}</dd>
            <dt>上游引用</dt>
            <dd className="flex flex-wrap gap-2">
              {provenance.data?.source_refs?.map((id) => (
                <Button key={id} className="mono" onClick={() => setRef(id)}>{id}</Button>
              )) ?? "—"}
            </dd>
            <dt>前一版本</dt><dd>{provenance.data?.supersedes_ref
              ? <Button onClick={() => setRef(provenance.data?.supersedes_ref ?? "")}>{provenance.data.supersedes_ref}</Button>
              : "—"}</dd>
          </dl>
        </QueryState>
      )}
    </Drawer>
  );
}
