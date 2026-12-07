"""Unit & contract tests for ayin-forge core (store, DAG, FTS5, worktree helper, MCP server)."""

from __future__ import annotations

import asyncio
import json
import sys
import tempfile
import unittest
from pathlib import Path

FORGE_DIR = Path(__file__).resolve().parents[1]
if str(FORGE_DIR) not in sys.path:
    sys.path.insert(0, str(FORGE_DIR))

from server import APP_URI, create_server
from store import ForgeStore
from worker import build_worker_command, slugify


class ForgeStoreTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.db = Path(self.tmp.name) / "forge.db"
        self.repo = Path("/home/ayin/Current_Works/AyinOS")
        self.store = ForgeStore(db_path=self.db, repo_path=self.repo)

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def test_seed_idempotent_and_ready_progression(self) -> None:
        self.assertTrue(self.store.seed_v01_if_empty())
        self.assertFalse(self.store.seed_v01_if_empty())

        snap = self.store.get_snapshot()
        self.assertEqual(len(snap["domains"]), 6)
        self.assertGreaterEqual(len(snap["intents"]), 12)

        # M0-1 starts running; M0-2 depends on M0-1 so stays queued until M0-1 verified
        m02 = self.store.get_intent_detail("M0-2")
        self.assertEqual(m02["status"], "queued")

        self.store.set_intent_status("M0-1", "verified", summary_fact="Core tested")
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
        self.assertIn("--add-dir", dsh_cmd)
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
        self.assertEqual(branch, "forge/d1-m1-1")
        self.assertTrue(len(base) >= 7)

        # Calling again reuses the existing worktree idempotently
        wt_path2, branch2, _ = ensure_worktree(repo, "D1", "M1-1", worktree_root=wt_root)
        self.assertEqual(wt_path, wt_path2)
        self.assertEqual(branch, branch2)

        subprocess.run(["git", "-C", str(repo), "worktree", "remove", "--force", str(wt_path)], check=True)

    def test_autopilot_end_to_end_chain_and_sanitization_block(self) -> None:
        import subprocess
        from autopilot import step_autopilot
        from worker import ensure_worktree

        repo = Path(self.tmp.name) / "ap_repo"
        wt_root = Path(self.tmp.name) / "ap_wts"
        db = Path(self.tmp.name) / "ap_forge.db"
        repo.mkdir()
        subprocess.run(["git", "-C", str(repo), "init", "-b", "main"], check=True, capture_output=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.email", "test@local"], check=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.name", "Test"], check=True)
        (repo / "README.md").write_text("root\n", encoding="utf-8")
        subprocess.run(["git", "-C", str(repo), "add", "README.md"], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-m", "init"], check=True, capture_output=True)

        ap_store = ForgeStore(db_path=db, repo_path=repo)
        ap_store.seed_v01_if_empty()
        # Reset M0-1 to ready and narrow M0-1/M0-2 verify cmds for fast test
        ap_store.set_intent_status("M0-1", "ready")
        ap_store.update_autopilot_state(status="running", target_milestone="M0", max_parallel=1, max_retries=1)

        dispatched: list[str] = []

        def fake_dispatcher(st: ForgeStore, **kwargs: object) -> dict[str, object]:
            iid = str(kwargs["intent_id"])
            dispatched.append(iid)
            detail = st.get_intent_detail(iid)
            wt_path, branch, base = ensure_worktree(repo, detail["domain_id"], iid, worktree_root=wt_root)
            # Simulate codex leaving a clean uncommitted artifact in the isolated worktree
            (wt_path / f"{iid.lower()}.txt").write_text(f"deliverable for {iid}\n", encoding="utf-8")
            run_id = f"RUN-fake-{iid}"
            st.create_worker_run(
                run_id=run_id,
                intent_id=iid,
                worker_kind="codex",
                model="fake",
                mode="worktree",
                pid=0,
                worktree_path=str(wt_path),
                branch_name=branch,
                base_commit=base,
                command_preview="fake",
                log_path="",
            )
            st.finish_worker_run(
                run_id=run_id,
                exit_code=0,
                diff_stat=f"{iid.lower()}.txt | 1 +",
                stdout_tail="done",
                full_trace_text="done",
            )
            return {"run_id": run_id, "worker_kind": "codex"}

        # Tick 1: dispatches M0-1 (which finishes immediately into verifying)
        step_autopilot(ap_store, dispatcher=fake_dispatcher, planner_fn=None, worktree_root=wt_root)
        self.assertEqual(dispatched, ["M0-1"])

        # Tick 2: verifies & merges M0-1 -> unlocks & dispatches M0-2
        step_autopilot(ap_store, dispatcher=fake_dispatcher, planner_fn=None, worktree_root=wt_root)
        self.assertEqual(ap_store.get_intent_detail("M0-1")["status"], "verified")
        self.assertTrue((repo / "m0-1.txt").exists())
        self.assertEqual(dispatched, ["M0-1", "M0-2"])

        # Tick 3: verifies & merges M0-2 -> reaches target M0 -> auto-completes + creates M0 digest!
        res3 = step_autopilot(ap_store, dispatcher=fake_dispatcher, planner_fn=None, worktree_root=wt_root)
        self.assertEqual(ap_store.get_intent_detail("M0-2")["status"], "verified")
        self.assertTrue((repo / "m0-2.txt").exists())
        self.assertEqual(res3["state"]["status"], "completed")
        digests = ap_store.get_snapshot()["digests"]
        self.assertTrue(any(d["milestone"] == "M0" for d in digests))

        # Now prove sanitization gate blocks secret leaks and stops retrying after max_retries=0
        ap_store.update_autopilot_state(status="running", target_milestone="M1", max_parallel=1, max_retries=0)

        def leaky_dispatcher(st: ForgeStore, **kwargs: object) -> dict[str, object]:
            iid = str(kwargs["intent_id"])
            detail = st.get_intent_detail(iid)
            wt_path, branch, base = ensure_worktree(repo, detail["domain_id"], iid, worktree_root=wt_root)
            (wt_path / "leak.txt").write_text("API=sk-1234567890abcdefghijklmnop\n", encoding="utf-8")
            run_id = f"RUN-leak-{iid}"
            st.create_worker_run(
                run_id=run_id, intent_id=iid, worker_kind="codex", model="fake", mode="worktree",
                pid=0, worktree_path=str(wt_path), branch_name=branch, base_commit=base,
                command_preview="fake", log_path="",
            )
            st.finish_worker_run(run_id=run_id, exit_code=0, diff_stat="leak.txt", stdout_tail="", full_trace_text="")
            return {"run_id": run_id, "worker_kind": "codex"}

        step_autopilot(ap_store, dispatcher=leaky_dispatcher, planner_fn=None, worktree_root=wt_root)
        step_autopilot(ap_store, dispatcher=leaky_dispatcher, planner_fn=None, worktree_root=wt_root)
        self.assertFalse((repo / "leak.txt").exists())
        self.assertEqual(ap_store.get_intent_detail("M1-1")["status"], "blocked")

    def test_planner_mutation_spawns_sub_intent_and_hint(self) -> None:
        from planner import apply_planner_mutation

        self.store.seed_v01_if_empty()
        self.store.set_intent_status("M0-1", "verified")
        self.store.set_intent_status("M0-2", "verified")
        res = apply_planner_mutation(
            self.store,
            {
                "replan_note": "Split M1-1 into targeted script audit + attach hint",
                "new_intents": [
                    {
                        "id": "M1-1a",
                        "domain_id": "D1",
                        "milestone": "M1",
                        "title": "核验脚本依赖拓扑",
                        "goal": "确认非 Hermes 脚本独立于 venv",
                        "acceptance": ["依赖清册完整"],
                        "depends_on": ["M0-2"],
                        "parent_intent_id": "M1-1",
                        "worker_kind": "dsh",
                        "priority": 9,
                        "prompt_template": "盘点脚本",
                        "verify_cmd": "",
                    }
                ],
                "update_intents": [{"id": "M1-1", "priority": 8, "worker_kind": "", "prompt_append": "注意脱敏"}],
                "new_facts": [
                    {
                        "intent_id": "M1-1",
                        "domain_id": "D1",
                        "fact_type": "hint",
                        "title": "优先避开生产 venv 写操作",
                        "body": "36 个 systemd 单元硬编码引用 ~/.hermes venv，严禁删改",
                        "evidence_ref": "docs/audits/audit-1-hermes-and-control-planes.md",
                    }
                ],
            },
        )
        self.assertEqual(res["added_intents"], ["M1-1a"])
        self.assertEqual(len(res["added_facts"]), 1)
        sub = self.store.get_intent_detail("M1-1a")
        self.assertEqual(sub["parent_intent_id"], "M1-1")
        self.assertEqual(sub["status"], "ready")
        self.assertEqual(sub["priority"], 9)
        snap = self.store.get_snapshot()
        self.assertGreater(snap["domains"][0]["real_coverage"]["total_files"], 0)

    def test_mcp_server_tools_and_ui_resource(self) -> None:
        html_file = Path(self.tmp.name) / "board.html"
        html_file.write_text("<!doctype html><html><body>ok</body></html>", encoding="utf-8")
        mcp = create_server(self.repo, self.db, html_file)

        async def _verify() -> None:
            tools = await mcp.list_tools()
            tool_map = {t.name: t for t in tools}
            self.assertIn("open_forge_board", tool_map)
            self.assertIn("forge_ui_snapshot", tool_map)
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


if __name__ == "__main__":
    unittest.main()
