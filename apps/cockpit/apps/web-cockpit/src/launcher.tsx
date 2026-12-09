import { Button, Drawer, cockpit, envoyTitle, humanTitle } from "@ayinos/ui-shared";
import type { EnvoyProfile, Matter, StartRunReceipt, StartRunRequest } from "@ayinos/ui-shared";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import type { FormEvent } from "react";
import { Feedback } from "./ui";

export function singleAgentRun(goal: string, model?: string): StartRunRequest {
  return {
    strategy: "single_agent",
    plan: { goal, ...(model ? { single: { model } } : {}) },
  };
}

export function Launcher({ mode, matter, envoy, envoys, onClose, onStarted }: {
  mode: "run" | "adopt" | "execute";
  matter?: Matter;
  envoy?: EnvoyProfile;
  envoys: EnvoyProfile[];
  onClose: () => void;
  onStarted: (result: StartRunReceipt, goal: string, title?: string, envoy?: string) => void;
}) {
  const adopt = mode === "adopt";
  const [strategy, setStrategy] = useState<StartRunRequest["strategy"]>("single_agent");
  const [adoptEnvoy, setAdoptEnvoy] = useState(envoy?.persona.id ?? "");
  const mutation = useMutation({
    mutationFn: (form: FormData) => {
      const goal = String(form.get("goal") ?? "").trim();
      const selected = adopt ? envoys.find((profile) => profile.persona.id === adoptEnvoy) : envoy;
      const model = selected?.persona.default_model_route;
      const request = singleAgentRun(goal, adopt ? model : undefined);
      if (!adopt && selected) request.target_envoy = selected.persona.id;
      const title = String(form.get("title") ?? "").trim();
      if (title) request.title = title;
      if (strategy === "supervisor_dag") {
        const goals = String(form.get("steps") ?? "").split("\n").map((line) => line.trim()).filter(Boolean);
        request.strategy = strategy;
        request.plan.dag = { nodes: goals.map((step, index) => ({
          id: `step-${index + 1}`, goal: step, ...(model ? { worker: { model } } : {}),
          ...(index ? { depends_on: [`step-${index}`] } : {}),
        })) };
      }
      if (adopt) {
        return cockpit.adoptWorktree({ ...request, repo_path: String(form.get("repo") ?? "").trim(), target_envoy: adoptEnvoy });
      }
      return cockpit.startRun({ ...request, ...(matter ? { matter_id: matter.id } : {}) });
    },
    onSuccess: (result, form) => {
      const name = adopt ? envoys.find(({ persona }) => persona.id === adoptEnvoy)?.persona.display_name : envoy?.persona.display_name;
      onStarted(result, String(form.get("goal")).trim(), String(form.get("title") ?? "").trim(),
        !adopt && strategy === "single_agent" ? name ?? "秘书" : undefined);
      onClose();
    },
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (mutation.isPending) return;
    const data = new FormData(event.currentTarget);
    if (String(data.get("goal")).trim() &&
      (strategy !== "supervisor_dag" || String(data.get("steps")).trim())) mutation.mutate(data);
  }

  return (
    <Drawer modal title={adopt ? "纳入工作树" : mode === "execute" ? "新建执行" : "新建对话"} onClose={() => { if (!mutation.isPending) onClose(); }}>
      <form className="form" onSubmit={submit}>
        {adopt ? (
          <>
            <label>工作树绝对路径<input name="repo" required placeholder="/path/to/worktree" pattern="/.*" /></label>
            <label>目标 Envoy
              <select required value={adoptEnvoy} onChange={(event) => setAdoptEnvoy(event.target.value)}>
                <option value="">选择参谋</option>
                {envoys.map(({ persona }) => <option key={persona.id} value={persona.id}>{envoyTitle(persona.display_name)}</option>)}
              </select>
            </label>
          </>
        ) : matter ? <p className="muted">{humanTitle(matter)}</p> : null}
        {(adopt || !matter) && <label>事项名称（可选）<input name="title" maxLength={160} /></label>}
        <label>{mode === "run" ? "第一条消息" : "目标"}<textarea name="goal" required rows={3} maxLength={4000} /></label>
        <label>策略
          <select value={strategy} onChange={(event) => setStrategy(event.target.value === "supervisor_dag" ? "supervisor_dag" : "single_agent")}>
            <option value="single_agent">单参谋</option><option value="supervisor_dag">Supervisor DAG</option>
          </select>
        </label>
        {strategy === "supervisor_dag" && (
          <label>按执行顺序填写步骤，每行一个目标<textarea name="steps" required rows={4} maxLength={4000} /></label>
        )}
        <Feedback error={mutation.error} />
        <Button type="submit" variant="primary" disabled={mutation.isPending || (adopt && !adoptEnvoy)}>
          {mutation.isPending ? "正在提交…" : adopt ? "纳入并启动" : mode === "run" ? "发送" : "启动执行"}
        </Button>
      </form>
    </Drawer>
  );
}
