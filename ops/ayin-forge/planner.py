"""ARTEX-style stateless single-shot LLM Planner for ayin-forge.

Reads ONLY the compressed dual-graph snapshot (domain coverage, milestone digests,
active intents, latest verified facts, and the triggering event) — never raw logs —
and emits a strictly schema-validated Graph Mutation Patch:
- Dynamically decompose new goals or split blocked intents into sub-intents
- Refine priorities (P1..P9), worker assignments, or prompt templates
- Attach violet Hint nodes / distilled Facts to guide downstream workers
"""

from __future__ import annotations

import hashlib
import json
import sqlite3
import shutil
import subprocess
import tempfile
from pathlib import Path
from typing import Any

from sanitization import redact_trace
from store import ForgeStore, in_scope, utc_now_iso

def _object(properties: dict[str, Any]) -> dict[str, Any]:
    return {"type": "object", "additionalProperties": False, "properties": properties,
            "required": list(properties)}


_STRING = {"type": "string"}
_STRINGS = {"type": "array", "items": _STRING}
_CHILD = {"id": _STRING, "parent_intent_id": _STRING, "title": _STRING, "goal": _STRING,
          "acceptance": _STRINGS, "depends_on": _STRINGS, "worker_kind": {"enum": ["codex", "dsh"], "type": "string"},
          "priority": {"type": "integer", "minimum": 1, "maximum": 9}, "prompt_template": _STRING}
_OPERATIONS = {
    "decompose_intents": (_object({**_CHILD, "scopes": _STRINGS, "gate_id": _STRING}), 4),
    "repair_intents": (_object(_CHILD), 2),
    "update_intents": (_object({"id": _STRING, "priority": _CHILD["priority"],
                               "worker_kind": _STRING, "prompt_append": _STRING}), 6),
    "requeue_intents": (_object({"id": _STRING, "reason": _STRING, "reset_retries": {"type": "boolean"}}), 3),
    "supersede_intents": (_object({"id": _STRING, "replacement_id": _STRING, "reason": _STRING}), 3),
    "new_facts": (_object({key: _STRING for key in (
        "intent_id", "domain_id", "fact_type", "title", "body", "evidence_ref")}), 4),
}
PLANNER_MUTATION_SCHEMA = _object({
    "replan_note": _STRING, "target_root_id": _STRING,
    **{key: {"type": "array", "items": schema, "maxItems": limit}
       for key, (schema, limit) in _OPERATIONS.items()},
})


def _validate(value: Any, schema: dict[str, Any], *, partial: bool = False) -> None:
    kind = schema["type"]
    if type(value) is not {"object": dict, "array": list, "string": str, "integer": int, "boolean": bool}[kind]:
        raise ValueError("Invalid Planner field type")
    if kind == "object":
        properties = schema["properties"]
        if set(value) - properties.keys() or (not partial and properties.keys() - value.keys()):
            raise ValueError("Invalid Planner operation fields")
        for key, item in value.items():
            _validate(item, properties[key], partial=True)
    elif kind == "array":
        if len(value) > schema.get("maxItems", len(value)):
            raise ValueError("Planner operation limit exceeded")
        for item in value:
            _validate(item, schema["items"], partial=True)
    elif "enum" in schema and value not in schema["enum"]:
        raise ValueError("Invalid Planner field value")
    elif kind == "integer" and not schema.get("minimum", value) <= value <= schema.get("maximum", value):
        raise ValueError("Planner integer outside allowed range")


def build_planner_packet(store: ForgeStore, trigger_event: str) -> dict[str, Any]:
    """Build ultra-compact (<4 KB typical) dual-graph packet for stateless planning."""
    snap = store.get_snapshot()
    return {
        "trigger_event": trigger_event,
        "graph_revision": snap["graph_revision"],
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
                "stage_id": i["stage_id"],
                "relation_kind": i["relation_kind"],
                "parent_intent_id": i["parent_intent_id"],
                "scopes": i["scopes"],
                "gate_id": i["gate_id"],
                "candidate_sha": i["candidate_sha"],
                "priority": i.get("priority", 5),
                "status": i["status"],
                "worker_kind": i["worker_kind"],
                "title": i["title"],
                "depends_on": i["depends_on"],
                "last_error": redact_trace(i.get("last_error") or "")[:300],
            }
            for i in snap["intents"]
            if i["status"] != "verified"
        ],
        "recent_facts": [
            {
                "id": f["id"],
                "intent_id": f["intent_id"],
                "type": f["fact_type"],
                "title": redact_trace(f["title"]),
                "body": redact_trace(f["body"])[:220],
            }
            for f in (snap["active_blockers"] + [f for f in snap["recent_facts"]
                      if f["fact_type"] != "blocker" and f["lifecycle"] == "active"])[:10]
        ],
    }


