"""ARTEX-style stateless single-shot LLM Planner for ayin-forge.

Reads ONLY the compressed dual-graph snapshot (domain coverage, milestone digests,
active intents, latest verified facts, and the triggering event) — never raw logs —
and emits a strictly schema-validated Graph Mutation Patch:
- Dynamically decompose new goals or split blocked intents into sub-intents
- Refine priorities (P1..P9), worker assignments, or prompt templates
- Attach violet Hint nodes / distilled Facts to guide downstream workers
"""

from __future__ import annotations

import json
import shutil
import subprocess
import tempfile
from pathlib import Path
from typing import Any

from store import ForgeStore

PLANNER_MUTATION_SCHEMA: dict[str, Any] = {
    "type": "object",
    "additionalProperties": False,
    "required": ["replan_note", "new_intents", "update_intents", "requeue_intents", "new_facts"],
    "properties": {
        "replan_note": {"type": "string"},
        "new_intents": {
            "type": "array",
            "maxItems": 4,
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": [
                    "id",
                    "domain_id",
                    "milestone",
                    "title",
                    "goal",
                    "acceptance",
                    "depends_on",
                    "parent_intent_id",
                    "worker_kind",
                    "priority",
                    "prompt_template",
                    "verify_cmd",
                ],
                "properties": {
                    "id": {"type": "string"},
                    "domain_id": {"type": "string", "enum": ["D0", "D1", "D2", "D3", "D4", "D5"]},
                    "milestone": {"type": "string", "enum": ["M0", "M1", "M2", "M3", "M4", "M5"]},
                    "title": {"type": "string"},
                    "goal": {"type": "string"},
                    "acceptance": {"type": "array", "items": {"type": "string"}},
                    "depends_on": {"type": "array", "items": {"type": "string"}},
                    "parent_intent_id": {"type": "string"},
                    "worker_kind": {"type": "string", "enum": ["codex", "dsh"]},
                    "priority": {"type": "integer", "minimum": 1, "maximum": 9},
                    "prompt_template": {"type": "string"},
                    "verify_cmd": {"type": "string"},
                },
            },
        },
        "update_intents": {
            "type": "array",
            "maxItems": 6,
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["id", "priority", "worker_kind", "prompt_append"],
                "properties": {
                    "id": {"type": "string"},
                    "priority": {"type": "integer", "minimum": 1, "maximum": 9},
                    "worker_kind": {"type": "string", "enum": ["codex", "dsh", ""]},
                    "prompt_append": {"type": "string"},
                },
            },
        },
        "requeue_intents": {
            "type": "array",
            "maxItems": 3,
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["id", "reason", "reset_retries"],
                "properties": {
                    "id": {"type": "string"},
                    "reason": {"type": "string"},
                    "reset_retries": {"type": "boolean"},
                },
            },
        },
        "new_facts": {
            "type": "array",
            "maxItems": 4,
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["intent_id", "domain_id", "fact_type", "title", "body", "evidence_ref"],
                "properties": {
                    "intent_id": {"type": "string"},
                    "domain_id": {"type": "string"},
                    "fact_type": {"type": "string", "enum": ["hint", "decision", "artifact", "blocker"]},
                    "title": {"type": "string"},
                    "body": {"type": "string"},
                    "evidence_ref": {"type": "string"},
                },
            },
        },
    },
}


def build_planner_packet(store: ForgeStore, trigger_event: str) -> dict[str, Any]:
    """Build ultra-compact (<4 KB typical) dual-graph packet for stateless planning."""
    snap = store.get_snapshot()
    return {
        "trigger_event": trigger_event,
        "repo_head": f"{snap['repo']['branch']}@{snap['repo']['head_short']}",
        "target_milestone": snap["autopilot"]["target_milestone"],
        "domains": [
            {
                "id": d["id"],
                "name": d["name"],
                "progress": f"{d['counts']['verified']}/{d['counts']['total']}",
                "real_files": d.get("real_coverage", {}).get("total_files", 0),
                "test_files": d.get("real_coverage", {}).get("test_files", 0),
            }
            for d in snap["domains"]
        ],
        "digests": [
            {"milestone": dg["milestone"], "title": dg["title"], "summary": dg["summary"]}
            for dg in snap.get("digests", [])
        ],
        "active_and_pending_intents": [
            {
                "id": i["id"],
                "domain_id": i["domain_id"],
                "milestone": i["milestone"],
                "priority": i.get("priority", 5),
                "status": i["status"],
                "worker_kind": i["worker_kind"],
                "title": i["title"],
                "depends_on": i["depends_on"],
                "last_error": (i.get("last_error") or "")[:300],
            }
            for i in snap["intents"]
            if i["status"] != "verified"
        ],
        "recent_facts": [
            {
                "id": f["id"],
                "intent_id": f["intent_id"],
                "type": f["fact_type"],
                "title": f["title"],
                "body": f["body"][:220],
            }
            for f in snap["recent_facts"][:10]
        ],
    }


