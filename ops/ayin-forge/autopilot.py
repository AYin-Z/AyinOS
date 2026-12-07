"""ARTEX-style stateless event-driven autonomous orchestrator for ayin-forge.

Continuously drives the AyinOS Intent DAG in the background:
1. Reaps finished workers and reconciles crashed PIDs.
2. Verifies completed worktrees (sanitization gate + intent verify_cmd).
3. Auto-commits uncommitted sandbox edits, merges/cherry-picks cleanly into target branch,
   cleans temporary worktrees, distills Verified Facts into FTS5, and unlocks downstream intents.
4. Auto-retries failures up to max_retries with concise error context before marking blocked.
5. Dispatches up to max_parallel ready intents (<= target_milestone) with compressed upstream facts.
"""

from __future__ import annotations

import argparse
import os
import re
import shutil
import signal
import subprocess
import sys
import time
from pathlib import Path
from typing import Any, Callable

from planner import run_stateless_planner_tick
from store import ForgeStore, git_head_info, utc_now_iso
from worker import DEFAULT_WORKTREE_ROOT, SHARED_DOC_FILES, cleanup_worktree, dispatch_worker, is_pid_alive

MILESTONE_ORDER: dict[str, int] = {"M0": 0, "M1": 1, "M2": 2, "M3": 3, "M4": 4, "M5": 5}

IP_RE = re.compile(r"\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b")
SECRET_RE = re.compile(
    r"(sk-[A-Za-z0-9]{20,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|cli_[a-f0-9]{16,}|BEGIN [A-Z ]+ PRIVATE KEY)"
)


def milestone_rank(milestone: str) -> int:
    return MILESTONE_ORDER.get(milestone.upper(), 99)


def check_sanitization(worktree: Path, files: list[str]) -> list[str]:
    """Return list of sanitization violations across changed text files."""
    issues: list[str] = []
    for rel in files:
        p = worktree / rel
        if not p.exists() or p.is_dir() or p.stat().st_size > 2_000_000:
            continue
        try:
            text = p.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        for m in IP_RE.finditer(text):
            a, b, c, d = map(int, m.groups())
            if any(x > 255 for x in (a, b, c, d)):
                continue
            if a in (0, 10, 127) or (a == 192 and b == 168) or (a == 172 and 16 <= b <= 31) or (a == 100 and 64 <= b <= 127):
                continue
            issues.append(f"non-private IP {m.group(0)} in {rel}")
        for m in SECRET_RE.finditer(text):
            issues.append(f"secret pattern {m.group(0)[:14]}... in {rel}")
    return issues


def _git(cwd: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["git", "-C", str(cwd), *args], capture_output=True, text=True, check=False)


def _find_go_bin() -> str | None:
    snap_go = Path("/snap/go/current/bin/go")
    if snap_go.exists():
        return str(snap_go)
    return shutil.which("go")


def _discover_touched_go_modules(wt: Path, changed_files: list[str], verify_cmd: str) -> list[Path]:
    """Find Go module roots touched by changed_files or explicitly targeted in verify_cmd."""
    mods: set[Path] = set()
    wt_resolved = wt.resolve()
    for rel in changed_files:
        p = (wt / rel).resolve()
        cur = p if p.is_dir() else p.parent
        while True:
            if (cur / "go.mod").is_file():
                mods.add(cur)
                break
            if cur == wt_resolved or cur.parent == cur:
                break
            cur = cur.parent

    for match in re.finditer(r"(?:cd\s+|--module\s+)([A-Za-z0-9_./-]+)", verify_cmd):
        cand = (wt / match.group(1)).resolve()
        if (cand / "go.mod").is_file():
            mods.add(cand)
    return sorted(mods)


