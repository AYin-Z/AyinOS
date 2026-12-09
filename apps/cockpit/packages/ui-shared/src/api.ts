import type {
  AdoptWorktreeRequest, ApprovalItem, AssetNode, BlackboardEntry, EnvoyProfile, EvolutionDigest,
  LensSummary, Matter, MatterTree, PreviewCandidate, Provenance, RunTrace, StartRunReceipt,
  StartRunRequest, TakeoverReceipt, TakeoverRequest, WSTicketRequest,
} from "./models";

export class ApiError extends Error {
  constructor(readonly status: number, message: string) {
    super(message);
    this.name = "ApiError";
  }
}

export function errorText(error: unknown): string {
  if (!(error instanceof ApiError)) return "操作失败，请刷新后核对状态。";
  switch (error.status) {
    case 0: return "连接已中断，请检查 Cockpit 网络连接。";
    case 400: return "服务端拒绝了请求参数，请检查输入。";
    case 401:
    case 403: return "当前会话没有访问权限，请检查登录状态和空间授权。";
    case 404: return "接口尚未接入，或该记录已不可用。";
    case 409: return "状态已变化，或存在待对账操作。请刷新并核对后再操作。";
    case 429: return "请求过于频繁，请稍后再试。";
    default: return error.message;
  }
}

export const authError = (error: unknown) =>
  error instanceof ApiError && (error.status === 401 || error.status === 403);

async function request<T>(path: string, options: { signal?: AbortSignal; body?: object } = {}): Promise<T> {
  const { signal, body } = options;
  let response: Response;
  try {
    response = await fetch(path, {
      method: body === undefined ? "GET" : "POST",
      credentials: "same-origin",
      cache: "no-store",
      redirect: "manual",
      headers: {
        Accept: "application/json",
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal,
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new ApiError(0, "Cockpit is unreachable");
  }
  if (response.type === "opaqueredirect") throw new ApiError(401, "Session redirected");
  if (!response.ok) throw new ApiError(response.status, `请求失败（HTTP ${response.status}）。`);
  if (response.status === 204) return undefined as T;
  if (!response.headers.get("content-type")?.includes("application/json")) {
    throw new ApiError(502, "Cockpit 未返回 JSON 数据。");
  }
  try {
    return await response.json() as T;
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new ApiError(502, "Cockpit 返回了无效的 JSON 数据。");
  }
}

const base = "/api/v1";
const matterPath = (id: string) => `${base}/matters/${encodeURIComponent(id)}`;
const runPath = (id: string) => `${base}/runs/${encodeURIComponent(id)}`;
const get = <T>(path: string, signal?: AbortSignal) => request<T>(path, { signal });
const post = <T>(path: string, body: object, signal?: AbortSignal) => request<T>(path, { body, signal });

export function normalizeMatters(matters: (string | Matter)[] | null | undefined): Matter[] {
  return (matters ?? []).map((item) => typeof item === "string" ? { id: item } : item);
}

export const cockpit = {
  matters: async (signal?: AbortSignal) => {
    const response = await get<{ items?: Matter[] | null; matters: (string | Matter)[] | null }>(`${base}/matters`, signal);
    return normalizeMatters(response.items ?? response.matters);
  },
  envoys: (signal?: AbortSignal) => get<{ envoys: EnvoyProfile[] | null }>(`${base}/envoys`, signal),
  blackboard: (id: string, signal?: AbortSignal) =>
    get<{ entries: BlackboardEntry[] | null }>(`${matterPath(id)}/blackboard`, signal),
  tree: (id: string, signal?: AbortSignal) => get<MatterTree>(`${matterPath(id)}/tree`, signal),
  startRun: (body: StartRunRequest) => post<StartRunReceipt>(`${base}/runs`, body),
  adoptWorktree: (body: AdoptWorktreeRequest) => post<StartRunReceipt>(`${base}/matters/adopt`, body),
  attach: (id: string, body: TakeoverRequest) => post<TakeoverReceipt>(`${runPath(id)}/attach`, body),
  handoff: (id: string, body: TakeoverRequest) => post<TakeoverReceipt>(`${runPath(id)}/handoff`, body),
  cancel: (id: string, reason: string) => post<{ run_ids: string[] }>(`${runPath(id)}/cancel`, { reason }),
  ticket: (body: WSTicketRequest, signal: AbortSignal) =>
    post<{ ticket: string }>(`${base}/ws-ticket`, body, signal),
  eventsPath: (matter: string, run: string) =>
    `${base}/stream?${new URLSearchParams({ matter_id: matter, run_id: run })}`,
  ptyPath: (run: string) => `${runPath(run)}/pty`,
  trace: (id: string, signal?: AbortSignal) => get<RunTrace>(`${runPath(id)}/trace`, signal),
  provenance: (id: string, signal?: AbortSignal) =>
    get<Provenance>(`${base}/strata/provenance/${encodeURIComponent(id)}`, signal),
  approvals: (signal?: AbortSignal) => get<{ approvals: ApprovalItem[] | null }>(`${base}/approvals?state=pending`, signal),
  decide: (approval: ApprovalItem, decision: "approve" | "reject") => {
    if (approval.level !== 2 && approval.level !== "L2") throw new ApiError(403, "仅接受 L2 决策");
    return post<void>(`${base}/approvals/${encodeURIComponent(approval.approval_id)}/decide`, {
      approval_id: approval.approval_id,
      action_digest: approval.action_digest,
      decision,
    });
  },
  digest: (signal?: AbortSignal) => get<EvolutionDigest>(`${base}/evolutions/daily-digest`, signal),
  rollback: (id: string) => post<void>(`${base}/evolutions/${encodeURIComponent(id)}/rollback`, {}),
  previews: (signal?: AbortSignal) => get<{ candidates: PreviewCandidate[] | null }>(`${base}/previews`, signal),
  decidePreview: (id: string, decision: "adopt" | "discard") =>
    post<void>(`${runPath(id)}/preview/decide`, { decision }),
  lens: (signal?: AbortSignal) => get<LensSummary>(`${base}/lens/summary`, signal),
  assets: (signal?: AbortSignal) => get<{ nodes: AssetNode[] | null }>(`${base}/assets/nodes`, signal),
};

export function ticketSocket(path: string, ticket: string): WebSocket {
  const url = new URL(path, location.origin);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  url.searchParams.set("ticket", ticket);
  return new WebSocket(url);
}

function externalHttps(value: string): URL | undefined {
  try {
    const url = new URL(value);
    if (url.protocol === "https:" && !url.username && !url.password && url.origin !== location.origin) return url;
  } catch {
    return undefined;
  }
  return undefined;
}

export function previewURL(candidate: PreviewCandidate): string | undefined {
  const url = externalHttps(candidate.navigation_url);
  const label = candidate.preview_id ?? candidate.run_id;
  if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label)) return undefined;
  if (url?.hostname !== location.hostname && url?.hostname.startsWith(`${label}.preview.`)) return url.href;
  return undefined;
}

export function forgeURL(value: string): string | undefined {
  const url = externalHttps(value);
  if (url && url.hostname !== location.hostname && !url.hostname.split(".").includes("preview")) return url.href;
  return undefined;
}
