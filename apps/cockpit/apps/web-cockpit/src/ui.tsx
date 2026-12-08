import { EmptyState, errorText } from "@ayinos/ui-shared";
import { AlertCircle, LoaderCircle } from "lucide-react";
import type { ReactNode } from "react";

export function QueryState({
  query, children, unavailable = "暂不可用",
}: {
  query: { isPending: boolean; error: unknown };
  children: ReactNode;
  unavailable?: string;
}) {
  if (query.error) return <EmptyState title={unavailable}>{errorText(query.error)}</EmptyState>;
  if (query.isPending) return <p className="loading" role="status"><LoaderCircle size={15} /> 正在读取</p>;
  return children;
}

export function Feedback({ error, message }: { error?: unknown; message?: string }) {
  if (!error && !message) return null;
  return (
    <p className={`feedback ${error ? "feedback-error" : ""}`} role={error ? "alert" : "status"}>
      {error ? <><AlertCircle size={16} /> {errorText(error)}</> : message}
    </p>
  );
}