def sync_go_modules(wt: Path, changed_files: list[str], verify_cmd: str, intent_id: str) -> list[str]:
    """Host-side deterministic `go mod tidy` for touched Go modules before verify_cmd."""
    mods = _discover_touched_go_modules(wt, changed_files, verify_cmd)
    if not mods:
        return []
    go_bin = _find_go_bin()
    if not go_bin:
        return []

    env = dict(os.environ)
    env.setdefault("GOCACHE", "/tmp/ayinos-go-cache")
    synced_files: list[str] = []
    for mod_dir in mods:
        subprocess.run(
            [go_bin, "mod", "tidy"],
            cwd=str(mod_dir),
            env=env,
            capture_output=True,
            text=True,
            timeout=90,
            check=False,
        )

    dirty = [ln for ln in _git(wt, "status", "--porcelain").stdout.splitlines() if ln.strip()]
    if dirty:
        _git(wt, "add", "-A")
        cproc = _git(wt, "commit", "-m", f"chore({intent_id.lower()}): sync go.mod/go.sum dependencies")
        if cproc.returncode == 0:
            diff_out = _git(wt, "diff", "--name-only", "HEAD~1..HEAD").stdout.splitlines()
            synced_files = [f.strip() for f in diff_out if f.strip()]
    return synced_files


DEFAULT_FAST_MODEL = "gpt-6.1-terra"
DEFAULT_ESCALATION_MODEL = "gpt-6.2-astra"


def select_worker_model(item: dict[str, Any], *, prior_runs: int = 0) -> tuple[str, bool]:
    """Select worker model with automatic retry escalation (fast -> high-reasoning)."""
    worker_kind = str(item.get("worker_kind") or "codex")
    if worker_kind != "codex":
        return str(item.get("assigned_model") or ""), False
    assigned = str(item.get("assigned_model") or DEFAULT_FAST_MODEL)
    retries = int(item.get("retry_count") or 0)
    if (retries >= 1 or prior_runs >= 1) and assigned == DEFAULT_FAST_MODEL:
        return DEFAULT_ESCALATION_MODEL, True
    return assigned, False


def build_stateless_prompt(store: ForgeStore, intent: dict[str, Any], *, escalated: bool = False) -> str:
    """Assemble compact stateless prompt with upstream verified facts (no bloated raw logs)."""
    parts: list[str] = []
    upstream_facts = store.get_upstream_facts(intent["id"])
    if upstream_facts:
        parts.append("【上游已验收事实（压缩上下文）】")
        for f in upstream_facts:
            ref = f"（证据: {f['evidence_ref']}）" if f.get("evidence_ref") else ""
            parts.append(f"- [{f['intent_id']}/{f['fact_type']}] {f['title']}: {f['body']}{ref}")
        parts.append("")

    if intent.get("prompt_template"):
        parts.append("【本意图施工要求】")
        parts.append(str(intent["prompt_template"]))
    else:
        parts.append("【本意图施工要求】")
        parts.append(f"完成意图 {intent['id']}（{intent['title']}）：{intent['goal']}")

    if intent.get("verify_cmd"):
        parts.append(f"\n【自动化验收门禁】\n合入前将在本 Worktree 执行：`{intent['verify_cmd']}`，请确保运行全绿。")

    if intent.get("last_error"):
        parts.append(f"\n【上一次尝试失败原因（请针对修复）】\n{intent['last_error']}")

    if escalated:
        parts.append(
            "\n【重试升档执行要求】前一次轻模型中途停步未能跑通全部验收项，本次已自动升级为高推理模型。"
            "请基于当前工作树已有代码，一次性补齐所有剩余功能与测试用例，亲自执行完整验收命令确认 100% 全绿后再结束（禁止只修局部就提前退出）。"
        )

    doc_rule = ""
    if str(intent.get("milestone") or "").upper() != "M5":
        doc_rule = (
            "严禁修改根目录 `CHANGELOG.md` 或 `docs/project/status.md`（避免并行合入冲突，全局状态与变更日志由终审阶段统一收口）；"
        )
    parts.append(
        "\n【硬红线】严禁写入密钥/Token/非私网公网 IP；严禁修改或触碰宿主机现役服务或其他仓库；"
        + doc_rule
        + "仅修改本意图负责的文件路径（如无法在沙箱内执行 git commit，请保持工作树文件完整干净，Autopilot 将自动同步 Go 依赖并验收提交）。"
    )
    return "\n".join(parts)