def _record_fact(store: ForgeStore, conn: sqlite3.Connection, fact: dict[str, str], domain: str) -> str:
    iid = fact["intent_id"]
    kind = fact["fact_type"]
    title, body = fact["title"].strip(), fact["body"].strip()
    if kind not in ("hint", "decision", "artifact", "blocker") or not title or not body:
        raise ValueError("Invalid Planner fact")
    return store._insert_fact(conn, title=title, body=body, fact_type=kind, intent_id=iid,
                              domain_id=domain, evidence_ref=fact.get("evidence_ref", ""))["id"]


_NARROWER_GATES = {
    "go_all": {"go_axis", "go_strata", "go_strata_lens", "go_web_lens"},
    "go_strata_lens": {"go_strata"},
    "go_resilience_and_repo": {"go_all", "go_axis", "go_strata", "go_strata_lens", "go_web_lens", "repo_checks"},
}


def apply_planner_mutation(
    store: ForgeStore, mutation: dict[str, Any], *, event_id: str | None = None,
    expected_graph_revision: int | None = None, target_root_id: str | None = None,
    generation: int | None = None,
) -> dict[str, Any]:
    """Serialize Planner operations, rolling back all writes on any invalid operation."""
    mutation = dict(mutation)
    event_id = event_id or mutation.pop("event_id", None)
    has_patch_rev = "expected_graph_revision" in mutation
    patch_rev = mutation.pop("expected_graph_revision", None)
    if expected_graph_revision is not None:
        if has_patch_rev and patch_rev != expected_graph_revision:
            raise ValueError("Patch expected_graph_revision conflicts with caller precondition")
    else:
        expected_graph_revision = patch_rev
    event_id = event_id or hashlib.sha256(json.dumps(mutation, sort_keys=True).encode()).hexdigest()
    now = utc_now_iso()
    result: dict[str, Any] = {"replan_note": mutation.get("replan_note", ""), "added_intents": [],
                             "updated_intents": [], "requeued_intents": [], "superseded_intents": [], "added_facts": []}
    try:
        with store._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            prior = conn.execute("SELECT result_json FROM planner_patches WHERE event_id=?", (event_id,)).fetchone()
            if prior:
                return json.loads(prior[0])
            _validate(mutation, PLANNER_MUTATION_SCHEMA, partial=True)
            state = conn.execute("SELECT * FROM autopilot_state WHERE id=1").fetchone()
            revision = state["graph_revision"]
            if generation is not None and (state["generation"] != generation or state["desired_state"] != "running"):
                raise ValueError("Daemon no longer owns planning")
            if expected_graph_revision is not None and expected_graph_revision != revision:
                raise ValueError("Stale graph revision")
            intents = {r["id"]: dict(r) for r in conn.execute("SELECT * FROM intents")}
            deps: dict[str, set[str]] = {iid: set() for iid in intents}
            scopes: dict[str, list[str]] = {iid: [] for iid in intents}
            for iid, dep in conn.execute("SELECT * FROM intent_deps"):
                deps[iid].add(dep)
            for iid, path in conn.execute("SELECT * FROM intent_scopes"):
                scopes[iid].append(path)
            target = target_root_id or mutation.get("target_root_id", "")
            touched: set[str] = set()

            def existing(iid: str) -> dict[str, Any]:
                if iid not in intents:
                    raise ValueError("Unknown Planner intent endpoint")
                return intents[iid]

            for operation, relation in (("decompose_intents", "subtask"), ("repair_intents", "repair")):
                for child in mutation.get(operation, []):
                    iid, parent_id = child["id"], child["parent_intent_id"]
                    parent = existing(parent_id)
                    if not iid.strip() or iid in intents or parent["parent_intent_id"] or parent["active_run_id"]:
                        raise ValueError("Invalid Planner child or parent")
                    siblings = [item for item in intents.values()
                                if item["parent_intent_id"] == parent_id and item["relation_kind"] == relation]
                    if len(siblings) >= 2:
                        raise ValueError("Child count or relation limit exceeded")
                    gate = child.get("gate_id") or parent["gate_id"]
                    commands = store.require_gate(gate)
                    parent_commands = store.require_gate(parent["gate_id"])
                    if (gate != parent["gate_id"] and gate not in _NARROWER_GATES.get(parent["gate_id"], set())
                            and not set(commands) <= set(parent_commands)):
                        raise ValueError("Subtask gate must inherit or narrow parent gate")
                    if relation == "repair":
                        if parent["status"] not in ("failed", "blocked"):
                            raise ValueError("Repair requires a failed or blocked parent")
                        base = parent["candidate_sha"]
                        parent_base = parent["candidate_base_sha"] or parent["base_commit"]
                        if not re_full_sha(base) or (base == parent_base and not parent["aggregate_child_id"]):
                            raise ValueError("Repair requires a frozen parent candidate")
                        paths = scopes[parent_id]
                        if any(item["status"] not in ("verified", "superseded") for item in siblings):
                            raise ValueError("Repair already pending")
                    else:
                        if parent["status"] not in ("queued", "ready", "failed", "blocked", "decomposed"):
                            raise ValueError("Parent cannot be decomposed")
                        base = parent["frozen_base_sha"]
                        if not base:
                            ref = f"refs/heads/{state['target_branch']}"
                            proc = subprocess.run(["git", "-C", str(store.repo_path), "rev-parse", "--verify", ref],
                                                  capture_output=True, text=True, check=False)
                            base = proc.stdout.strip() if proc.returncode == 0 else ""
                        paths = sorted({store.normalize_intent_scope(path) for path in child.get("scopes", [])})
                        if any(in_scope(path, scopes[sib["id"]]) or any(
                            in_scope(other, [path]) for other in scopes[sib["id"]])
                               for path in paths for sib in siblings if sib["status"] != "superseded"):
                            raise ValueError("Overlapping sibling scopes")
                        conn.execute("UPDATE intents SET status='decomposed',frozen_base_sha=?,updated_at=? WHERE id=?",
                                     (base, now, parent_id))
                        parent["status"], parent["frozen_base_sha"] = "decomposed", base
                    if not paths or not all(in_scope(path, scopes[parent_id]) for path in paths):
                        raise ValueError("Child scopes must be a nonempty subset of parent scopes")
                    conn.execute("""INSERT INTO intents (id,domain_id,milestone,stage_id,title,goal,acceptance_json,
                        worker_kind,priority,parent_intent_id,relation_kind,origin,prompt_template,gate_id,
                        frozen_base_sha,created_at,updated_at)
                        VALUES (?,?,?,?,?,?,?,?,?,?,?,'planner',?,?,?,?,?)""",
                        (iid,parent["domain_id"],parent["stage_id"],parent["stage_id"],child["title"],child["goal"],
                         json.dumps(child.get("acceptance", []), ensure_ascii=False), child.get("worker_kind", "codex"),
                         child.get("priority", 6),parent_id,relation,child.get("prompt_template", ""),gate,base,now,now))
                    intents[iid] = dict(conn.execute("SELECT * FROM intents WHERE id=?", (iid,)).fetchone())
                    scopes[iid] = paths
                    store._write_scopes(conn, iid, paths)
                    deps[iid] = deps[parent_id] | set(child.get("depends_on", []))
                    if parent_id in deps[iid]:
                        raise ValueError("Child cannot wait on parent verification")
                    touched.add(parent_id)
                    result["added_intents"].append(iid)

            for op in mutation.get("supersede_intents", []):
                iid, replacement = op["id"], op["replacement_id"]
                item, successor = existing(iid), existing(replacement)
                if (iid == replacement or not op["reason"].strip() or item["active_run_id"]
                        or item["status"] in ("verified", "verifying", "superseded", "awaiting_approval", "decomposed")
                        or successor["status"] == "superseded"
                        or item["parent_intent_id"] != successor["parent_intent_id"]
                        or item["stage_id"] != successor["stage_id"] or item["domain_id"] != successor["domain_id"]
                        or item["gate_id"] != successor["gate_id"] or scopes[iid] != scopes[replacement]
                        or any(n["superseded_by"] == replacement for n in intents.values())):
                    raise ValueError("Invalid supersession")
                conn.execute("UPDATE intents SET status='superseded',superseded_by=?,updated_at=? WHERE id=?",
                             (replacement, now, iid))
                item["status"], item["superseded_by"] = "superseded", replacement
                deps[replacement].update(deps[iid])
                for requirements in deps.values():
                    if iid in requirements:
                        requirements.remove(iid)
                        requirements.add(replacement)
                result["added_facts"].append(_record_fact(store, conn, {
                    "intent_id": iid, "title": f"Superseded by {replacement}", "body": op["reason"],
                    "fact_type": "decision", "evidence_ref": replacement}, item["domain_id"]))
                touched.add(iid)
                result["superseded_intents"].append(iid)

            for op in mutation.get("update_intents", []):
                iid = op["id"]
                item = existing(iid)
                worker = op.get("worker_kind", "")
                if item["status"] not in ("queued", "ready", "blocked", "failed", "decomposed") or worker not in ("", "codex", "dsh"):
                    raise ValueError("Intent cannot be updated")
                marker = "\n\n[Planner 补充指引] "
                prompt = item["prompt_template"].split(marker)
                append = op.get("prompt_append", "").strip()
                if append and append not in prompt:
                    prompt = [prompt[0], *(prompt[1:] + [append])[-2:]]
                conn.execute("""UPDATE intents SET priority=?,worker_kind=?,prompt_template=?,updated_at=? WHERE id=?""",
                             (op.get("priority", item["priority"]), worker or item["worker_kind"], marker.join(prompt), now, iid))
                touched.add(iid)
                result["updated_intents"].append(iid)

            for op in mutation.get("requeue_intents", []):
                iid = op["id"]
                item = existing(iid)
                if item["status"] not in ("failed", "blocked") or any(
                    n["parent_intent_id"] == iid and n["status"] not in ("verified", "superseded") for n in intents.values()
                ):
                    raise ValueError("Intent cannot be requeued")
                conn.execute("""UPDATE intents SET status='queued',retry_count=?,aggregate_child_id=NULL,
                    assigned_model=?,updated_at=? WHERE id=?""",
                    (0 if op.get("reset_retries", True) else item["retry_count"],
                     "gpt-6.2-astra" if item["worker_kind"] == "codex" else item["assigned_model"],now,iid))
                item["status"] = "queued"
                if op.get("reason", "").strip():
                    result["added_facts"].append(_record_fact(store, conn, {
                        "intent_id": iid, "title": f"Requeued {iid}", "body": op["reason"],
                        "fact_type": "decision"}, item["domain_id"]))
                touched.add(iid)
                result["requeued_intents"].append(iid)

            for fact in mutation.get("new_facts", []):
                iid = fact["intent_id"]
                item = existing(iid)
                if fact.get("domain_id") not in (None, "", item["domain_id"]):
                    raise ValueError("Fact domain does not match intent")
                touched.add(iid)
                result["added_facts"].append(_record_fact(store, conn, fact, item["domain_id"]))

            roots = {store.root_id(conn, iid) for iid in touched}
            if target_root_id and mutation.get("target_root_id") not in ("", None, target_root_id):
                raise ValueError("Planner patch does not match the triggering root")
            if not target and len(roots) == 1:
                target = next(iter(roots))
            if target and store.root_id(conn, target) != target:
                raise ValueError("Planner patch must name the root target")
            if roots and roots != {target}:
                raise ValueError("Planner patch crosses target roots")
            if target and (result["added_intents"] or result["requeued_intents"]) and store.target_run_count(conn, target) >= 6:
                raise ValueError("Target run budget exhausted")
            ordered: set[str] = set()
            visiting: set[str] = set()

            def visit(iid: str) -> None:
                existing(iid)
                if iid in visiting:
                    raise ValueError("Dependency cycle")
                if iid in ordered:
                    return
                visiting.add(iid)
                for dep in deps[iid]:
                    visit(dep)
                for child in intents.values():
                    if child["parent_intent_id"] == iid and child["status"] != "superseded":
                        visit(child["id"])
                visiting.remove(iid)
                ordered.add(iid)

            for iid in intents:
                visit(iid)
            old = {tuple(row) for row in conn.execute("SELECT * FROM intent_deps")}
            new = {(iid, dep) for iid, requirements in deps.items() for dep in requirements}
            conn.executemany("DELETE FROM intent_deps WHERE intent_id=? AND depends_on_id=?", old - new)
            conn.executemany("INSERT INTO intent_deps VALUES (?,?)", new - old)
            store._recompute_ready_states(conn, now)
            conn.execute("INSERT INTO planner_patches VALUES (?,?,?,?,?)",
                         (event_id, revision, target, json.dumps(result, ensure_ascii=False), now))
    except (KeyError, sqlite3.IntegrityError) as exc:
        raise ValueError("Invalid Planner operation or graph constraint") from exc
    return result


