"""Unit & contract tests for ayin-forge core (store, DAG, FTS5, worktree helper, MCP server)."""

from __future__ import annotations

import asyncio
import json
import os
import pty
import pwd
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from pathlib import Path
from unittest.mock import patch

FORGE_DIR = Path(__file__).resolve().parents[1]
if str(FORGE_DIR) not in sys.path:
    sys.path.insert(0, str(FORGE_DIR))

from autopilot import reconcile_pending_integrations, select_worker_model, step_autopilot, verify_and_integrate_intent
from planner import apply_planner_mutation
from server import APP_URI, create_server
from store import ForgeStore
from worker import build_worker_command, dispatch_worker, ensure_worktree, slugify


class ForgeStoreTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.db = Path(self.tmp.name) / "forge.db"
        self.repo = FORGE_DIR.parents[1]
        self.store = ForgeStore(db_path=self.db, repo_path=self.repo)

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def test_seed_idempotent_and_ready_progression(self) -> None:
        self.assertTrue(self.store.seed_v01_if_empty())
        self.assertFalse(self.store.seed_v01_if_empty())

        snap = self.store.get_snapshot()
        self.assertEqual(len(snap["domains"]), 6)
        self.assertGreaterEqual(len(snap["intents"]), 12)

        # M0-2 waits for its prerequisite.
        m02 = self.store.get_intent_detail("M0-2")
        self.assertEqual(m02["status"], "queued")

        with self.store._connect() as conn:
            conn.execute("UPDATE intents SET status='verified',verification_source='legacy' WHERE id='M0-1'")
            self.store._recompute_ready_states(conn, "fixture")
        m02_after = self.store.get_intent_detail("M0-2")
        self.assertEqual(m02_after["status"], "ready")

    def test_cycle_detection_rejects_cyclic_dependency(self) -> None:
        self.store.seed_v01_if_empty()
        with self.assertRaises(ValueError):
            self.store.upsert_intent(
                intent_id="M0-1",
                domain_id="D0",
                milestone="M0",
                title="Cycle test",
                goal="Should fail",
                depends_on=["M0-2"],
            )

    def test_fts5_trace_and_fact_search(self) -> None:
        self.store.seed_v01_if_empty()
        self.store.record_fact(
            title="CAS 四档回执契约",
            body="blob_id 与本地目录及异地副本解耦校验完成",
            fact_type="contract",
            intent_id="M2-1",
            evidence_ref="docs/specs/memory.md",
        )
        with self.store._connect() as conn:
            conn.execute("DELETE FROM intent_deps WHERE intent_id='M1-2'")
            self.store._recompute_ready_states(conn, "fixture")
        self.store.create_worker_run(
            run_id="RUN-test01",
            intent_id="M1-2",
            worker_kind="codex",
            model="gpt-6.2-astra",
            mode="readonly",
            pid=0,
            worktree_path=str(self.repo),
            branch_name="main",
            base_commit="d77ac82",
            command_preview="codex exec ...",
            log_path="",
        )
        self.store.finish_worker_run(
            run_id="RUN-test01",
            exit_code=0,
            diff_stat="0 files changed",
            stdout_tail="extracted 257 baseline tests",
            full_trace_text="Successfully extracted 257 baseline idempotency lock cases from ayin-control-core.",
        )

        hits_fact = self.store.search_traces("blob_id")
        self.assertTrue(any(h["kind"] == "fact" for h in hits_fact))

        hits_run = self.store.search_traces("idempotency")
        self.assertTrue(any(h["kind"] == "worker_run" and h["intent_id"] == "M1-2" for h in hits_run))

    def test_worker_command_and_slugify(self) -> None:
        self.assertEqual(slugify("D2 / M3-1 Core!"), "d2-m3-1-core")
        pf = Path(self.tmp.name) / "p.txt"
        pf.write_text("hello", encoding="utf-8")
        cmd = build_worker_command("codex", self.repo, pf, model="gpt-6.1-terra", read_only=True)
        self.assertIn("--ignore-user-config", cmd)
        self.assertIn("read-only", cmd)
        self.assertIn("gpt-6.1-terra", cmd)
        dsh_cmd = build_worker_command(
            "dsh", self.repo, pf, read_only=False, git_common_dir=self.repo / ".git"
        )
        self.assertIn("headless", dsh_cmd)
        self.assertIn("--approval-policy", dsh_cmd)
        self.assertIn("never", dsh_cmd)
        self.assertNotIn("--add-dir", dsh_cmd)
        self.assertEqual(dsh_cmd[-1], "-")

    def test_real_worktree_lifecycle(self) -> None:
        import subprocess
        from worker import ensure_worktree

        repo = Path(self.tmp.name) / "repo"
        wt_root = Path(self.tmp.name) / "wts"
        repo.mkdir()
        subprocess.run(["git", "-C", str(repo), "init", "-b", "main"], check=True, capture_output=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.email", "test@local"], check=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.name", "Test"], check=True)
        (repo / "README.md").write_text("hi\n", encoding="utf-8")
        subprocess.run(["git", "-C", str(repo), "add", "README.md"], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-m", "init"], check=True, capture_output=True)

        wt_path, branch, base = ensure_worktree(repo, "D1", "M1-1", worktree_root=wt_root)
        self.assertTrue((wt_path / "README.md").exists())
        self.assertTrue(branch.startswith("forge/d1-m1-1-"))
        self.assertEqual(len(base), 40)

        # Calling again reuses the existing worktree idempotently
        wt_path2, branch2, _ = ensure_worktree(repo, "D1", "M1-1", worktree_root=wt_root)
        self.assertEqual(wt_path, wt_path2)
        self.assertEqual(branch, branch2)

        subprocess.run(["git", "-C", str(repo), "worktree", "remove", "--force", str(wt_path)], check=True)

    def test_mcp_server_tools_and_ui_resource(self) -> None:
        html_file = Path(self.tmp.name) / "board.html"
        html_file.write_text("<!doctype html><html><body>ok</body></html>", encoding="utf-8")
        mcp = create_server(self.repo, self.db, html_file)

        async def _verify() -> None:
            tools = await mcp.list_tools()
            tool_map = {t.name: t for t in tools}
            self.assertIn("open_forge_board", tool_map)
            self.assertIn("forge_ui_snapshot", tool_map)
            self.assertIn("forge_approve_candidate", tool_map)
            self.assertIn("forge_resolve_fact", tool_map)
            self.assertIn("forge_reconcile", tool_map)
            fields = tool_map["forge_submit_goal"].inputSchema["properties"]
            self.assertTrue({"scopes", "gate_id", "stage_id"} <= fields.keys())
            self.assertEqual(tool_map["open_forge_board"].meta["ui"]["resourceUri"], APP_URI)
            entrypoints = tool_map["open_forge_board"].meta["com.google.antigravity/ui"]["entrypoints"]
            self.assertEqual({e["type"] for e in entrypoints}, {"aux_pane", "global"})
            self.assertEqual(tool_map["forge_ui_snapshot"].meta["ui"]["visibility"], ["app"])

            resources = await mcp.list_resources()
            res_map = {str(r.uri): r for r in resources}
            self.assertIn(APP_URI, res_map)
            self.assertEqual(res_map[APP_URI].mimeType, "text/html;profile=mcp-app")

            brief_res = await mcp.call_tool("forge_get_brief", {})
            # FastMCP call_tool returns list[Content] or tuple(content, structured)
            raw_content = brief_res[0] if isinstance(brief_res, tuple) else brief_res
            brief = json.loads(raw_content[0].text)
            self.assertIn("summary", brief)
            self.assertEqual(brief["summary"]["total_intents"], 12)

        asyncio.run(_verify())


class ForgeIntegrationTests(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.git(self.repo, "init", "-b", "main")
        self.git(self.repo, "config", "user.name", "Test")
        self.git(self.repo, "config", "user.email", "test@local")
        self.write(self.repo, "business/conflict.txt", "initial\n")
        self.write(self.repo, "packages/vessel/sentinel.go", "// Initial guard\npackage vessel\n")
        self.commit(self.repo, "initial")
        gates = {
            "pass": ((sys.executable, "-c", "pass"),),
            "aggregate": ((sys.executable, "-c", "pass"), (sys.executable, "-c",
                          "from pathlib import Path; assert all(Path(p).is_file() for p in "
                          "('business/left.txt', 'business/right.txt'))"),),
            "repair": ((sys.executable, "-c",
                       "from pathlib import Path; assert Path('business/fix.txt').read_text() == 'fixed'"),),
        }
        self.store = ForgeStore(self.root / "forge.db", self.repo, gates)
        self.store.seed_v01_if_empty()

    def git(self, cwd: Path, *args: str) -> str:
        return subprocess.run(["git", "-C", str(cwd), *args], check=True,
                              text=True, capture_output=True).stdout.strip()

    def write(self, cwd: Path, path: str, content: str) -> None:
        target = cwd / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8")

    def commit(self, cwd: Path, message: str) -> str:
        self.git(cwd, "add", "-A")
        self.git(cwd, "commit", "-m", message)
        return self.git(cwd, "rev-parse", "HEAD")

    def goal(self, iid: str, *, scopes: list[str] | None = None, gate: str = "pass",
             deps: list[str] | None = None) -> dict:
        return self.store.upsert_intent(intent_id=iid, domain_id="D0", milestone="M0", stage_id="BUILD",
                                        title=iid, goal="Deliver test artifact", gate_id=gate,
                                        scopes=scopes or ["business"], depends_on=deps)

    def start_candidate(self, iid: str) -> tuple[str, Path]:
        item = self.store.get_intent_detail(iid)
        tree, branch, base = ensure_worktree(self.repo, item["domain_id"], iid, self.root / "trees",
                                            frozen_base_sha=item["frozen_base_sha"])
        run = self.store.claim_run(iid, item["revision"], worktree_path=str(tree), branch_name=branch,
                                   base_sha=base, target_ref="refs/heads/main")
        self.store.mark_run_started(run, 0)
        return run, tree

    def candidate(self, iid: str, path: str, content: str) -> None:
        run, tree = self.start_candidate(iid)
        self.write(tree, path, content)
        self.store.finish_run(run, exit_code=0, head_commit=self.git(tree, "rev-parse", "HEAD"))

    def integrate(self, iid: str) -> tuple[bool, str, str, list[str]]:
        return verify_and_integrate_intent(self.store, self.store.get_intent_detail(iid))

    def test_f0_01_unrelated_green_gate_never_promotes_blocked(self) -> None:
        self.goal("unrelated")
        self.store.set_intent_status("unrelated", "blocked")
        self.goal("delivery")
        self.candidate("delivery", "business/task.txt", "green")
        step_autopilot(self.store, planner_fn=None)
        self.assertEqual(self.store.get_intent_detail("delivery")["status"], "verified")
        blocked = self.store.get_intent_detail("unrelated")
        self.assertEqual(blocked["status"], "blocked")
        self.assertEqual(blocked["receipts"], [])
        with self.assertRaises(ValueError):
            self.store.set_intent_status("unrelated", "verified")

    def test_f0_02_secret_rejected_without_leaking_or_committing(self) -> None:
        self.goal("secret")
        head = self.git(self.repo, "rev-parse", "HEAD")
        secret = "sk-" + "1234567890" + "abcdefghijklmnop"
        self.candidate("secret", "business/leak.txt", f"API={secret}\n")
        ok, reason, _, _ = self.integrate("secret")
        self.assertFalse(ok)
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), head)
        self.assertIn("credential pattern business/leak.txt:1", reason)
        self.assertNotIn(secret[:14], json.dumps(self.store.get_intent_detail("secret")))
        self.assertNotIn(secret[:14], reason)

    def test_f0_03_approval_pins_candidate_and_planner_rejects_shell(self) -> None:
        self.goal("protected", scopes=["ops/ayin-forge"])
        initial = self.git(self.repo, "rev-parse", "HEAD")
        self.candidate("protected", "ops/ayin-forge/guard.py", "answer = 42\n")
        self.assertFalse(self.integrate("protected")[0])
        intent = self.store.get_intent_detail("protected")
        self.assertEqual(intent["status"], "awaiting_approval")
        pins = {"base_sha": intent["review_base_sha"], "final_tree_sha": intent["review_tree_sha"]}
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), initial)
        with self.assertRaises(ValueError):
            self.store.approve_candidate("protected", "", **pins, approved_by="owner", approval_channel="cli")
        with self.assertRaises(ValueError):
            self.store.approve_candidate("protected", "0" * 40, **pins, approved_by="owner", approval_channel="cli")
        with self.assertRaises(ValueError):
            self.store.approve_candidate("protected", intent["candidate_sha"], **pins, approved_by="agent", approval_channel="cli")
        with self.assertRaises(ValueError):
            self.store.approve_candidate("protected", intent["candidate_sha"], **pins, approved_by="owner", approval_channel="mcp")
        with self.assertRaises(ValueError):
            self.store.approve_candidate("protected", intent["candidate_sha"], **pins, approved_by="owner", approval_channel="ui")
        approved = self.store.approve_candidate(
            "protected", intent["candidate_sha"], **pins, approved_by="ayin", approval_channel="cli"
        )
        self.assertEqual((approved["approved_by"], approved["approval_channel"]), ("ayin", "cli"))
        self.assertTrue(approved["approved_at"])
        self.write(Path(intent["worktree_path"]), "ops/ayin-forge/guard.py", "answer = 99\n")
        self.assertTrue(self.integrate("protected")[0])
        self.assertEqual((self.repo / "ops/ayin-forge/guard.py").read_text(), "answer = 42\n")
        self.goal("planner")
        revision = self.store.get_snapshot(include_fs_scan=False)["graph_revision"]
        with self.assertRaises(ValueError):
            apply_planner_mutation(self.store, {"decompose_intents": [{
                "id": "unsafe", "parent_intent_id": "planner", "title": "unsafe", "goal": "unsafe",
                "gate_id": "sh -c arbitrary", "scopes": ["business/a"]}]})
        self.assertEqual(self.store.get_snapshot(include_fs_scan=False)["graph_revision"], revision)

    def test_explicit_approval_tuple(self) -> None:
        self.goal("tuple", scopes=["packages/web"])
        self.candidate("tuple", "packages/web/cockpit_v2.go", "package web\n")
        self.assertFalse(self.integrate("tuple")[0])
        review = self.store.get_intent_detail("tuple")
        base, tree = review["review_base_sha"], review["review_tree_sha"]
        for partial in ({"base_sha": base}, {"final_tree_sha": tree}):
            with self.subTest(partial=partial), self.assertRaises(TypeError):
                self.store.approve_candidate("tuple", review["candidate_sha"], **partial,
                                             approved_by="owner", approval_channel="cli")
        for wrong_base, wrong_tree in [("0" * 40, tree), (base, "0" * 40), ("", tree), (base, "")]:
            with self.assertRaises(ValueError):
                self.store.approve_candidate("tuple", review["candidate_sha"], base_sha=wrong_base,
                                             final_tree_sha=wrong_tree, approved_by="owner", approval_channel="cli")
        approved = self.store.approve_candidate("tuple", review["candidate_sha"], base_sha=base,
                                                final_tree_sha=tree, approved_by="owner", approval_channel="cli")
        self.assertEqual((approved["approved_candidate_sha"], approved["approved_base_sha"], approved["approved_tree_sha"]),
                         (review["candidate_sha"], base, tree))

    def test_approval_cli_requires_each_reviewed_sha(self) -> None:
        cmd = [sys.executable, str(FORGE_DIR / "cli.py"), "--repo", str(self.repo), "--db", str(self.store.db_path),
               "approve-candidate", "review"]
        flags = ("--sha", "--base-sha", "--tree-sha")
        for omitted in flags:
            with self.subTest(omitted=omitted):
                args = [arg for flag in flags if flag != omitted for arg in (flag, "a" * 40)]
                result = subprocess.run(cmd + args, capture_output=True, text=True, check=False)
                self.assertEqual(result.returncode, 2)
                self.assertIn("required", result.stderr)
                self.assertIn(omitted, result.stderr.split("required:")[-1])

    def test_approval_expires_when_target_base_moves(self) -> None:
        self.goal("moved", scopes=["cmd/ayinosd"])
        self.candidate("moved", "cmd/ayinosd/authority.go", "package main\n")
        self.assertFalse(self.integrate("moved")[0])
        detail = self.store.get_intent_detail("moved")
        self.store.approve_candidate("moved", detail["candidate_sha"], base_sha=detail["review_base_sha"],
                                     final_tree_sha=detail["review_tree_sha"], approved_by="owner", approval_channel="cli")
        self.write(self.repo, "business/other.txt", "other\n")
        base = self.commit(self.repo, "advance target")
        self.assertFalse(self.integrate("moved")[0])
        updated = self.store.get_intent_detail("moved")
        self.assertEqual(updated["status"], "awaiting_approval")
        self.assertEqual(updated["review_base_sha"], base)
        self.assertNotEqual(detail["review_tree_sha"], updated["review_tree_sha"])

    def test_approval_expires_when_final_tree_changes(self) -> None:
        self.goal("tree-drift", scopes=["cmd/ayinosd"])
        self.candidate("tree-drift", "cmd/ayinosd/authority.go", "package main\n")
        self.assertFalse(self.integrate("tree-drift")[0])
        reviewed = self.store.get_intent_detail("tree-drift")
        self.store.approve_candidate("tree-drift", reviewed["candidate_sha"], base_sha=reviewed["review_base_sha"],
                                     final_tree_sha=reviewed["review_tree_sha"], approved_by="owner", approval_channel="cli")

        def different_tidy(tree: Path, paths: list[str], env: dict[str, str]) -> set[str]:
            self.write(tree, "cmd/go.mod", "module fixture\n")
            return {"cmd/go.mod"}

        with patch("autopilot._tidy_modules", different_tidy):
            self.assertFalse(self.integrate("tree-drift")[0])
        current = self.store.get_intent_detail("tree-drift")
        self.assertEqual(current["status"], "awaiting_approval")
        self.assertEqual(current["candidate_sha"], reviewed["candidate_sha"])
        self.assertEqual(current["review_base_sha"], reviewed["review_base_sha"])
        self.assertNotEqual(current["review_tree_sha"], reviewed["review_tree_sha"])

    def test_ring0_paths_require_candidate_approval(self) -> None:
        head = self.git(self.repo, "rev-parse", "HEAD")
        for intent_id, path, content in (
            ("envoy-iam", "registry/iam/envoys.yaml", "ring_classification: ring0_human_only\n"),
            ("egress", "registry/providers/egress-policy.yaml", 'schema_version: "1.0"\n'),
            ("sentinel", "packages/vessel/sentinel.go", "package vessel\n"),
            ("loader", "packages/vessel/egress_policy.go", "package vessel\n"),
            ("axis", "packages/axis/guard.go", "package axis\n"),
            ("canary-control", "cmd/ayinosd/rsi_canary.go", "fixture change\n"),
            ("lens-storage", "packages/lens/lens.go", "fixture change\n"),
            ("lens-evolution", "packages/lens/evolution.go", "fixture change\n"),
            ("embed-prod", "packages/web/embed_prod.go", "fixture change\n"),
            ("webdist-bundle", "packages/web/webdist/assets/bundle.js", "fixture change\n"),
            ("shared-api", "apps/cockpit/packages/ui-shared/src/api.ts", "fixture change\n"),
            ("shared-controls", "apps/cockpit/packages/ui-shared/src/primitives.tsx", "fixture change\n"),
            ("browser-views", "apps/cockpit/apps/web-cockpit/src/views.tsx", "fixture change\n"),
            ("ide-entry", "apps/cockpit/apps/ide-mcp-app/src/main.tsx", "fixture change\n"),
            ("feishu-api", "adapters/feishu/openapi.go", "fixture change\n"),
            ("feishu-callback", "adapters/feishu/callback.go", "fixture change\n"),
            ("feishu-cards", "adapters/feishu/cardkit.go", "fixture change\n"),
            ("feishu-bridge", "adapters/feishu/bridge.go", "fixture change\n"),
            ("feishu-outbox", "adapters/feishu/outbox.go", "fixture change\n"),
            ("feishu-wsclient", "adapters/feishu/wsclient.go", "fixture change\n"),
            ("feishu-websocket", "adapters/feishu/websocket.go", "fixture change\n"),
            ("feishu-pbbp2", "adapters/feishu/pbbp2.go", "fixture change\n"),
            ("feishu-inbox", "adapters/feishu/inbox.go", "fixture change\n"),
            ("feishu-thread", "adapters/feishu/thread.go", "fixture change\n"),
            ("lens-evidence", "packages/lens/rsi_evidence.go", "fixture change\n"),
            ("lens-digest", "packages/lens/rsi_digest.go", "fixture change\n"),
        ):
            with self.subTest(path=path):
                self.goal(intent_id, scopes=[path])
                self.candidate(intent_id, path, content)
                ok, reason, _, paths = self.integrate(intent_id)
                self.assertFalse(ok)
                self.assertEqual(reason, "Candidate awaits protected-path approval")
                self.assertEqual(paths, [path])
                self.assertEqual(self.store.get_intent_detail(intent_id)["status"], "awaiting_approval")
                self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), head)

    def test_f0_04_squash_conflict_and_reconcile_after_ref_publish(self) -> None:
        self.goal("conflict")
        run, tree = self.start_candidate("conflict")
        self.write(tree, "business/first.txt", "first")
        self.commit(tree, "first candidate commit")
        self.write(tree, "business/conflict.txt", "worker\n")
        self.commit(tree, "second candidate commit")
        self.store.finish_run(run, exit_code=0)
        self.write(self.repo, "business/conflict.txt", "target\n")
        current = self.commit(self.repo, "advance target")
        self.assertFalse(self.integrate("conflict")[0])
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), current)
        self.assertFalse((self.repo / "business/first.txt").exists())

        self.goal("crash")
        run, tree = self.start_candidate("crash")
        self.write(tree, "business/a.txt", "first")
        self.commit(tree, "first")
        self.write(tree, "business/b.txt", "second")
        candidate = self.commit(tree, "second")
        self.store.finish_run(run, exit_code=0, head_commit=candidate)
        with patch("autopilot._sync_checkout", side_effect=RuntimeError("power loss")):
            with self.assertRaisesRegex(RuntimeError, "power loss"):
                self.integrate("crash")
        self.assertEqual(self.git(self.repo, "rev-list", "--count", f"{current}..HEAD"), "1")
        self.assertEqual(self.store.get_intent_detail("crash")["receipts"], [])
        self.assertFalse((self.repo / "business/a.txt").exists())
        self.assertEqual(len(reconcile_pending_integrations(self.store)["committed"]), 1)
        recovered = self.store.get_intent_detail("crash")
        self.assertEqual(recovered["status"], "verified")
        receipt, = recovered["receipts"]
        self.assertEqual(receipt["candidate_sha"], recovered["candidate_sha"])
        self.assertEqual(self.git(self.repo, "rev-parse", f"{receipt['candidate_sha']}^{{tree}}"),
                         self.git(self.repo, "rev-parse", f"{candidate}^{{tree}}"))
        self.assertEqual(self.git(self.repo, "rev-parse", f"{receipt['candidate_sha']}^"), current)
        self.assertEqual(receipt["integrated_sha"], self.git(self.repo, "rev-parse", "HEAD"))
        self.assertEqual(reconcile_pending_integrations(self.store)["committed"], [])
        self.assertEqual(self.git(self.repo, "status", "--porcelain"), "")
        self.assertTrue((self.repo / "business/a.txt").exists())

    def test_f1_01_f1_02_concurrent_claim_late_callback_and_stale_generation(self) -> None:
        intent = self.goal("race")
        revision = intent["revision"]

        def claim() -> str:
            try:
                return self.store.claim_run("race", revision)
            except ValueError:
                return ""

        with ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(lambda _: claim(), range(2)))
        old, = [run_id for run_id in results if run_id]
        self.store.finish_run(old, exit_code=1, interrupted=True)
        self.store.requeue_intent("race")
        current = self.store.claim_run("race", self.store.get_intent_detail("race")["revision"])
        self.store.mark_run_started(old, 12345)
        self.store.finish_run(old, exit_code=0)
        self.assertEqual(self.store.get_intent_detail("race")["active_run_id"], current)
        self.assertEqual(self.store.get_intent_detail("race")["status"], "running")
        archived = next(run for run in self.store.get_intent_detail("race")["runs"] if run["id"] == old)
        self.assertEqual(archived["status"], "completed")
        settings = dict(mode="static", target_milestone="BUILD", target_branch="main", max_parallel=1, max_retries=1)
        previous = self.store.claim_daemon("old", **settings)
        now = self.store.claim_daemon("new", **settings)
        self.store.update_autopilot_state(generation=now, pid=987)
        self.store.pause_daemon()
        self.store.update_autopilot_state(generation=previous, pid=0, status="running")
        self.store.update_autopilot_state(generation=now, status="running", last_event="stale tick")
        ap = self.store.get_autopilot_state()
        self.assertEqual((ap["generation"], ap["pid"], ap["desired_state"]), (now, 987, "paused"))
        self.assertNotEqual(ap["last_event"], "stale tick")

    def test_f1_04_f2_01_f2_02_inheritance_supersession_and_fact_lifecycle(self) -> None:
        self.goal("parent", gate="aggregate")
        self.goal("downstream", deps=["parent"])
        operations = {"decompose_intents": [
            {"id": f"child-{side}", "parent_intent_id": "parent", "title": side, "goal": side,
             "scopes": [f"business/{side}.txt"], "gate_id": "pass"} for side in ("left", "right")
        ], "new_facts": [{"intent_id": "parent", "fact_type": "hint", "title": "hint", "body": "do both"}]}
        revision = self.store.get_snapshot(include_fs_scan=False)["graph_revision"]
        result = apply_planner_mutation(self.store, operations, event_id="split", expected_graph_revision=revision)
        self.assertEqual(result, apply_planner_mutation(self.store, operations, event_id="split", expected_graph_revision=revision))
        self.assertEqual(self.store.get_intent_detail("parent")["status"], "decomposed")
        for side in ("left", "right"):
            child = self.store.get_intent_detail(f"child-{side}")
            self.assertEqual((child["stage_id"], child["domain_id"], child["gate_id"]),
                             ("BUILD", "D0", "pass"))
        self.candidate("child-left", "business/left.txt", "left")
        self.assertTrue(self.integrate("child-left")[0])
        self.assertEqual(self.store.get_intent_detail("parent")["status"], "decomposed")
        self.candidate("child-right", "business/right.txt", "right")
        step_autopilot(self.store, planner_fn=None)
        self.assertEqual(self.store.get_intent_detail("parent")["status"], "verified")
        self.assertEqual(self.store.get_intent_detail("downstream")["status"], "ready")

        self.goal("broken", gate="repair")
        self.candidate("broken", "business/fix.txt", "broken")
        self.assertFalse(self.integrate("broken")[0])
        old_blocker = self.store.get_intent_detail("broken")["facts"][0]
        self.goal("unrelated", gate="repair")
        self.store.set_intent_status("unrelated", "blocked")
        unrelated = self.store.record_fact(title="older blocker", body="still active",
                                            fact_type="blocker", intent_id="unrelated")
        for n in range(25):
            self.store.record_fact(title=f"hint {n}", body="newer", fact_type="hint", intent_id="unrelated")
        apply_planner_mutation(self.store, {"repair_intents": [
            {"id": "fix", "parent_intent_id": "broken", "title": "Fix", "goal": "Correct candidate"}
        ]})
        child = self.store.get_intent_detail("fix")
        self.assertEqual(child["frozen_base_sha"], self.store.get_intent_detail("broken")["candidate_sha"])
        self.assertEqual(child["scopes"], ["business"])
        self.candidate("fix", "business/fix.txt", "fixed")
        step_autopilot(self.store, planner_fn=None)
        repaired = self.store.get_intent_detail("broken")
        self.assertEqual(repaired["status"], "verified")
        old = next(fact for fact in repaired["facts"] if fact["id"] == old_blocker["id"])
        self.assertEqual(old["lifecycle"], "resolved")
        self.assertEqual(self.store.get_intent_detail("unrelated")["status"], "blocked")

        self.goal("old")
        self.goal("replacement")
        self.goal("consumer", deps=["old"])
        apply_planner_mutation(self.store, {"supersede_intents": [
            {"id": "old", "replacement_id": "replacement", "reason": "Preserve the downstream dependency"}
        ]})
        self.assertEqual(self.store.get_intent_detail("old")["status"], "superseded")
        self.assertEqual(self.store.get_intent_detail("consumer")["depends_on"], ["replacement"])
        self.store.upsert_stage("EMPTY", "Empty stage", 120)
        snap = self.store.get_snapshot(include_fs_scan=False)
        self.assertIn(unrelated["id"], {fact["id"] for fact in snap["active_blockers"]})
        self.assertNotIn(old_blocker["id"], {fact["id"] for fact in snap["active_blockers"]})
        self.assertTrue(any(stage["id"] == "EMPTY" and stage["status"] == "pending" and stage["counts"]["total"] == 0
                            for stage in snap["stages"]))
        self.assertEqual({edge["kind"] for edge in snap["typed_edges"]},
                         {"contains", "decomposes", "repairs", "depends", "supersedes", "blocks", "proves"})
        self.assertEqual(self.store.resolve_fact(unrelated["id"], "human:test")["lifecycle"], "resolved")

    def test_planner_unknown_dependency_rolls_back_batch_and_escalation(self) -> None:
        self.goal("target")
        revision = self.store.get_snapshot(include_fs_scan=False)["graph_revision"]
        with self.assertRaises(ValueError):
            apply_planner_mutation(self.store, {"decompose_intents": [
                {"id": "child", "parent_intent_id": "target", "title": "child", "goal": "child",
                 "scopes": ["business/child"], "depends_on": ["missing"]}
            ]})
        self.assertEqual(self.store.get_snapshot(include_fs_scan=False)["graph_revision"], revision)
        self.assertEqual(self.store.get_intent_detail("target")["status"], "ready")
        self.assertEqual(select_worker_model({"worker_kind": "codex"}, prior_runs=0), ("gpt-6.2-sol", False))
        self.assertEqual(select_worker_model({"worker_kind": "codex"}, prior_runs=1), ("gpt-6.2-astra", True))

    def test_gate_cannot_read_host_file(self) -> None:
        secret = self.root / "host-only.txt"
        secret.write_text("private fixture", encoding="utf-8")
        command = (
            "from pathlib import Path\n"
            f"try:\n    Path({str(secret)!r}).read_text()\n"
            "except PermissionError:\n    pass\n"
            "else:\n    raise AssertionError('host file readable')"
        )
        self.store.gate_registry["confined"] = ((sys.executable, "-c", command),)
        self.goal("confined", gate="confined")
        self.candidate("confined", "business/confined.txt", "confinement works")
        self.assertTrue(self.integrate("confined")[0])

    def test_tidy_failure_and_stale_target_cas_leave_no_partial_commit(self) -> None:
        self.write(self.repo, "business/go.mod", "module example.com/forge-test\n\ngo 1.23\n")
        self.commit(self.repo, "start Go module")
        self.goal("tidy", scopes=["business"])
        self.candidate("tidy", "business/go.mod", "invalid module directive\n")
        head = self.git(self.repo, "rev-parse", "HEAD")
        ok, reason, _, _ = self.integrate("tidy")
        self.assertFalse(ok)
        self.assertIn("go mod tidy failed", reason)
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), head)

        self.goal("cas")
        self.candidate("cas", "business/cas.txt", "candidate")
        prepare = self.store.prepare_integration

        def move_target(*args: object) -> str:
            pending = prepare(*args)
            self.write(self.repo, "external.txt", "independent target writer")
            self.commit(self.repo, "concurrent advancement")
            return pending

        with patch.object(ForgeStore, "prepare_integration", side_effect=move_target):
            self.assertFalse(self.integrate("cas")[0])
        self.assertEqual(self.git(self.repo, "rev-list", "--count", f"{head}..HEAD"), "1")
        self.assertFalse((self.repo / "business/cas.txt").exists())
        self.assertEqual(self.store.pending_integrations(), [])
        self.assertTrue(self.integrate("cas")[0])

    def test_launch_failure_releases_claim_and_target_budget_is_shared(self) -> None:
        self.goal("budget")
        with patch("worker.subprocess.Popen", side_effect=OSError("injected launch failure")) as launch:
            # Git preparation also uses subprocess.Popen. Supply the already
            # verified worktree so the injection reaches the wrapper launch.
            with patch("worker.ensure_worktree", return_value=(self.repo, "main", "1" * 40)):
                with self.assertRaises(OSError):
                    dispatch_worker(self.store, intent_id="budget", prompt="test", worktree_root=self.root)
            launch.assert_called_once()
        failed = self.store.get_intent_detail("budget")
        self.assertEqual(failed["status"], "failed")
        self.assertIsNone(failed["active_run_id"])
        apply_planner_mutation(self.store, {"decompose_intents": [
            {"id": "budget-child", "parent_intent_id": "budget", "title": "Child", "goal": "Shared budget",
             "scopes": ["business/budget.txt"]}
        ]})
        for attempt in range(5):
            child = self.store.get_intent_detail("budget-child")
            run = self.store.claim_run("budget-child", child["revision"])
            self.store.finish_run(run, exit_code=1)
            if attempt < 4:
                self.store.requeue_intent("budget-child")
        with self.assertRaisesRegex(ValueError, "budget exhausted"):
            self.store.requeue_intent("budget-child")

    def test_migrate_live_database_twice_without_history_loss(self) -> None:
        real = Path("/tmp/ayinos-forge-live-copy.db")
        try:
            with real.open("rb"):
                pass
        except (FileNotFoundError, PermissionError):
            self.skipTest("Live database copy is supplied outside the gate sandbox on AyinServer")
        destination = self.root / "live.db"
        with closing(sqlite3.connect(f"file:{real}?mode=ro", uri=True)) as source, closing(sqlite3.connect(destination)) as copy:
            source.backup(copy)
        tables = ("intents", "facts", "worker_runs", "intent_deps", "digests", "traces_fts")
        with closing(sqlite3.connect(destination)) as conn:
            columns = {table: [row[1] for row in conn.execute(f"PRAGMA table_info({table})")] for table in tables}
            # Stage and verification metadata may be backfilled, while historical
            # payloads and identities must survive byte-for-byte.
            selected = {"intents": "id,status,title,goal,summary_fact,head_commit,created_at",
                        "digests": "id,milestone,title,created_at"}
            queries = {table: f"SELECT {selected.get(table, ','.join(columns[table]))} FROM {table} ORDER BY rowid"
                       for table in tables}
            before = {table: conn.execute(query).fetchall() for table, query in queries.items()}
        migrated = ForgeStore(destination, self.repo)
        first = migrated.get_snapshot(include_fs_scan=False, include_git_info=False)
        again = ForgeStore(destination, self.repo)
        second = again.get_snapshot(include_fs_scan=False, include_git_info=False)
        for key in ("intents", "graph_revision", "stages", "facts", "gate_receipts", "recent_runs"):
            self.assertEqual(first[key], second[key])
        with closing(sqlite3.connect(destination)) as conn:
            self.assertEqual(conn.execute("PRAGMA integrity_check").fetchone()[0], "ok")
            self.assertEqual(conn.execute("PRAGMA foreign_key_check").fetchall(), [])
            self.assertEqual(before, {table: conn.execute(query).fetchall() for table, query in queries.items()})
            self.assertEqual(conn.execute("SELECT count(*) FROM gate_receipts").fetchone()[0], 0)
            self.assertEqual(conn.execute("""SELECT count(*) FROM intents WHERE status='verified'
                                             AND verification_source!='legacy'""").fetchone()[0], 0)

    def test_f0_02_candidate_ref_cuts_off_unscanned_ancestor_secret(self) -> None:
        self.goal("clean-history", scopes=["ops/ayin-forge"])
        base = self.git(self.repo, "rev-parse", "HEAD")
        run, tree = self.start_candidate("clean-history")
        secret = "sk-" + "9988776655" + "aabbccddeeffgghh"
        self.write(tree, "ops/ayin-forge/temp_secret.txt", f"TOKEN={secret}\n")
        self.commit(tree, "accidental intermediate secret")
        (tree / "ops/ayin-forge/temp_secret.txt").unlink()
        self.write(tree, "ops/ayin-forge/clean_guard.py", "SAFE = True\n")
        raw_head = self.commit(tree, "remove secret and leave clean file")
        self.store.finish_run(run, exit_code=0, head_commit=raw_head)

        # Protected path pauses at awaiting_approval and freezes refs/forge/candidates/<sha>
        self.assertFalse(self.integrate("clean-history")[0])
        detail = self.store.get_intent_detail("clean-history")
        self.assertEqual(detail["status"], "awaiting_approval")
        cand_sha = detail["candidate_sha"]
        self.assertNotEqual(cand_sha, raw_head)
        # Candidate ref must have ONLY 1 sanitized commit on top of trusted base; zero ancestor secret reachable!
        cand_ref = f"refs/forge/candidates/{cand_sha}"
        self.assertEqual(self.git(self.repo, "rev-list", "--count", f"{base}..{cand_ref}"), "1")
        cand_log = self.git(self.repo, "log", "-p", f"{base}..{cand_ref}")
        self.assertNotIn(secret, cand_log)
        self.assertIn("SAFE = True", cand_log)

        self.store.approve_candidate("clean-history", cand_sha, base_sha=detail["review_base_sha"],
                                     final_tree_sha=detail["review_tree_sha"], approved_by="ayin", approval_channel="cli")
        self.assertTrue(self.integrate("clean-history")[0])
        target_log = self.git(self.repo, "log", "-p", f"{base}..HEAD")
        self.assertNotIn(secret, target_log)

    def test_f0_02_frozen_multiparent_candidate_rejected_and_sensitive_title_blocked(self) -> None:
        # 1. Pre-upgrade frozen multi-parent candidate SHA must be rejected rather than reused blindly.
        self.goal("legacy-cand", scopes=["ops/ayin-forge"])
        base = self.git(self.repo, "rev-parse", "HEAD")
        wt, branch, _ = ensure_worktree(self.repo, "D0", "legacy-cand", self.root / "worktrees")
        self.write(wt, "ops/ayin-forge/s1.py", "X = 1\n")
        self.git(wt, "add", "ops/ayin-forge/s1.py")
        self.git(wt, "commit", "-m", "intermediate commit 1")
        self.write(wt, "ops/ayin-forge/s2.py", "Y = 2\n")
        self.git(wt, "add", "ops/ayin-forge/s2.py")
        self.git(wt, "commit", "-m", "intermediate commit 2")
        deep_sha = self.git(wt, "rev-parse", "HEAD")
        with closing(sqlite3.connect(self.store.db_path)) as conn:
            conn.execute(
                "UPDATE intents SET status='verifying', base_commit=?, candidate_base_sha=?, candidate_sha=?, "
                "approved_candidate_sha=?, worktree_path=?, branch_name=? WHERE id='legacy-cand'",
                (base, base, deep_sha, deep_sha, str(wt), branch),
            )
            conn.commit()
        ok, summary, _, _ = self.integrate("legacy-cand")
        self.assertFalse(ok)
        self.assertIn("sole parent", summary)
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), base)

        # 2. Sensitive text in intent title must be rejected before entering Git commit history.
        secret_title = "Deploy key sk-" + "SensitiveTitleToken1234567890"
        self.store.upsert_intent(
            intent_id="bad-title", domain_id="D0", milestone="S1", stage_id="S1", scopes=["business/a"], gate_id="pass",
            title=secret_title, goal="test", depends_on=[],
        )
        self.candidate("bad-title", "business/a/ok.txt", "clean content\n")
        ok2, summary2, _, _ = self.integrate("bad-title")
        self.assertFalse(ok2)
        self.assertIn("Commit message failed sanitization gate", summary2)
        self.assertEqual(self.git(self.repo, "rev-parse", "HEAD"), base)

    def test_f0_03_approval_enforced_at_mcp_and_cli_boundaries(self) -> None:
        self.goal("boundary", scopes=["ops/ayin-forge"])
        self.candidate("boundary", "ops/ayin-forge/boundary.py", "OK = 1\n")
        self.assertFalse(self.integrate("boundary")[0])
        detail = self.store.get_intent_detail("boundary")
        self.assertEqual(detail["status"], "awaiting_approval")

        cli_path = FORGE_DIR / "cli.py"
        # 1. CLI without --sha must fail
        no_sha = subprocess.run(
            [sys.executable, str(cli_path), "--repo", str(self.repo), "--db", str(self.store.db_path), "approve-candidate", "boundary"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(no_sha.returncode, 0)

        # 2. CLI with --sha on non-TTY stdin (agent subprocess pipe) must fail
        non_tty = subprocess.run(
            [sys.executable, str(cli_path), "--repo", str(self.repo), "--db", str(self.store.db_path),
             "approve-candidate", "boundary", "--sha", detail["candidate_sha"],
             "--base-sha", detail["review_base_sha"], "--tree-sha", detail["review_tree_sha"]],
            stdin=subprocess.DEVNULL, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(non_tty.returncode, 0)
        self.assertIn("TTY", non_tty.stderr)

        # 3. Both agent MCP tool AND shared-transport UI MCP tool must reject approval
        html_file = self.root / "board.html"
        html_file.write_text("<!doctype html><html><body>ok</body></html>", encoding="utf-8")
        mcp = create_server(self.repo, self.store.db_path, html_file)

        async def _check_mcp() -> None:
            with self.assertRaises(Exception):
                await mcp.call_tool("forge_approve_candidate", {"intent_id": "boundary", "candidate_sha": detail["candidate_sha"]})
            with self.assertRaises(Exception):
                await mcp.call_tool("forge_ui_approve_candidate", {"intent_id": "boundary", "candidate_sha": detail["candidate_sha"]})

        asyncio.run(_check_mcp())
        self.assertEqual(self.store.get_intent_detail("boundary")["status"], "awaiting_approval")

        # 4. Interactive human TTY CLI with exact full SHA succeeds and derives OS approver identity
        master_fd, slave_fd = pty.openpty()
        try:
            tty_ok = subprocess.run(
                [sys.executable, str(cli_path), "--repo", str(self.repo), "--db", str(self.store.db_path),
                 "approve-candidate", "boundary", "--sha", detail["candidate_sha"],
                 "--base-sha", detail["review_base_sha"], "--tree-sha", detail["review_tree_sha"]],
                stdin=slave_fd, capture_output=True, text=True, check=False,
                env={**os.environ, "USER": "spoofed_user"},
            )
        finally:
            os.close(master_fd)
            os.close(slave_fd)
        self.assertEqual(tty_ok.returncode, 0, tty_ok.stderr)
        expected_user = pwd.getpwuid(os.getuid()).pw_name
        updated = self.store.get_intent_detail("boundary")
        self.assertEqual(updated["status"], "verifying")
        self.assertEqual(updated["approved_by"], expected_user)
        self.assertEqual(updated["approval_channel"], "cli")
        self.assertEqual(updated["approved_candidate_sha"], detail["candidate_sha"])
        self.assertTrue(self.integrate("boundary")[0])

    def test_p1_planner_patch_cannot_override_caller_graph_revision(self) -> None:
        self.goal("rev-root")
        stale_rev = self.store.get_snapshot(include_fs_scan=False)["graph_revision"]
        # Advance graph revision
        self.goal("rev-other")
        current_rev = self.store.get_snapshot(include_fs_scan=False)["graph_revision"]
        self.assertGreater(current_rev, stale_rev)

        # Patch payload injecting expected_graph_revision=None or current_rev must NOT bypass caller's stale_rev
        for forged_rev in (None, current_rev):
            with self.assertRaises(ValueError):
                apply_planner_mutation(
                    self.store,
                    {
                        "expected_graph_revision": forged_rev,
                        "new_facts": [{"intent_id": "rev-root", "fact_type": "hint", "title": "h", "body": "b"}],
                    },
                    expected_graph_revision=stale_rev,
                )
        self.assertEqual(self.store.get_snapshot(include_fs_scan=False)["graph_revision"], current_rev)

    def test_p1_synthetic_legacy_db_upgrade_without_external_file(self) -> None:
        legacy_db = self.root / "synthetic_legacy.db"
        now = "2026-12-07T00:00:00+08:00"
        with closing(sqlite3.connect(legacy_db)) as conn:
            conn.executescript(
                """
                CREATE TABLE domains (id TEXT PRIMARY KEY, code TEXT NOT NULL, name TEXT NOT NULL,
                    milestone_scope TEXT NOT NULL DEFAULT '', owner_paths_json TEXT NOT NULL DEFAULT '[]',
                    summary TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL);
                CREATE TABLE intents (id TEXT PRIMARY KEY, domain_id TEXT NOT NULL, milestone TEXT NOT NULL,
                    title TEXT NOT NULL, goal TEXT NOT NULL, acceptance_json TEXT NOT NULL DEFAULT '[]',
                    status TEXT NOT NULL DEFAULT 'queued', worker_kind TEXT NOT NULL DEFAULT 'codex',
                    assigned_model TEXT NOT NULL DEFAULT '', worktree_path TEXT NOT NULL DEFAULT '',
                    branch_name TEXT NOT NULL DEFAULT '', base_commit TEXT NOT NULL DEFAULT '',
                    contract_digest TEXT NOT NULL DEFAULT '', head_commit TEXT NOT NULL DEFAULT '',
                    files_touched_json TEXT NOT NULL DEFAULT '[]', summary_fact TEXT NOT NULL DEFAULT '',
                    created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
                CREATE TABLE intent_deps (intent_id TEXT NOT NULL, depends_on_id TEXT NOT NULL,
                    PRIMARY KEY (intent_id, depends_on_id));
                CREATE TABLE worker_runs (id TEXT PRIMARY KEY, intent_id TEXT NOT NULL, worker_kind TEXT NOT NULL,
                    model TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT 'worktree', pid INTEGER NOT NULL DEFAULT 0,
                    worktree_path TEXT NOT NULL DEFAULT '', command_preview TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'running', exit_code INTEGER, started_at TEXT NOT NULL,
                    finished_at TEXT NOT NULL DEFAULT '', diff_stat TEXT NOT NULL DEFAULT '',
                    stdout_tail TEXT NOT NULL DEFAULT '', log_path TEXT NOT NULL DEFAULT '');
                CREATE TABLE facts (id TEXT PRIMARY KEY, intent_id TEXT NOT NULL DEFAULT '',
                    domain_id TEXT NOT NULL DEFAULT '', fact_type TEXT NOT NULL, title TEXT NOT NULL,
                    body TEXT NOT NULL, evidence_ref TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL);
                CREATE TABLE digests (id TEXT PRIMARY KEY, milestone TEXT NOT NULL UNIQUE, title TEXT NOT NULL,
                    summary TEXT NOT NULL, member_intent_ids_json TEXT NOT NULL DEFAULT '[]',
                    fact_count INTEGER NOT NULL DEFAULT 0, active INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL);
                CREATE TABLE autopilot_state (id INTEGER PRIMARY KEY CHECK (id = 1), status TEXT NOT NULL DEFAULT 'idle',
                    target_milestone TEXT NOT NULL DEFAULT 'M3', target_branch TEXT NOT NULL DEFAULT 'main',
                    max_parallel INTEGER NOT NULL DEFAULT 2, max_retries INTEGER NOT NULL DEFAULT 2,
                    pid INTEGER NOT NULL DEFAULT 0, started_at TEXT NOT NULL DEFAULT '',
                    updated_at TEXT NOT NULL DEFAULT '', last_event TEXT NOT NULL DEFAULT '');
                CREATE VIRTUAL TABLE traces_fts USING fts5(kind, ref_id, intent_id, domain_id, title, body, tokenize='unicode61');
                """
            )
            conn.execute("INSERT INTO domains VALUES ('D0','D0','Core','M0','[]','',?)", (now,))
            conn.execute(
                "INSERT INTO intents (id,domain_id,milestone,title,goal,status,head_commit,created_at,updated_at) "
                "VALUES ('LEG-1','D0','M0','Legacy Done','Done','verified','abc1234',?,?)", (now, now)
            )
            conn.execute(
                "INSERT INTO intents (id,domain_id,milestone,title,goal,status,created_at,updated_at) "
                "VALUES ('LEG-2','D0','M1','Downstream','Pending','queued',?,?)", (now, now)
            )
            conn.execute("INSERT INTO intent_deps VALUES ('LEG-2','LEG-1')")
            conn.execute(
                "INSERT INTO facts VALUES ('F-OLD','LEG-2','D0','blocker','Legacy Blocker','Needs review','',?)",
                (now,),
            )
            conn.commit()

        s1 = ForgeStore(legacy_db, self.repo, gate_registry={"clean": ((sys.executable, "-c", "pass"),)})
        snap1 = s1.get_snapshot(include_fs_scan=False, include_git_info=False)
        s2 = ForgeStore(legacy_db, self.repo, gate_registry={"clean": ((sys.executable, "-c", "pass"),)})
        snap2 = s2.get_snapshot(include_fs_scan=False, include_git_info=False)
        self.assertEqual(snap1["graph_revision"], snap2["graph_revision"])
        self.assertEqual(s2.get_intent_detail("LEG-1")["verification_source"], "legacy")
        self.assertEqual(s2.get_intent_detail("LEG-1")["receipts"], [])
        self.assertIn("F-OLD", {b["id"] for b in snap2["active_blockers"]})
        self.assertTrue({"M0", "M1"}.issubset({st["id"] for st in snap2["stages"]}))
        # Unconfigured legacy downstream stays queued until assigned a registered gate and scope,
        # then unlocks to ready against its legacy-verified upstream LEG-1.
        self.assertEqual(s2.get_intent_detail("LEG-2")["status"], "queued")
        s2.resolve_fact("F-OLD", "human:cli")
        s2.upsert_intent(
            intent_id="LEG-2", domain_id="D0", milestone="M1", stage_id="M1", scopes=["business/a"], gate_id="clean",
            title="Downstream", goal="Pending", depends_on=["LEG-1"],
        )
        self.assertEqual(s2.get_intent_detail("LEG-2")["status"], "ready")


if __name__ == "__main__":
    unittest.main()