def apply_planner_mutation(store: ForgeStore, mutation: dict[str, Any]) -> dict[str, Any]:
    """Safely apply a validated PlannerMutation JSON patch to ForgeStore with structural guardrails."""
    added_intents: list[str] = []
    updated_intents: list[str] = []
    requeued_intents: list[str] = []
    added_facts: list[str] = []
    skipped: list[str] = []

    snap_intents = store.get_snapshot(include_fs_scan=False, include_git_info=False)["intents"]
    intent_by_id = {str(i["id"]): i for i in snap_intents}
    existing_ids = set(intent_by_id.keys())
    planner_children_count: dict[str, int] = {}
    for item in snap_intents:
        pid = str(item.get("parent_intent_id") or "")
        if pid and item.get("origin") == "planner":
            planner_children_count[pid] = planner_children_count.get(pid, 0) + 1

    reverify_keywords = ("重验父意图", "重新验收父意图", "重跑父意图", "reverify parent", "re-verify parent")

    for ni in mutation.get("new_intents", []):
        iid = str(ni["id"]).strip()
        if not iid or iid in existing_ids:
            skipped.append(f"skip-existing:{iid}")
            continue

        parent_id = str(ni.get("parent_intent_id") or "").strip()
        title_str = str(ni.get("title") or "").strip()
        goal_str = str(ni.get("goal") or "").strip()
        verify_cmd = str(ni.get("verify_cmd") or "").strip()

        if parent_id:
            parent_item = intent_by_id.get(parent_id)
            if parent_item is None:
                skipped.append(f"skip-unknown-parent:{iid}:{parent_id}")
                continue
            # Guardrail 1: Enforce max nesting depth <= 1 (no sub-intent of a sub-intent)
            if str(parent_item.get("parent_intent_id") or "").strip():
                skipped.append(f"skip-depth-limit:{iid}")
                continue
            # Guardrail 2: Cap planner-spawned children per parent at 2
            if planner_children_count.get(parent_id, 0) >= 2:
                skipped.append(f"skip-subintent-cap:{iid}:{parent_id}")
                continue
            # Guardrail 3: Reject pure "re-verify parent" busywork (Autopilot does this deterministically on main)
            combined_text = (title_str + " " + goal_str).lower()
            if any(kw in combined_text for kw in reverify_keywords):
                skipped.append(f"skip-reverify-noop:{iid}")
                continue
            # Guardrail 4: Mandatory verify_cmd inheritance so repair sub-intents can never false-pass without tests!
            if not verify_cmd:
                verify_cmd = str(parent_item.get("verify_cmd") or "").strip()

        deps = [d for d in ni.get("depends_on", []) if d in existing_ids or d in added_intents]
        try:
            detail = store.upsert_intent(
                intent_id=iid,
                domain_id=str(ni["domain_id"]),
                milestone=str(ni["milestone"]),
                title=title_str,
                goal=goal_str,
                acceptance=[str(x) for x in ni.get("acceptance", [])],
                depends_on=deps,
                worker_kind=str(ni.get("worker_kind") or "codex"),
                priority=int(ni.get("priority", 6)),
                parent_intent_id=parent_id,
                origin="planner",
                prompt_template=str(ni.get("prompt_template") or ""),
                verify_cmd=verify_cmd,
            )
            existing_ids.add(iid)
            intent_by_id[iid] = detail
            if parent_id:
                planner_children_count[parent_id] = planner_children_count.get(parent_id, 0) + 1
            added_intents.append(iid)
        except ValueError as exc:
            skipped.append(f"reject:{iid}:{exc}")

    for ui in mutation.get("update_intents", []):
        iid = str(ui["id"]).strip()
        if iid not in existing_ids:
            continue
        try:
            store.patch_intent_plan(
                iid,
                priority=int(ui["priority"]),
                worker_kind=str(ui.get("worker_kind") or ""),
                prompt_append=str(ui.get("prompt_append") or ""),
            )
            updated_intents.append(iid)
        except (KeyError, ValueError) as exc:
            skipped.append(f"update-err:{iid}:{exc}")

    for rq in mutation.get("requeue_intents", []):
        iid = str(rq.get("id") or "").strip()
        item = intent_by_id.get(iid)
        if not item or item.get("status") not in ("blocked", "failed"):
            skipped.append(f"skip-requeue:{iid}")
            continue
        # Circuit breaker: prevent infinite Planner requeue loops on the same intent (cap total runs at 5)
        total_runs = store.count_intent_runs(iid)
        if total_runs >= 5:
            skipped.append(f"skip-requeue-cap:{iid}:runs={total_runs}")
            continue
        try:
            # Auto-escalate codex model to gpt-6.2-astra when Planner requeues a previously failed fast-model intent
            escalate = "gpt-6.2-astra" if item.get("worker_kind") == "codex" else ""
            store.requeue_intent(
                iid,
                reset_retries=bool(rq.get("reset_retries", True)),
                reason=str(rq.get("reason") or ""),
                escalate_model=escalate,
            )
            requeued_intents.append(iid)
        except (KeyError, ValueError) as exc:
            skipped.append(f"requeue-err:{iid}:{exc}")

    for nf in mutation.get("new_facts", []):
        title = str(nf["title"]).strip()
        body = str(nf["body"]).strip()
        if not title or not body:
            continue
        fact = store.record_fact(
            title=title,
            body=body,
            fact_type=str(nf["fact_type"]),
            intent_id=str(nf.get("intent_id") or ""),
            domain_id=str(nf.get("domain_id") or ""),
            evidence_ref=str(nf.get("evidence_ref") or ""),
        )
        added_facts.append(str(fact["id"]))

    note = str(mutation.get("replan_note") or "Planner tick completed")
    return {
        "replan_note": note,
        "added_intents": added_intents,
        "updated_intents": updated_intents,
        "requeued_intents": requeued_intents,
        "added_facts": added_facts,
        "skipped": skipped,
    }