def verify_and_integrate_intent(
    store: ForgeStore,
    intent: dict[str, Any],
    *,
    target_branch: str = "main",
) -> tuple[bool, str, str, list[str]]:
    """Verify worktree candidate, sync Go deps, commit/merge cleanly to target_branch, and remove worktree.

    Returns (ok, message, merged_commit_short, changed_files).
    """
    iid = str(intent["id"])
    wt_raw = str(intent.get("worktree_path") or "")
    branch = str(intent.get("branch_name") or "")
    base_commit = str(intent.get("base_commit") or "")
    wt = Path(wt_raw) if wt_raw else store.repo_path

    if not wt.exists():
        return False, f"Worktree missing: {wt}", "", []

    # 1. Stage & commit uncommitted changes inside worktree (handles codex read-only .git sandbox)
    status_proc = _git(wt, "status", "--porcelain")
    dirty_lines = [ln for ln in status_proc.stdout.splitlines() if ln.strip()]
    if dirty_lines:
        add_proc = _git(wt, "add", "-A")
        if add_proc.returncode != 0:
            return False, f"git add failed: {add_proc.stderr.strip()}", "", []
        msg = f"feat({iid.lower()}): {intent['title']}"
        commit_proc = _git(wt, "commit", "-m", msg)
        if commit_proc.returncode != 0:
            return False, f"git commit in worktree failed: {commit_proc.stderr.strip()}", "", []

    # 2. Compute commits strictly ahead of target_branch (or base_commit fallback)
    if target_branch and _git(wt, "rev-parse", "--verify", target_branch).returncode == 0:
        rev_range = f"{target_branch}..HEAD"
        diff_range = f"{target_branch}...HEAD"
    else:
        rev_range = f"{base_commit}..HEAD" if base_commit else "HEAD~1..HEAD"
        diff_range = rev_range

    commits_proc = _git(wt, "rev-list", "--reverse", rev_range)
    commits = [c.strip() for c in commits_proc.stdout.splitlines() if c.strip()]
    if not commits:
        return False, "Worker exited 0 but produced zero file changes or commits", "", []

    files_proc = _git(wt, "diff", "--name-only", diff_range)
    changed_files = [f.strip() for f in files_proc.stdout.splitlines() if f.strip()]

    verify_cmd = str(intent.get("verify_cmd") or "").strip()

    # 2.5 Reject doc-only commits on code-test intents (prevents shared-doc churn loops)
    is_code_gate = any(tok in verify_cmd for tok in ("go test", "pytest", "run_go_tests"))
    if is_code_gate and changed_files and set(changed_files).issubset(SHARED_DOC_FILES):
        return False, "Doc-only change rejected for code intent (only CHANGELOG/status touched)", "", changed_files

    # 2.6 Host-side deterministic Go dependency lock sync (eliminates offline sandbox go.sum failures)
    synced_deps = sync_go_modules(wt, changed_files, verify_cmd, iid)
    if synced_deps:
        commits = [c.strip() for c in _git(wt, "rev-list", "--reverse", rev_range).stdout.splitlines() if c.strip()]
        changed_files = [f.strip() for f in _git(wt, "diff", "--name-only", diff_range).stdout.splitlines() if f.strip()]

    # 3. Sanitization gate
    sec_issues = check_sanitization(wt, changed_files)
    if sec_issues:
        return False, "Sanitization gate failed: " + "; ".join(sec_issues[:5]), "", changed_files

    # 4. Deterministic verify_cmd gate on actual candidate
    if verify_cmd:
        v_env = dict(os.environ)
        v_env.setdefault("GOCACHE", "/tmp/ayinos-go-cache")
        if Path("/snap/go/current/bin").exists() and "/snap/go/current/bin" not in v_env.get("PATH", ""):
            v_env["PATH"] = "/snap/go/current/bin:" + v_env.get("PATH", "")
        vproc = subprocess.run(
            ["bash", "-lc", verify_cmd],
            cwd=str(wt),
            env=v_env,
            capture_output=True,
            text=True,
            timeout=240,
            check=False,
        )
        if vproc.returncode != 0:
            err_tail = (vproc.stdout + "\n" + vproc.stderr).strip()[-1200:]
            return False, f"verify_cmd failed (exit {vproc.returncode}): {err_tail}", "", changed_files

    # 5. Merge into main safely (abort if main repo has dirty uncommitted edits)
    main_dirty = _git(store.repo_path, "status", "--porcelain").stdout.strip()
    if main_dirty:
        return False, "Main repository has uncommitted local edits; paused before merge", "", changed_files

    cur_branch = git_head_info(store.repo_path).get("branch", "")
    if target_branch and cur_branch != target_branch:
        co = _git(store.repo_path, "checkout", target_branch)
        if co.returncode != 0:
            return False, f"Cannot checkout {target_branch}: {co.stderr.strip()}", "", changed_files

    for commit_sha in commits:
        cp = _git(store.repo_path, "cherry-pick", commit_sha)
        if cp.returncode != 0:
            conflict_files = [
                f.strip()
                for f in _git(store.repo_path, "diff", "--name-only", "--diff-filter=U").stdout.splitlines()
                if f.strip()
            ]
            _git(store.repo_path, "cherry-pick", "--abort")
            cf_str = f" (files: {', '.join(conflict_files[:6])})" if conflict_files else ""
            return (
                False,
                f"Cherry-pick conflict on {commit_sha[:7]}{cf_str}: {cp.stderr.strip()[:420]}",
                "",
                changed_files,
            )

    merged_short = git_head_info(store.repo_path).get("head_short", "")

    # 6. Clean up temporary worktree & branch
    cleanup_worktree(store.repo_path, wt, branch)

    return True, f"Verified & merged {len(commits)} commit(s) ({len(changed_files)} files) -> {merged_short}", merged_short, changed_files


