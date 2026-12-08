"""Command-line interface for ayin-forge (used by humans, scripts, and CI)."""

from __future__ import annotations

import argparse
import json
import os
import pwd
import sys
from pathlib import Path

from autopilot import reconcile_pending_integrations, start_autopilot_daemon, stop_autopilot_daemon
from planner import run_stateless_planner_tick
from store import ForgeStore
from worker import dispatch_worker, is_pid_alive

DEFAULT_REPO = "/home/ayin/Current_Works/AyinOS"
DEFAULT_DB = "/home/ayin/Current_Works/AyinOS/.local-state/forge.db"


def main() -> None:
    parser = argparse.ArgumentParser(prog="ayin-forge", description="ARTEX-inspired dual-graph forge CLI")
    parser.add_argument("--repo", default=DEFAULT_REPO)
    parser.add_argument("--db", default=DEFAULT_DB)
    sub = parser.add_subparsers(dest="cmd", required=True)

    sub.add_parser("init", help="Initialize forge.db and seed v0.1 AyinOS graph if empty")
    sub.add_parser("brief", help="Print compact Planner brief JSON")
    sub.add_parser("snapshot", help="Print full snapshot JSON")

    p_detail = sub.add_parser("detail", help="Show single intent detail")
    p_detail.add_argument("intent_id")

    p_status = sub.add_parser("set-status", help="Update an intent status")
    p_status.add_argument("intent_id")
    p_status.add_argument("status")
    p_status.add_argument("--fact", default=None)
    p_status.add_argument("--commit", default=None)

    p_fact = sub.add_parser("fact", help="Record a verified fact")
    p_fact.add_argument("--intent", default="")
    p_fact.add_argument("--domain", default="")
    p_fact.add_argument("--type", default="artifact")
    p_fact.add_argument("--title", required=True)
    p_fact.add_argument("--body", required=True)
    p_fact.add_argument("--ref", default="")

    p_search = sub.add_parser("search", help="FTS5 cross-worker trace & fact search")
    p_search.add_argument("query")
    p_search.add_argument("--limit", type=int, default=15)

    p_run = sub.add_parser("dispatch", help="Dispatch isolated worker for an intent")
    p_run.add_argument("intent_id")
    p_run.add_argument("--worker", default="codex", choices=["codex", "dsh"])
    p_run.add_argument("--model", default="")
    p_run.add_argument("--prompt", required=True)
    p_run.add_argument("--readonly", action="store_true")
    p_run.add_argument("--sync", action="store_true")

    p_ap_start = sub.add_parser("autopilot-start", help="Start ARTEX autonomous autopilot daemon")
    p_ap_start.add_argument("--target", default="M3")
    p_ap_start.add_argument("--mode", default="planner", choices=["planner", "static"])
    p_ap_start.add_argument("--parallel", type=int, default=2)
    p_ap_start.add_argument("--retries", type=int, default=2)

    sub.add_parser("autopilot-stop", help="Pause autonomous autopilot daemon")
    sub.add_parser("autopilot-status", help="Show autonomous autopilot status")

    p_plan = sub.add_parser("planner-tick", help="Run one stateless LLM planner pass")
    p_plan.add_argument("--reason", default="manual CLI replan")
    p_plan.add_argument("--model", default="gpt-6.2-sol")

    p_requeue = sub.add_parser("requeue", help="Requeue a blocked or failed intent")
    p_requeue.add_argument("intent_id")
    p_requeue.add_argument("--keep-retries", action="store_true")
    p_requeue.add_argument("--reason", default="")

    approve = sub.add_parser("approve-candidate", help="Approve a protected-path candidate by candidate, base and tree SHAs (interactive human TTY only)")
    approve.add_argument("intent_id")
    approve.add_argument("--base-sha", required=True, help="Reviewed target base commit SHA")
    approve.add_argument("--tree-sha", "--final-tree-sha", required=True, help="Reviewed final tree SHA")
    approve.add_argument("--sha", required=True, help="Explicit full candidate commit SHA")
    resolve = sub.add_parser("resolve-fact", help="Resolve an active blocker or hint")
    resolve.add_argument("fact_id")
    resolve.add_argument("--ref", default="human:cli")
    sub.add_parser("reconcile", help="Reconcile prepared Git publications")
    sub.add_parser("metrics", help="Print execution efficiency and retry metrics JSON")

    args = parser.parse_args()
    store = ForgeStore(db_path=Path(args.db), repo_path=Path(args.repo))

    if args.cmd == "init":
        seeded = store.seed_v01_if_empty()
        print(json.dumps({"seeded": seeded, "db": str(store.db_path)}, ensure_ascii=False))
    elif args.cmd == "brief":
        store.seed_v01_if_empty()
        print(json.dumps(store.get_planner_brief(), ensure_ascii=False, indent=2))
    elif args.cmd == "snapshot":
        store.seed_v01_if_empty()
        print(json.dumps(store.get_snapshot(), ensure_ascii=False, indent=2))
    elif args.cmd == "detail":
        print(json.dumps(store.get_intent_detail(args.intent_id), ensure_ascii=False, indent=2))
    elif args.cmd == "set-status":
        res = store.set_intent_status(
            args.intent_id, args.status, summary_fact=args.fact, head_commit=args.commit
        )
        print(json.dumps({"id": res["id"], "status": res["status"]}, ensure_ascii=False))
    elif args.cmd == "fact":
        res = store.record_fact(
            title=args.title,
            body=args.body,
            fact_type=args.type,
            intent_id=args.intent,
            domain_id=args.domain,
            evidence_ref=args.ref,
        )
        print(json.dumps(res, ensure_ascii=False, indent=2))
    elif args.cmd == "search":
        print(json.dumps(store.search_traces(args.query, limit=args.limit), ensure_ascii=False, indent=2))
    elif args.cmd == "dispatch":
        res = dispatch_worker(
            store,
            intent_id=args.intent_id,
            prompt=args.prompt,
            worker_kind=args.worker,
            model=args.model,
            use_worktree=not args.readonly,
            read_only=args.readonly,
            detached=not args.sync,
        )
        print(json.dumps(res, ensure_ascii=False, indent=2))
    elif args.cmd == "autopilot-start":
        store.seed_v01_if_empty()
        print(
            json.dumps(
                start_autopilot_daemon(
                    store,
                    target_milestone=args.target,
                    mode=args.mode,
                    max_parallel=args.parallel,
                    max_retries=args.retries,
                ),
                ensure_ascii=False,
                indent=2,
            )
        )
    elif args.cmd == "autopilot-stop":
        print(json.dumps(stop_autopilot_daemon(store), ensure_ascii=False, indent=2))
    elif args.cmd == "autopilot-status":
        ap = store.get_autopilot_state()
        ap["pid_alive"] = int(ap.get("pid") or 0) > 0 and is_pid_alive(int(ap.get("pid") or 0))
        print(json.dumps(ap, ensure_ascii=False, indent=2))
    elif args.cmd == "planner-tick":
        store.seed_v01_if_empty()
        print(json.dumps(run_stateless_planner_tick(store, args.reason, model=args.model), ensure_ascii=False, indent=2))
    elif args.cmd == "requeue":
        res = store.requeue_intent(
            args.intent_id,
            reset_retries=not args.keep_retries,
            reason=args.reason,
        )
        print(json.dumps({"id": res["id"], "status": res["status"], "retry_count": res["retry_count"]}, ensure_ascii=False))
    elif args.cmd == "approve-candidate":
        if not sys.stdin.isatty():
            raise SystemExit("approve-candidate requires an interactive human terminal (TTY)")
        os_user = pwd.getpwuid(os.getuid()).pw_name
        print(
            json.dumps(
                store.approve_candidate(
                    args.intent_id,
                    args.sha,
                    base_sha=args.base_sha,
                    final_tree_sha=args.tree_sha,
                    approved_by=os_user,
                    approval_channel="cli",
                ),
                ensure_ascii=False,
                indent=2,
            )
        )
    elif args.cmd == "resolve-fact":
        print(json.dumps(store.resolve_fact(args.fact_id, args.ref), ensure_ascii=False, indent=2))
    elif args.cmd == "reconcile":
        print(json.dumps(reconcile_pending_integrations(store), ensure_ascii=False, indent=2))
    elif args.cmd == "metrics":
        print(json.dumps(store.get_metrics(), ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
