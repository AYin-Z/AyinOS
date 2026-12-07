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
    "required": ["replan_note", "new_intents", "update_intents", "new_facts"],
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
    """Safely apply a validated PlannerMutation JSON patch to ForgeStore."""
    added_intents: list[str] = []
    updated_intents: list[str] = []
    added_facts: list[str] = []
    skipped: list[str] = []

    existing_ids = {i["id"] for i in store.get_snapshot()["intents"]}

    for ni in mutation.get("new_intents", []):
        iid = str(ni["id"]).strip()
        if not iid or iid in existing_ids:
            skipped.append(f"skip-existing:{iid}")
            continue
        deps = [d for d in ni.get("depends_on", []) if d in existing_ids or d in added_intents]
        try:
            store.upsert_intent(
                intent_id=iid,
                domain_id=str(ni["domain_id"]),
                milestone=str(ni["milestone"]),
                title=str(ni["title"]),
                goal=str(ni["goal"]),
                acceptance=[str(x) for x in ni.get("acceptance", [])],
                depends_on=deps,
                worker_kind=str(ni.get("worker_kind") or "codex"),
                priority=int(ni.get("priority", 6)),
                parent_intent_id=str(ni.get("parent_intent_id") or ""),
                origin="planner",
                prompt_template=str(ni.get("prompt_template") or ""),
                verify_cmd=str(ni.get("verify_cmd") or ""),
            )
            existing_ids.add(iid)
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
        "1. 若当前意图已清晰可执行，不要无故增生冗余节点（new_intents 留空数组即可）；\n"
        "2. 若某个意图失败/阻塞、目标过大需拆分为零文件冲突的并行子意图、或用户注入了新维护/开发目标，"
        "请用 `new_intents` 动态派生清晰的子意图（填写 `parent_intent_id` 与精准 `depends_on`）并用 `new_facts`（`fact_type='hint'`）给出关键避坑提示；\n"
        "3. 遵循“先干净做完业务闭环（M2-M3），M4 再统一做安全对抗加固”的原则，绝不往 M2/M3 塞繁琐安全补丁。\n"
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