def run_stateless_planner_tick(
    store: ForgeStore,
    trigger_event: str,
    *,
    model: str = "gpt-6.1-terra",
    timeout_sec: int = 90,
) -> dict[str, Any]:
    """Execute one stateless read-only LLM Planner tick and apply its validated graph mutation."""
    packet = build_planner_packet(store, trigger_event)
    prompt = (
        "你是 Ayin Forge 的无状态事件驱动规划器（ARTEX 风格 Stateless Planner）。\n"
        "请阅读下方压缩后的双图状态快照（施工域覆盖实况 + 已完成摘要 + 活跃意图 + 最新事实 + 触发事件），"
        "决定是否需要对意图图谱做最小、高价值的动态自组织调整：\n"
        "1. 若当前意图已清晰可执行，不要无故增生冗余节点（new_intents 与 requeue_intents 留空数组即可）；\n"
        "2. 编排器确定性能力说明（不要重复劳动）：\n"
        "   - 任何子意图合入 main 后，Autopilot 会**自动**在主干重跑受阻父意图的 verify_cmd 并在通过后自动转绿解锁下游——**严禁**派生“重验父意图”类空转子意图！\n"
        "   - 验收前 Autopilot 会在宿主侧**自动**对变更的 Go 模块执行 `go mod tidy` 补齐 `go.sum`，不要为了 `go.sum` 单独派生子意图；\n"
        "   - 重试时 Worktree 会自动 rebase 到最新 main，并禁止并发代码意图修改 `CHANGELOG.md` / `docs/project/status.md`。\n"
        "3. 若某个意图失败/阻塞：优先使用 `update_intents`（写精准可执行的 `prompt_append`）+ `requeue_intents` 恢复原意图，而不是无谓克隆相似子意图；"
        "仅当原意图确实需要拆分为多个独立模块时才用 `new_intents`（最大嵌套深度 1，每父最多 2 个子意图，且必须携带或继承真实 `verify_cmd`）；\n"
        "4. 遵循“先干净做完业务闭环（M2-M3），M4 再统一做安全对抗加固”的原则，绝不往 M2/M3 塞繁琐安全补丁。\n"
        "严格仅按 JSON Schema 输出。\n\n"
        + json.dumps(packet, ensure_ascii=False, indent=2)
    )

    codex_bin = shutil.which("codex") or "/home/ayin/.local/bin/codex"
    with tempfile.TemporaryDirectory() as tmp:
        schema_path = Path(tmp) / "schema.json"
        out_path = Path(tmp) / "mutation.json"
        schema_path.write_text(json.dumps(PLANNER_MUTATION_SCHEMA), encoding="utf-8")

        cmd = [
            codex_bin,
            "exec",
            "--ignore-user-config",
            "--ephemeral",
            "-s",
            "read-only",
            "-C",
            str(store.repo_path),
            "-m",
            model,
            "--output-schema",
            str(schema_path),
            "-o",
            str(out_path),
            "-",
        ]
        proc = subprocess.run(
            cmd,
            input=prompt,
            capture_output=True,
            text=True,
            timeout=timeout_sec,
            check=False,
        )
        if proc.returncode != 0 or not out_path.exists():
            return {
                "ok": False,
                "error": f"Planner tick failed (exit {proc.returncode}): {(proc.stderr or proc.stdout)[-400:]}",
            }
        mutation = json.loads(out_path.read_text(encoding="utf-8"))

    applied = apply_planner_mutation(store, mutation)
    applied["ok"] = True
    return applied