def reverify_blocked_intents_on_main(
    store: ForgeStore,
    *,
    target_rank: int = 99,
) -> list[str]:
    """Deterministically re-run verify_cmd on main for blocked intents; auto-verify & unlock downstream on pass."""
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    head_short = git_head_info(store.repo_path).get("head_short", "")
    v_env = dict(os.environ)
    v_env.setdefault("GOCACHE", "/tmp/ayinos-go-cache")
    if Path("/snap/go/current/bin").exists() and "/snap/go/current/bin" not in v_env.get("PATH", ""):
        v_env["PATH"] = "/snap/go/current/bin:" + v_env.get("PATH", "")

    promoted: list[str] = []
    for item in snap["intents"]:
        if item["status"] != "blocked":
            continue
        if milestone_rank(str(item["milestone"])) > target_rank:
            continue
        verify_cmd = str(item.get("verify_cmd") or "").strip()
        if not verify_cmd:
            continue
        proc = subprocess.run(
            ["bash", "-lc", verify_cmd],
            cwd=str(store.repo_path),
            env=v_env,
            capture_output=True,
            text=True,
            timeout=240,
            check=False,
        )
        if proc.returncode == 0:
            iid = str(item["id"])
            summary = f"Auto-verified on main@{head_short} via `{verify_cmd}`"
            store.set_intent_status(iid, "verified", summary_fact=summary, head_commit=head_short)
            store.record_fact(
                title=f"{iid} 主干自动重验通过（{head_short}）",
                body=f"{item['title']} 在最新主干 main@{head_short} 上重跑 `{verify_cmd}` 全绿，已自动解除阻塞并解锁下游意图。",
                fact_type="test_proof",
                intent_id=iid,
                domain_id=str(item["domain_id"]),
            )
            cleanup_worktree(store.repo_path, item.get("worktree_path"), str(item.get("branch_name") or ""))
            promoted.append(iid)
    return promoted


DispatchFn = Callable[..., dict[str, Any]]
PlannerFn = Callable[..., dict[str, Any]]