def re_full_sha(value: str) -> bool:
    return len(value) in (40, 64) and all(char in "0123456789abcdef" for char in value)


def run_stateless_planner_tick(
    store: ForgeStore,
    trigger_event: str,
    *,
    model: str = "gpt-6.2-sol",
    timeout_sec: int = 90,
    generation: int | None = None,
    event_id: str | None = None,
    target_root_id: str | None = None,
) -> dict[str, Any]:
    """Execute one stateless read-only LLM Planner tick and apply its validated graph mutation."""
    packet = build_planner_packet(store, trigger_event)
    packet["target_root_id"] = target_root_id or ""
    prompt = (
        "按给定 JSON Schema 提交一个目标根的最小编排补丁。子任务拆分需相互独立、声明不重叠的范围。"
        "修复项仅针对已冻结失败候选，继承父门禁。失败优先调整提示并重排。空操作使用空数组。\n"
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

    try:
        applied = apply_planner_mutation(
            store, mutation, expected_graph_revision=packet["graph_revision"], generation=generation,
            target_root_id=target_root_id,
            event_id=event_id or f"planner:{packet['graph_revision']}:{hashlib.sha256(trigger_event.encode()).hexdigest()}")
    except ValueError as exc:
        return {"ok": False, "error": str(exc)}
    applied["ok"] = True
    return applied
