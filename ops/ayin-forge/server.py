"""Ayin Forge MCP Server + MCP App (SEP-1865 / Antigravity aux_pane & global).

Serves:
- Resource `ui://ayin-forge/board.html` (text/html;profile=mcp-app)
- Entrypoint tool `open_forge_board` (aux_pane + global sidebars)
- Compact Planner tools (`forge_get_brief`, `forge_upsert_intent`, `forge_record_fact`,
  `forge_dispatch_worker`, `forge_search_traces`, `forge_set_status`)
- App-only UI tools (`forge_ui_snapshot`, `forge_ui_intent_detail`, `forge_ui_search`, `forge_ui_set_status`)
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
from typing import Any

from mcp import types
from mcp.server.fastmcp import FastMCP

from autopilot import reconcile_pending_integrations, start_autopilot_daemon, stop_autopilot_daemon
from planner import run_stateless_planner_tick
from store import ForgeStore
from worker import dispatch_worker, is_pid_alive

APP_URI = "ui://ayin-forge/board.html"

PANE_META: dict[str, Any] = {
    "ui": {"resourceUri": APP_URI},
    "com.google.antigravity/ui": {
        "entrypoints": [
            {"type": "aux_pane", "title": "Ayin Forge"},
            {"type": "global", "title": "Ayin Forge"},
        ]
    },
}
APP_ONLY_META: dict[str, Any] = {"ui": {"visibility": ["app"]}}


def create_server(repo_path: Path, db_path: Path, html_path: Path) -> FastMCP:
    store = ForgeStore(db_path=db_path, repo_path=repo_path)
    store.seed_v01_if_empty()

    mcp = FastMCP("ayin-forge")

    @mcp.resource(
        APP_URI,
        name="Ayin Forge Dual-Graph Cockpit",
        mime_type="text/html;profile=mcp-app",
        meta={"ui": {"prefersBorder": False}},
    )
    def board_html() -> str:
        env_html = os.environ.get("AYIN_FORGE_APP_HTML")
        target = Path(env_html) if env_html else html_path
        if target.exists():
            return target.read_text(encoding="utf-8")
        return (
            "<!doctype html><html><body style='font-family:sans-serif;padding:24px'>"
            "<h2>Ayin Forge UI bundle missing</h2>"
            f"<p>Expected built HTML at <code>{target}</code>. Run <code>npm run build</code> in <code>ops/ayin-forge/ui</code>.</p>"
            "</body></html>"
        )

    def _enriched_snapshot(domain_id: str | None = None, milestone: str | None = None) -> dict[str, Any]:
        snap = store.get_snapshot(domain_id=domain_id, milestone=milestone)
        ap = snap.get("autopilot", {})
        pid = int(ap.get("pid") or 0)
        ap["pid_alive"] = pid > 0 and is_pid_alive(pid)
        snap["autopilot"] = ap
        return snap

    @mcp.tool(name="open_forge_board", title="Ayin Forge", meta=PANE_META)
    def open_forge_board(
        domain_id: str | None = None,
        intent_id: str | None = None,
        milestone: str | None = None,
    ) -> types.CallToolResult:
        """Open or refresh the Ayin Forge dual-graph construction board in the side pane."""
        snap = _enriched_snapshot(domain_id=domain_id, milestone=milestone)
        if intent_id:
            snap["selected_intent_id"] = intent_id
        s = snap["summary"]
        summary_text = (
            f"Ayin Forge board ready ({snap['repo']['branch']}@{snap['repo']['head_short']}): "
            f"{s['verified']}/{s['total_intents']} verified, {s['running']} running, "
            f"{s['ready']} ready, {s['blocked']} blocked/failed."
        )
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=summary_text)],
            structuredContent=snap,
        )

    @mcp.tool(name="forge_get_brief", title="Get Compact Forge Brief")
    def forge_get_brief() -> str:
        """Return ultra-compressed Planner state (ready/running/blocked intents + latest facts)."""
        return json.dumps(store.get_planner_brief(), ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_upsert_intent", title="Create or Update Intent Node")
    def forge_upsert_intent(
        intent_id: str,
        domain_id: str,
        milestone: str,
        title: str,
        goal: str,
        acceptance: list[str] | None = None,
        depends_on: list[str] | None = None,
        status: str | None = None,
        worker_kind: str = "codex",
        files_touched: list[str] | None = None,
        summary_fact: str | None = None,
        head_commit: str | None = None,
        stage_id: str | None = None,
        scopes: list[str] | None = None,
        gate_id: str | None = None,
    ) -> str:
        """Create or update an intent node in the DAG and recompute ready states."""
        detail = store.upsert_intent(
            intent_id=intent_id,
            domain_id=domain_id,
            milestone=milestone,
            stage_id=stage_id,
            scopes=scopes,
            gate_id=gate_id,
            title=title,
            goal=goal,
            acceptance=acceptance,
            depends_on=depends_on,
            status=status,
            worker_kind=worker_kind,
            files_touched=files_touched,
            summary_fact=summary_fact,
            head_commit=head_commit,
        )
        return json.dumps(
            {"id": detail["id"], "status": detail["status"], "domain_id": detail["domain_id"]},
            ensure_ascii=False,
        )

    @mcp.tool(name="forge_set_status", title="Update Intent Status")
    def forge_set_status(
        intent_id: str,
        status: str,
        summary_fact: str | None = None,
        head_commit: str | None = None,
        files_touched: list[str] | None = None,
    ) -> str:
        """Update an intent status (queued|ready|running|verifying|verified|blocked|failed)."""
        detail = store.set_intent_status(
            intent_id,
            status,
            summary_fact=summary_fact,
            head_commit=head_commit,
            files_touched=files_touched,
        )
        return json.dumps(
            {"id": detail["id"], "status": detail["status"], "updated_at": detail["updated_at"]},
            ensure_ascii=False,
        )

    @mcp.tool(name="forge_record_fact", title="Record Distilled Verified Fact")
    def forge_record_fact(
        title: str,
        body: str,
        fact_type: str = "artifact",
        intent_id: str = "",
        domain_id: str = "",
        evidence_ref: str = "",
    ) -> str:
        """Store a concise verified fact (decision|baseline|contract|test_proof|artifact|blocker) indexed into FTS5."""
        fact = store.record_fact(
            title=title,
            body=body,
            fact_type=fact_type,
            intent_id=intent_id,
            domain_id=domain_id,
            evidence_ref=evidence_ref,
        )
        return json.dumps(fact, ensure_ascii=False)

    @mcp.tool(name="forge_dispatch_worker", title="Dispatch Isolated Worktree Worker")
    def forge_dispatch_worker(
        intent_id: str,
        prompt: str,
        worker_kind: str = "codex",
        model: str = "",
        use_worktree: bool = True,
        read_only: bool = False,
        detached: bool = True,
    ) -> str:
        """Spawn codex or dsh in an isolated Git Worktree pinned to current HEAD, streaming logs into forge.db."""
        res = dispatch_worker(
            store,
            intent_id=intent_id,
            prompt=prompt,
            worker_kind=worker_kind,
            model=model,
            use_worktree=use_worktree,
            read_only=read_only,
            detached=detached,
        )
        return json.dumps(res, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_search_traces", title="Cross-Worker Trace & Fact Search")
    def forge_search_traces(query: str, limit: int = 12) -> str:
        """Full-text FTS5 search across all past worker run logs and verified facts."""
        hits = store.search_traces(query, limit=limit)
        return json.dumps({"query": query, "count": len(hits), "hits": hits}, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_get_intent", title="Inspect Single Intent & Worker Runs")
    def forge_get_intent(intent_id: str) -> str:
        """Inspect one intent's acceptance criteria, dependencies, facts, and recent worker run status/tail."""
        detail = store.get_intent_detail(intent_id)
        for run in detail.get("runs", []):
            run["pid_alive"] = is_pid_alive(int(run.get("pid") or 0)) if run.get("status") == "running" else False
        return json.dumps(detail, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_autopilot_start", title="Start Autonomous ARTEX Autopilot")
    def forge_autopilot_start(
        target_milestone: str = "M3",
        mode: str = "planner",
        max_parallel: int = 2,
        max_retries: int = 2,
    ) -> str:
        """Start the autonomous background orchestrator loop (mode: planner|static) up to target_milestone."""
        state = start_autopilot_daemon(
            store,
            target_milestone=target_milestone,
            mode=mode,
            max_parallel=max_parallel,
            max_retries=max_retries,
        )
        return json.dumps(state, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_planner_tick", title="Run Stateless ARTEX Planner Self-Organization")
    def forge_planner_tick(reason: str = "manual replan", model: str = "gpt-6.2-sol") -> str:
        """Run one stateless LLM Planner pass to dynamically decompose, reprioritize, or attach hints on the intent graph."""
        res = run_stateless_planner_tick(store, reason, model=model)
        if res.get("ok"):
            store.update_autopilot_state(
                last_event=f"Planner 规划完成: +{len(res.get('added_intents', []))}意图 +{len(res.get('added_facts', []))}提示 · {res.get('replan_note', '')[:60]}"
            )
        return json.dumps(res, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_submit_goal", title="Submit New Dev or OOB Maintenance Goal")
    def forge_submit_goal(
        intent_id: str,
        title: str,
        goal: str,
        domain_id: str = "D0",
        milestone: str = "M2",
        depends_on: list[str] | None = None,
        worker_kind: str = "codex",
        priority: int = 8,
        trigger_source: str = "human",
        stage_id: str | None = None,
        scopes: list[str] | None = None,
        gate_id: str | None = None,
    ) -> str:
        """Inject a new dev or OOB self-maintenance (RFC/alert) intent into the live DAG."""
        detail = store.upsert_intent(
            intent_id=intent_id,
            domain_id=domain_id,
            milestone=milestone,
            stage_id=stage_id,
            scopes=scopes,
            gate_id=gate_id,
            title=title,
            goal=goal,
            depends_on=depends_on or [],
            worker_kind=worker_kind,
            priority=priority,
            origin=trigger_source,
        )
        store.update_autopilot_state(last_event=f"注入新目标 [{trigger_source}] {intent_id}: {title}")
        return json.dumps({"id": detail["id"], "status": detail["status"]}, ensure_ascii=False)

    @mcp.tool()
    def forge_approve_candidate(intent_id: str, candidate_sha: str) -> str:
        """Rejected on agent MCP channel: protected-path approval requires human UI or CLI."""
        raise ValueError(
            "Protected-path approval cannot be granted via the agent MCP tool; "
            f"approve {intent_id} ({candidate_sha or 'missing sha'}) from the human UI drawer or CLI."
        )

    @mcp.tool()
    def forge_resolve_fact(fact_id: str, resolved_by_ref: str = "human:mcp") -> str:
        """Resolve a blocker or hint and attach the resolution reference."""
        return json.dumps(store.resolve_fact(fact_id, resolved_by_ref), ensure_ascii=False)

    @mcp.tool()
    def forge_reconcile() -> str:
        """Reconcile prepared publications with the target Git reference."""
        return json.dumps(reconcile_pending_integrations(store), ensure_ascii=False)

    @mcp.tool(name="forge_ui_approve_candidate", meta=APP_ONLY_META)
    def forge_ui_approve_candidate(
        intent_id: str,
        candidate_sha: str,
        approved_by: str = "owner",
    ) -> types.CallToolResult:
        store.approve_candidate(
            intent_id,
            candidate_sha,
            approved_by=approved_by,
            approval_channel="ui",
        )
        return types.CallToolResult(content=[types.TextContent(type="text", text=f"Approved {intent_id}")],
                                    structuredContent=_enriched_snapshot())

    @mcp.tool(name="forge_autopilot_stop", title="Pause Autonomous ARTEX Autopilot")
    def forge_autopilot_stop() -> str:
        """Gracefully pause autopilot (stops dispatching new intents; active workers finish cleanly)."""
        state = stop_autopilot_daemon(store)
        return json.dumps(state, ensure_ascii=False, indent=2)

    @mcp.tool(name="forge_autopilot_status", title="Get Autopilot Orchestrator Status")
    def forge_autopilot_status() -> str:
        """Return live autopilot orchestrator status, target milestone, PID liveness, and last event."""
        ap = store.get_autopilot_state()
        pid = int(ap.get("pid") or 0)
        ap["pid_alive"] = pid > 0 and is_pid_alive(pid)
        return json.dumps(ap, ensure_ascii=False, indent=2)

    # --- App-only tools (invisible to LLM context, callable directly by the MCP App UI) ---

    @mcp.tool(name="forge_ui_snapshot", meta=APP_ONLY_META)
    def forge_ui_snapshot(
        domain_id: str | None = None,
        milestone: str | None = None,
    ) -> types.CallToolResult:
        snap = _enriched_snapshot(domain_id=domain_id, milestone=milestone)
        return types.CallToolResult(
            content=[types.TextContent(type="text", text="snapshot")],
            structuredContent=snap,
        )

    @mcp.tool(name="forge_ui_intent_detail", meta=APP_ONLY_META)
    def forge_ui_intent_detail(intent_id: str) -> types.CallToolResult:
        detail = store.get_intent_detail(intent_id)
        for run in detail.get("runs", []):
            run["pid_alive"] = is_pid_alive(int(run.get("pid") or 0)) if run.get("status") == "running" else False
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=detail["id"])],
            structuredContent=detail,
        )

    @mcp.tool(name="forge_ui_search", meta=APP_ONLY_META)
    def forge_ui_search(query: str, limit: int = 20) -> types.CallToolResult:
        hits = store.search_traces(query, limit=limit)
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=f"{len(hits)} hits")],
            structuredContent={"query": query, "hits": hits},
        )

    @mcp.tool(name="forge_ui_set_status", meta=APP_ONLY_META)
    def forge_ui_set_status(intent_id: str, status: str, note: str = "") -> types.CallToolResult:
        detail = store.set_intent_status(intent_id, status, summary_fact=note or None)
        snap = _enriched_snapshot()
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=f"{intent_id} -> {status}")],
            structuredContent={"detail": detail, "snapshot": snap},
        )

    @mcp.tool(name="forge_ui_autopilot_start", meta=APP_ONLY_META)
    def forge_ui_autopilot_start(
        target_milestone: str = "M3",
        mode: str = "planner",
        max_parallel: int = 2,
    ) -> types.CallToolResult:
        start_autopilot_daemon(
            store,
            target_milestone=target_milestone,
            mode=mode,
            max_parallel=max_parallel,
        )
        snap = _enriched_snapshot()
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=f"autopilot started -> {target_milestone} ({mode})")],
            structuredContent=snap,
        )

    @mcp.tool(name="forge_ui_autopilot_stop", meta=APP_ONLY_META)
    def forge_ui_autopilot_stop() -> types.CallToolResult:
        stop_autopilot_daemon(store)
        snap = _enriched_snapshot()
        return types.CallToolResult(
            content=[types.TextContent(type="text", text="autopilot pausing")],
            structuredContent=snap,
        )

    @mcp.tool(name="forge_ui_submit_goal", meta=APP_ONLY_META)
    def forge_ui_submit_goal(
        intent_id: str,
        title: str,
        goal: str,
        domain_id: str = "D0",
        milestone: str = "M2",
        worker_kind: str = "codex",
        priority: int = 8,
        stage_id: str | None = None,
        scopes: list[str] | None = None,
        gate_id: str | None = None,
    ) -> types.CallToolResult:
        store.upsert_intent(
            intent_id=intent_id,
            domain_id=domain_id,
            milestone=milestone,
            stage_id=stage_id,
            scopes=scopes,
            gate_id=gate_id,
            title=title,
            goal=goal,
            depends_on=[],
            worker_kind=worker_kind,
            priority=priority,
            origin="human",
        )
        store.update_autopilot_state(last_event=f"从看板注入新意图 {intent_id}: {title}")
        snap = _enriched_snapshot()
        return types.CallToolResult(
            content=[types.TextContent(type="text", text=f"submitted {intent_id}")],
            structuredContent=snap,
        )

    return mcp


def main() -> None:
    parser = argparse.ArgumentParser(description="Ayin Forge MCP Server")
    parser.add_argument("--repo", default="/home/ayin/Current_Works/AyinOS")
    parser.add_argument("--db", default="/home/ayin/Current_Works/AyinOS/.local-state/forge.db")
    parser.add_argument("--html", default=str(Path(__file__).resolve().parent / "ui" / "dist" / "board.html"))
    args = parser.parse_args()

    mcp = create_server(Path(args.repo), Path(args.db), Path(args.html))
    mcp.run()


if __name__ == "__main__":
    main()