def step_autopilot(
    store: ForgeStore,
    *,
    dispatcher: DispatchFn = dispatch_worker,
    planner_fn: PlannerFn | None = run_stateless_planner_tick,
    worktree_root: Path = DEFAULT_WORKTREE_ROOT,
) -> dict[str, Any]:
    """Execute one stateless event-driven tick of the ARTEX autopilot loop."""
    ap = store.get_autopilot_state()
    status = str(ap["status"])
    mode = str(ap.get("mode") or "planner")
    target_rank = milestone_rank(str(ap["target_milestone"]))
    max_parallel = max(1, int(ap["max_parallel"]))
    max_retries = max(0, int(ap["max_retries"]))
    target_branch = str(ap["target_branch"] or "main")

    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    events: list[str] = []
    significant_events: list[str] = []
    merged_any = False

    # 1. Reconcile orphaned running workers whose wrapper PID died unexpectedly
    for item in snap["intents"]:
        if item["status"] != "running":
            continue
        detail = store.get_intent_detail(item["id"])
        runs = detail.get("runs", [])
        if runs and runs[0]["status"] == "running":
            pid = int(runs[0].get("pid") or 0)
            if pid > 0 and not is_pid_alive(pid):
                store.finish_worker_run(
                    run_id=runs[0]["id"],
                    exit_code=1,
                    diff_stat="",
                    stdout_tail="Worker wrapper exited unexpectedly without updating DB.",
                    full_trace_text="Worker wrapper exited unexpectedly.",
                )
                events.append(f"回收异常退出工蜂 {item['id']}")

    # Refresh snapshot after orphan reconciliation
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)

    # 2. Handle failed intents -> retry or block
    for item in snap["intents"]:
        if item["status"] == "failed" and milestone_rank(item["milestone"]) <= target_rank:
            detail = store.get_intent_detail(item["id"])
            last_tail = detail["runs"][0]["stdout_tail"][-600:] if detail["runs"] else "Worker exited non-zero"
            next_st = store.record_retry_or_block(item["id"], last_tail, max_retries)
            if next_st == "blocked":
                store.record_fact(
                    title=f"{item['id']} 连续失败已挂起",
                    body=last_tail[:500],
                    fact_type="blocker",
                    intent_id=item["id"],
                    domain_id=item["domain_id"],
                )
                events.append(f"{item['id']} 达重试上限已挂起")
                significant_events.append(f"intent {item['id']} blocked: {last_tail[:160]}")
            else:
                events.append(f"{item['id']} 失败，已排入自动重试")
                significant_events.append(f"intent {item['id']} failed (retry queued): {last_tail[:160]}")

    # 3. Verify & integrate completed (verifying) intents
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    for item in snap["intents"]:
        if item["status"] != "verifying":
            continue
        ok, msg, merged_commit, changed_files = verify_and_integrate_intent(
            store, item, target_branch=target_branch
        )
        if ok:
            merged_any = True
            store.set_intent_status(
                item["id"],
                "verified",
                summary_fact=msg,
                head_commit=merged_commit,
                files_touched=changed_files,
            )
            store.record_fact(
                title=f"{item['id']} 自动验收通过并合入 {merged_commit}",
                body=f"{item['title']}：{msg}。变更文件: {', '.join(changed_files[:10])}",
                fact_type="test_proof",
                intent_id=item["id"],
                domain_id=item["domain_id"],
                evidence_ref=changed_files[0] if changed_files else "",
            )
            events.append(f"{item['id']} 验收通过并合入 {merged_commit}")
            significant_events.append(f"intent {item['id']} verified & merged ({merged_commit}): {msg}")
        else:
            next_st = store.record_retry_or_block(item["id"], msg, max_retries)
            if next_st == "blocked":
                store.record_fact(
                    title=f"{item['id']} 验收门禁未通过已挂起",
                    body=msg[:600],
                    fact_type="blocker",
                    intent_id=item["id"],
                    domain_id=item["domain_id"],
                )
                events.append(f"{item['id']} 验收未过已挂起")
                significant_events.append(f"intent {item['id']} blocked on verify gate: {msg[:180]}")
            else:
                events.append(f"{item['id']} 验收未过，自动重试: {msg[:80]}")
                significant_events.append(f"intent {item['id']} verify failed (retrying): {msg[:180]}")

    # 3.25 Deterministic host-side re-verification of blocked parents whenever main advances
    if merged_any:
        promoted = reverify_blocked_intents_on_main(store, target_rank=target_rank)
        for pid in promoted:
            events.append(f"主干自动重验通过 {pid}，已解锁下游")
            significant_events.append(f"blocked intent {pid} auto-verified on main and unlocked downstream")

    # 3.5 Event-driven Stateless Planner Tick (only when a significant graph event occurred!)
    if status == "running" and mode == "planner" and planner_fn is not None and significant_events:
        plan_res = planner_fn(store, "; ".join(significant_events))
        if plan_res.get("ok"):
            added = len(plan_res.get("added_intents", []))
            requeued = len(plan_res.get("requeued_intents", []))
            hints = len(plan_res.get("added_facts", []))
            if added or requeued or hints:
                events.append(
                    f"Planner 自组织更新: +{added}意图 ↻{requeued}重排 +{hints}提示 ({plan_res.get('replan_note', '')[:45]})"
                )

    # 4. Dispatch new ready intents if running (ordered by priority DESC, milestone ASC)
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    in_scope = [i for i in snap["intents"] if milestone_rank(i["milestone"]) <= target_rank]
    running_count = sum(1 for i in snap["intents"] if i["status"] in ("running", "verifying"))

    if status == "running":
        ready_list = sorted(
            [i for i in in_scope if i["status"] == "ready"],
            key=lambda x: (-int(x.get("priority", 5)), milestone_rank(str(x["milestone"])), str(x["id"])),
        )
        slots = max(0, max_parallel - running_count)
        for item in ready_list[:slots]:
            prior_runs = store.count_intent_runs(str(item["id"]))
            model, escalated = select_worker_model(item, prior_runs=prior_runs)
            prompt = build_stateless_prompt(store, item, escalated=escalated)
            res = dispatcher(
                store,
                intent_id=item["id"],
                prompt=prompt,
                worker_kind=item["worker_kind"] if item["worker_kind"] in ("codex", "dsh") else "codex",
                model=model,
                use_worktree=True,
                read_only=False,
                detached=True,
                worktree_root=worktree_root,
            )
            esc_tag = f"↑{model}" if escalated else (model or res["worker_kind"])
            events.append(f"自动派发 {item['id']} ({res['worker_kind']}/{esc_tag} · {res['run_id']})")
            running_count += 1

    # 5. Determine terminal / paused state
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    in_scope = [i for i in snap["intents"] if milestone_rank(i["milestone"]) <= target_rank]
    still_running = sum(1 for i in snap["intents"] if i["status"] in ("running", "verifying"))
    all_done = all(i["status"] == "verified" for i in in_scope)
    no_progress_left = still_running == 0 and not any(i["status"] == "ready" for i in in_scope)

    next_ap_status = status
    last_event = " | ".join(events) if events else str(ap.get("last_event") or "")
    if status == "pausing" and still_running == 0:
        next_ap_status = "paused"
        last_event = "已安全暂停（所有在途工蜂已退出）"
    elif status == "running" and all_done:
        next_ap_status = "completed"
        last_event = f"目标 {ap['target_milestone']} 全部意图已自动验收完成"
    elif status == "running" and no_progress_left:
        next_ap_status = "paused"
        last_event = f"剩余意图存在阻塞，已自动暂停等待人工介入"

    state = store.update_autopilot_state(status=next_ap_status, last_event=last_event)
    return {"state": state, "events": events, "still_running": still_running}


def start_autopilot_daemon(
    store: ForgeStore,
    *,
    target_milestone: str = "M3",
    mode: str = "planner",
    max_parallel: int = 2,
    max_retries: int = 2,
    target_branch: str = "main",
) -> dict[str, Any]:
    """Start single-instance detached autopilot loop."""
    safe_mode = "static" if mode == "static" else "planner"
    ap = store.get_autopilot_state()
    old_pid = int(ap.get("pid") or 0)
    if ap.get("status") == "running" and old_pid > 0 and is_pid_alive(old_pid):
        return store.update_autopilot_state(
            mode=safe_mode,
            target_milestone=target_milestone,
            max_parallel=max_parallel,
            max_retries=max_retries,
            last_event=f"自动推进运行中（PID {old_pid}，模式 {safe_mode}），目标 {target_milestone}",
        )

    logs_dir = store.db_path.parent / "logs"
    logs_dir.mkdir(parents=True, exist_ok=True)
    log_file = logs_dir / "autopilot.log"

    cmd = [
        sys.executable,
        str(Path(__file__).resolve()),
        "--daemon",
        "--repo",
        str(store.repo_path),
        "--db",
        str(store.db_path),
        "--poll-sec",
        "3",
    ]
    with log_file.open("a", encoding="utf-8") as fout:
        proc = subprocess.Popen(
            cmd,
            stdout=fout,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )

    return store.update_autopilot_state(
        status="running",
        mode=safe_mode,
        target_milestone=target_milestone,
        target_branch=target_branch,
        max_parallel=max(1, min(max_parallel, 4)),
        max_retries=max(0, min(max_retries, 4)),
        pid=proc.pid,
        started_at=utc_now_iso(),
        last_event=f"ARTEX 自主编排已启动（{safe_mode} · 目标 {target_milestone} · 并发≤{max_parallel}）",
    )


def stop_autopilot_daemon(store: ForgeStore) -> dict[str, Any]:
    """Gracefully request autopilot pause (stops dispatching new intents immediately)."""
    ap = store.get_autopilot_state()
    pid = int(ap.get("pid") or 0)
    alive = pid > 0 and is_pid_alive(pid)
    if not alive:
        return store.update_autopilot_state(status="paused", pid=0, last_event="自动推进已暂停")
    return store.update_autopilot_state(
        status="pausing",
        last_event="收到暂停指令：停止派发新意图，等待在途工蜂安全收尾",
    )


def _run_daemon(repo: Path, db: Path, poll_sec: float) -> int:
    store = ForgeStore(db_path=db, repo_path=repo)
    store.seed_v01_if_empty()

    stop_flag = False

    def _handle_sig(_signum: int, _frame: Any) -> None:
        nonlocal stop_flag
        stop_flag = True

    signal.signal(signal.SIGTERM, _handle_sig)
    signal.signal(signal.SIGINT, _handle_sig)

    while not stop_flag:
        ap = store.get_autopilot_state()
        if ap["status"] not in ("running", "pausing"):
            break
        try:
            res = step_autopilot(store)
            if res["state"]["status"] not in ("running", "pausing"):
                break
        except Exception as exc:  # noqa: BLE001 - daemon must record error and stay inspectable
            store.update_autopilot_state(
                status="paused",
                last_event=f"Autopilot 异常暂停: {exc}",
            )
            break
        time.sleep(poll_sec)

    cur = store.get_autopilot_state()
    if cur["pid"] == os.getpid():
        store.update_autopilot_state(pid=0)
    return 0


def main() -> None:
    parser = argparse.ArgumentParser(description="Ayin Forge ARTEX Autopilot Daemon")
    parser.add_argument("--daemon", action="store_true")
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--repo", default="/home/ayin/Current_Works/AyinOS")
    parser.add_argument("--db", default="/home/ayin/Current_Works/AyinOS/.local-state/forge.db")
    parser.add_argument("--poll-sec", type=float, default=3.0)
    args = parser.parse_args()

    if args.daemon:
        raise SystemExit(_run_daemon(Path(args.repo), Path(args.db), args.poll_sec))
    if args.once:
        store = ForgeStore(db_path=Path(args.db), repo_path=Path(args.repo))
        store.seed_v01_if_empty()
        print(step_autopilot(store))


if __name__ == "__main__":
    main()
