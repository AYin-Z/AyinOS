"""Generation-owned scheduling and atomic publication for Ayin Forge."""

from __future__ import annotations

import argparse
import fcntl
import os
import tempfile
import signal
import subprocess
import sys
import time
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable, Iterator

from planner import run_stateless_planner_tick
from sanitization import sensitive_matches
from store import ForgeStore, in_scope, normalize_scope, utc_now_iso
from worker import (DEFAULT_WORKTREE_ROOT, cleanup_worktree, dispatch_worker, is_pid_alive,
                    resolve_commit, toolchain_env, worktree_identity)

PROTECTED_PATHS = (
    "registry/providers/egress-policy.yaml",
    "registry/iam/envoys.yaml",
    "packages/axis",
    "cmd/ayinosd/main.go",
    "cmd/ayinosd/registry.go",
    "cmd/internal/registry",
    "cmd/ayinosd/orchestration.go",
    "packages/vessel/handoff_runner.go",
    "cmd/ayinosd/cockpit_ext.go",
    "cmd/ayinosd/rsi.go",
    "cmd/ayinosd/feishu_bridge.go",
    "cmd/ayinosd/live_llm.go",
    "cmd/ayinosd/pi_envoy.go",
    "packages/vessel/pi_runner.go",
    "cmd/ayinosd/authority.go",
    "cmd/ayinosd/read_tools.go",
    "cmd/ayinosd/codex.go",
    "cmd/ayinosd/runtime.go",
    "packages/vessel/token.go",
    "packages/vessel/mcp_gateway.go",
    "packages/vessel/sandbox.go",
    "packages/strata/sanitize.go",
    "cmd/ayinos/strata.go",
    "packages/strata/lake.go",
    "packages/strata/open.go",
    "packages/strata/delivery.go",
    "packages/strata/revocations.go",
    "packages/strata/strata.go",
    "packages/strata/v2.go",
    "go.work",
    "cmd/go.mod",
    "packages/web/cockpit_v2.go",
    "packages/web/embed_prod.go",
    "packages/web/webdist",
    "apps/cockpit/packages/ui-shared/src/api.ts",
    "apps/cockpit/packages/ui-shared/src/primitives.tsx",
    "apps/cockpit/apps/web-cockpit/src/views.tsx",
    "apps/cockpit/apps/ide-mcp-app/src/main.tsx",
    "adapters/feishu/openapi.go",
    "adapters/feishu/callback.go",
    "adapters/feishu/cardkit.go",
    "adapters/feishu/bridge.go",
    "adapters/feishu/outbox.go",
    "adapters/feishu/wsclient.go",
    "adapters/feishu/websocket.go",
    "adapters/feishu/pbbp2.go",
    "adapters/feishu/inbox.go",
    "adapters/feishu/thread.go",
    "packages/lens/rsi_evidence.go",
    "packages/lens/evolution.go",
    "packages/lens/lens.go",
    "cmd/ayinosd/rsi_canary.go",
    "packages/lens/rsi_digest.go",
    "packages/web/preview_v2.go",
    "packages/vessel/extprod_broker.go",
    "packages/vessel/egress_policy.go",
    "packages/vessel/sentinel.go",
    "ring0/ayin-link",
    "ops/ayin-forge",
    "docs/specs",
    "ops/scripts/check_repo.py",
    "ops/scripts/run_go_tests.py",
    "CHANGELOG.md",
    "docs/project/status.md",
)


class IntegrationRejected(ValueError):
    pass


def _git(cwd: Path, *args: str, env: dict[str, str] | None = None,
         data: bytes | None = None, required: bool = True) -> subprocess.CompletedProcess[bytes]:
    proc = subprocess.run(
        ["git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
         "-c", "core.fsync=loose-object,reference", "-C", str(cwd), *args],
        input=data, capture_output=True, env=env or toolchain_env(), timeout=120, check=False)
    if required and proc.returncode:
        raise IntegrationRejected(f"Git {args[0]} failed (exit {proc.returncode})")
    return proc


def _text(proc: subprocess.CompletedProcess[bytes]) -> str:
    return os.fsdecode(proc.stdout).strip()


def _paths(raw: bytes) -> list[str]:
    return [normalize_scope(os.fsdecode(path)) for path in raw.split(b"\0") if path]


def _index_paths(tree: Path, base: str, env: dict[str, str] | None = None) -> list[str]:
    return _paths(_git(tree, "diff", "--cached", "--no-renames", "--name-only", "-z", base, env=env).stdout)


def _scan_index(tree: Path, paths: list[str], env: dict[str, str] | None = None) -> list[str]:
    issues: list[str] = []
    for path in paths:
        if any(sensitive_matches(path)):
            issues.append("sensitive pathname <redacted>:0")
            continue
        entries = _git(tree, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", path, env=env).stdout
        for entry in entries.split(b"\0"):
            if not entry:
                continue
            meta, raw_path = entry.split(b"\t", 1)
            if os.fsdecode(raw_path) != path:
                continue
            mode, oid, stage = meta.decode().split()
            if stage != "0" or mode not in ("100644", "100755"):
                issues.append(f"unsupported index entry {path}:0")
                continue
            if int(_text(_git(tree, "cat-file", "-s", oid, env=env))) > 2_000_000:
                issues.append(f"oversized index blob {path}:0")
                continue
            blob = _git(tree, "cat-file", "blob", oid, env=env).stdout
            try:
                lines = blob.decode("utf-8").splitlines()
                if b"\0" in blob:
                    raise UnicodeError("binary blob")
            except UnicodeError:
                issues.append(f"non-text index blob {path}:0")
                continue
            for number, line in enumerate(lines, 1):
                for rule in dict.fromkeys(rule for _, _, rule in sensitive_matches(line)):
                    issues.append(f"{rule} {path}:{number}")
    return issues


def _require_sanitized(tree: Path, paths: list[str], env: dict[str, str] | None = None) -> None:
    issues = _scan_index(tree, paths, env)
    if issues:
        raise IntegrationRejected("Sanitization gate failed: " + ", ".join(issues[:5]))


def _target_ref(repo: Path, branch: str) -> str:
    ref = f"refs/heads/{branch}"
    _git(repo, "check-ref-format", ref)
    return ref


def _require_clean_message(message: str) -> str:
    if any(sensitive_matches(message)):
        raise IntegrationRejected("Commit message failed sanitization gate")
    return message


def _verify_single_parent(repo: Path, commit_sha: str, expected_parent: str) -> None:
    parents = _text(_git(repo, "rev-list", "--parents", "-n", "1", commit_sha)).split()
    if parents != [commit_sha, expected_parent]:
        raise IntegrationRejected("Candidate commit does not have trusted base as its sole parent")


def _commit_tree(repo: Path, tree: str, parent: str, message: str, *, deterministic: bool = False) -> str:
    _require_clean_message(message)
    env = toolchain_env()
    env.update(GIT_AUTHOR_NAME="Ayin Forge", GIT_AUTHOR_EMAIL="forge@localhost",
               GIT_COMMITTER_NAME="Ayin Forge", GIT_COMMITTER_EMAIL="forge@localhost")
    if deterministic:
        timestamp = _text(_git(repo, "show", "-s", "--format=%ct", parent))
        env.update(GIT_AUTHOR_DATE=f"@{timestamp} +0000", GIT_COMMITTER_DATE=f"@{timestamp} +0000")
    return _text(_git(repo, "commit-tree", tree, "-p", parent, "-m", message, env=env))


def _snapshot_index(source: Path, index_path: Path, head: str) -> dict[str, str]:
    env = {**toolchain_env(), "GIT_INDEX_FILE": str(index_path)}
    _git(source, "read-tree", head, env=env)
    _git(source, "add", "-A", env=env)
    return env


def _candidate(store: ForgeStore, item: dict[str, Any], workspace: Path) -> tuple[str, str, bytes]:
    # A repair starts from its parent's failed candidate, but publishes the entire
    # corrected delta against the parent's original baseline.
    if item["relation_kind"] == "repair":
        parent = store.get_intent_detail(item["parent_intent_id"])
        baseline = parent["candidate_base_sha"] or parent["base_commit"]
    else:
        baseline = item["candidate_base_sha"] or item["base_commit"]
    base = resolve_commit(store.repo_path, baseline)
    if item["candidate_base_sha"] and item["candidate_sha"]:
        sha = resolve_commit(store.repo_path, item["candidate_sha"])
        _verify_single_parent(store.repo_path, sha, base)
        _require_clean_message(_text(_git(store.repo_path, "show", "-s", "--format=%B", sha)))
        return sha, base, _git(store.repo_path, "diff", "--no-ext-diff", "--no-textconv", "--no-renames",
                                "--full-index", "--binary", base, sha).stdout
    if not item["worktree_path"]:
        raise IntegrationRejected("Worker candidate worktree is missing")
    source = Path(item["worktree_path"])
    if not source.is_dir() or not worktree_identity(store.repo_path, source, item["branch_name"]):
        raise IntegrationRejected("Worker candidate repository or branch mismatch")
    head = resolve_commit(source, "HEAD")
    if item["candidate_sha"] and head != item["candidate_sha"]:
        raise IntegrationRejected("Worker HEAD changed after the run finished")
    run_base = resolve_commit(source, item["base_commit"])
    if _git(source, "merge-base", "--is-ancestor", run_base, head, required=False).returncode:
        raise IntegrationRejected("Worker candidate diverged from its run baseline")
    env = _snapshot_index(source, workspace / "candidate.index", head)
    paths = _index_paths(source, base, env)
    if not paths:
        raise IntegrationRejected("Worker produced no net changes")
    if not store.check_paths_in_scope(item["id"], paths):
        raise IntegrationRejected("Candidate changes outside intent scope")
    _require_sanitized(source, paths, env)
    tree = _text(_git(source, "write-tree", env=env))
    patch = _git(source, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames",
                 "--full-index", "--binary", base, env=env).stdout
    # Always mint the candidate directly on top of trusted `base` from the sanitized net tree
    # so unscanned intermediate worker commits are never reachable from candidate refs.
    sha = _commit_tree(source, tree, base, f"Forge sanitized candidate ({item['id']})", deterministic=True)
    return sha, base, patch


def _checked_out_tree(repo: Path, target_ref: str) -> Path | None:
    raw = _git(repo, "worktree", "list", "--porcelain", "-z").stdout
    current = repo
    for field in raw.split(b"\0"):
        if field.startswith(b"worktree "):
            current = Path(os.fsdecode(field[len(b"worktree "):]))
        elif field == os.fsencode(f"branch {target_ref}"):
            return current
    return None


def _sync_checkout(repo: Path, pending: dict[str, Any]) -> None:
    checked_out = _checked_out_tree(repo, pending["target_ref"])
    if not checked_out:
        return
    old, new = pending["target_base_sha"], pending["target_new_sha"]
    if old != new and not _git(checked_out, "diff", "--cached", "--quiet", old, required=False).returncode:
        # Two-tree checkout preserves unrelated local changes and refuses to overwrite edits.
        result = _git(checked_out, "read-tree", "-m", "-u", old, new, required=False)
        if result.returncode:
            # Ref publication is already complete. Deliberately preserve concurrent
            # local edits in the checked-out tree while settling the receipt.
            print("Forge published the ref and preserved concurrent checkout edits", file=sys.stderr)


@contextmanager
def _file_lock(path: Path) -> Iterator[None]:
    with path.open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        yield


def _integration_lock(store: ForgeStore) -> Path:
    common = _text(_git(store.repo_path, "rev-parse", "--path-format=absolute", "--git-common-dir"))
    return Path(common) / "forge-integration.lock"


def _clean_candidate(store: ForgeStore, item: dict[str, Any]) -> None:
    if item["aggregate_child_id"]:
        return
    path = item["worktree_path"]
    branch = item["branch_name"]
    if not path or not worktree_identity(store.repo_path, Path(path), branch):
        return
    source = Path(path)
    try:
        with tempfile.TemporaryDirectory(prefix="forge-cleanup-") as tmp:
            env = _snapshot_index(source, Path(tmp) / "index", resolve_commit(source, "HEAD"))
            current_tree = _text(_git(source, "write-tree", env=env))
            accepted_tree = _text(_git(source, "rev-parse", f"{item['candidate_sha']}^{{tree}}"))
            if current_tree == accepted_tree:
                cleanup_worktree(store.repo_path, source, branch)
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return


def _reconcile_locked(store: ForgeStore) -> dict[str, list[str]]:
    result: dict[str, list[str]] = {"committed": [], "aborted": [], "unresolved": []}
    for pending in store.pending_integrations():
        ref = pending["target_ref"]
        try:
            head = resolve_commit(store.repo_path, ref)
            if head == pending["target_new_sha"]:
                _sync_checkout(store.repo_path, pending)
                store.commit_integration(pending["id"])
                _clean_candidate(store, store.get_intent_detail(pending["intent_id"]))
                result["committed"].append(pending["id"])
            elif head == pending["target_base_sha"]:
                store.abort_integration(pending["id"])
                result["aborted"].append(pending["id"])
            else:
                integrated = pending["target_new_sha"]
                history = _git(store.repo_path, "rev-list", "--first-parent", head,
                               f"^{pending['target_base_sha']}")
                if integrated in history.stdout.decode().splitlines():
                    store.commit_integration(pending["id"])
                    _clean_candidate(store, store.get_intent_detail(pending["intent_id"]))
                    result["committed"].append(pending["id"])
                else:
                    store.abort_integration(pending["id"])
                    result["aborted"].append(pending["id"])
        except (ValueError, OSError, subprocess.TimeoutExpired):
            result["unresolved"].append(pending["id"])
    return result


def reconcile_pending_integrations(store: ForgeStore) -> dict[str, list[str]]:
    if not store.pending_integrations():
        return {"committed": [], "aborted": [], "unresolved": []}
    with _file_lock(_integration_lock(store)):
        return _reconcile_locked(store)


def _run_tool(argv: tuple[str, ...], cwd: Path, env: dict[str, str], label: str, timeout: int) -> None:
    runner = Path(__file__).resolve().with_name("gate_runner.py")
    command = (sys.executable, "-I", str(runner), env["TMPDIR"], *argv)
    with subprocess.Popen(command, cwd=cwd, env=env, stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL, start_new_session=True) as proc:
        try:
            proc.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait()
            raise
        finally:
            # Reap any command descendants left in the tool's session.
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
    if proc.returncode == 125:
        raise IntegrationRejected(f"{label} could not start the filesystem sandbox")
    if proc.returncode:
        raise IntegrationRejected(f"{label} failed (exit {proc.returncode})")


def _tidy_modules(worktree: Path, paths: list[str], env: dict[str, str]) -> set[str]:
    modules: set[Path] = set()
    for path in paths:
        for parent in (worktree / path).parents:
            if parent == worktree.parent:
                break
            if (parent / "go.mod").is_file():
                modules.add(parent)
                break
    allowed: set[str] = set()
    for module in sorted(modules):
        _run_tool(("go", "mod", "tidy"), module, env, "go mod tidy", 90)
        allowed.update((module / name).relative_to(worktree).as_posix() for name in ("go.mod", "go.sum"))
    return allowed


def _verify_commit(repo: Path, scratch: Path, sha: str, commands: tuple[tuple[str, ...], ...],
                   env: dict[str, str], gate: str) -> None:
    verifier = scratch / "verifier"
    verifier.mkdir()
    _git(verifier, "init", "-q")
    _git(verifier, "-c", "protocol.file.allow=always", "fetch", "--no-tags", str(repo.resolve()), sha)
    _git(verifier, "checkout", "--detach", sha)
    for command in commands:
        _run_tool(command, verifier, env, f"Gate {gate}", 240)
        if _git(verifier, "status", "--porcelain", "--untracked-files=no").stdout:
            raise IntegrationRejected("Gate modified tracked candidate files")
        if resolve_commit(verifier, "HEAD") != sha:
            raise IntegrationRejected("Gate moved the candidate revision")


DEFAULT_FAST_MODEL = "gpt-6.2-sol"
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

    parts.append(f"\n【自动化验收门禁】{intent['gate_id']}")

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
    store: ForgeStore, intent: dict[str, Any], *, target_branch: str = "main",
    generation: int | None = None,
) -> tuple[bool, str, str, list[str]]:
    iid = intent["id"]
    with _file_lock(_integration_lock(store)):
        _reconcile_locked(store)
        item = store.get_intent_detail(iid)
        if item["status"] != "verifying" or item["revision"] != intent["revision"]:
            return False, "Intent changed before verification", "", []
        candidate = baseline = ""
        paths: list[str] = []
        pending_id = ""
        published = False
        try:
            ref = _target_ref(store.repo_path, target_branch)
            base = resolve_commit(store.repo_path, ref)
            gate = item["gate_id"]
            commands = store.require_gate(gate)
            if not item["aggregate_child_id"] and item["runs"]:
                run_ref = item["runs"][0]["target_ref"]
                if run_ref and run_ref != ref:
                    raise IntegrationRejected("Worker target ref does not match integrator target")
            with tempfile.TemporaryDirectory(prefix="forge-integration-") as tmp:
                scratch = Path(tmp)
                home = scratch / "home"
                home.mkdir()
                env = {**toolchain_env(), "HOME": str(home), "GOPATH": str(home / "go"), "TMPDIR": str(scratch)}
                Path(env["GOCACHE"]).mkdir(parents=True, exist_ok=True)
                if item["aggregate_child_id"]:
                    child = store.get_intent_detail(item["aggregate_child_id"])
                    children = [child]
                    if child["relation_kind"] == "subtask":
                        snapshot = store.get_snapshot(include_fs_scan=False, include_git_info=False)
                        children = [store.get_intent_detail(member["id"]) for member in snapshot["intents"]
                                    if member["parent_intent_id"] == iid and member["relation_kind"] == "subtask"
                                    and member["status"] != "superseded"]
                    for member in children:
                        receipt = member["receipts"][-1] if member["receipts"] else None
                        if (member["status"] != "verified" or not receipt
                                or _git(store.repo_path, "merge-base", "--is-ancestor",
                                        receipt["integrated_sha"], base, required=False).returncode):
                            raise IntegrationRejected("Aggregating child evidence is missing from target")
                    candidate, baseline, merged = base, base, base
                else:
                    candidate, baseline, patch = _candidate(store, item, scratch)
                    if not item["candidate_base_sha"]:
                        _git(store.repo_path, "update-ref", f"refs/forge/candidates/{candidate}", candidate)
                        item = store.freeze_candidate(iid, item["revision"], candidate, baseline)
                    tree = scratch / "integration"
                    _git(store.repo_path, "worktree", "add", "--detach", str(tree), base)
                    try:
                        applied = _git(tree, "apply", "--index", "--3way", "--binary", "-", data=patch, required=False)
                        if applied.returncode:
                            raise IntegrationRejected("Candidate conflicts with target baseline")
                        paths = _index_paths(tree, base)
                        if not paths or not store.check_paths_in_scope(iid, paths):
                            raise IntegrationRejected("Integration has no changes or exceeds intent scope")
                        _require_sanitized(tree, paths)
                        protected = list(PROTECTED_PATHS)
                        protected_candidate = any(in_scope(path, protected) for path in paths)
                        before_tree = _text(_git(tree, "write-tree"))
                        allowed = _tidy_modules(tree, paths, env)
                        _git(tree, "add", "-A")
                        tidy_paths = _index_paths(tree, before_tree)
                        if any(path not in allowed for path in tidy_paths):
                            raise IntegrationRejected("go mod tidy modified files outside module manifests")
                        paths = _index_paths(tree, base)
                        if not all(in_scope(path, item["scopes"]) or path in allowed for path in paths):
                            raise IntegrationRejected("Integration exceeds intent scope")
                        _require_sanitized(tree, paths)
                        tree_sha = _text(_git(tree, "write-tree"))
                        approved = (item["approved_candidate_sha"], item["approved_base_sha"],
                                    item["approved_tree_sha"]) == (candidate, base, tree_sha)
                        if (protected_candidate or any(in_scope(path, protected) for path in paths)) and not approved:
                            store.await_approval(iid, item["revision"], candidate, baseline, base, tree_sha)
                            return False, "Candidate awaits protected-path approval", "", paths
                        clean_title = " ".join(str(item["title"]).split())
                        merged = _commit_tree(
                            tree,
                            tree_sha,
                            base,
                            f"feat({iid.lower()}): {clean_title}\n\nCandidate: {candidate}",
                        )
                    finally:
                        _git(store.repo_path, "worktree", "remove", "--force", str(tree), required=False)
                _verify_commit(store.repo_path, scratch, merged, commands, env, gate)
                checked_out = _checked_out_tree(store.repo_path, ref)
                if checked_out and merged != base and _git(checked_out, "status", "--porcelain").stdout:
                    raise IntegrationRejected("Target checkout has local changes")
                if generation is not None and store.get_autopilot_state()["generation"] != generation:
                    return False, "Daemon generation changed", "", paths
                pending_id = store.prepare_integration(iid, item["revision"], candidate, ref, base, merged, gate, paths, generation)
                with store.publication_guard(pending_id, generation) as allowed:
                    updated = (_git(store.repo_path, "update-ref", "-m", f"forge integration {pending_id}",
                                    ref, merged, base, required=False) if allowed else None)
                if updated is None:
                    store.abort_integration(pending_id)
                    return False, "Daemon generation changed", "", paths
                if updated.returncode:
                    store.abort_integration(pending_id)
                    return False, "Target moved before publication; retry on next tick", "", paths
                published = True
                _sync_checkout(store.repo_path, {"target_ref": ref, "target_base_sha": base, "target_new_sha": merged})
                store.commit_integration(pending_id)
            _clean_candidate(store, item)
            return True, f"Gate {gate} passed at {merged}", merged, paths
        except (ValueError, OSError, subprocess.TimeoutExpired) as exc:
            if pending_id and published:
                return False, "Published integration awaits reconciliation", "", paths
            if pending_id:
                # A failed or timed-out Git invocation can have already updated the ref.
                return False, "Prepared integration awaits reconciliation", "", paths
            message = str(exc) if isinstance(exc, ValueError) else f"Integration tool failed ({type(exc).__name__})"
            store.block_verification(iid, item["revision"], message, candidate=candidate, base=baseline)
            return False, message, "", paths


DispatchFn = Callable[..., dict[str, Any]]
PlannerFn = Callable[..., dict[str, Any]]


def step_autopilot(
    store: ForgeStore,
    *,
    dispatcher: DispatchFn = dispatch_worker,
    planner_fn: PlannerFn | None = run_stateless_planner_tick,
    worktree_root: Path = DEFAULT_WORKTREE_ROOT,
    generation: int | None = None,
) -> dict[str, Any]:
    """Execute one stateless event-driven tick of the ARTEX autopilot loop."""
    ap = store.get_autopilot_state()
    if generation is not None and ap["generation"] != generation:
        return {"state": ap, "events": [], "still_running": 0}
    reconcile_pending_integrations(store)
    status = str(ap["status"])
    if ap["desired_state"] == "paused" and (generation is not None or ap["generation"]):
        status = "pausing"
    mode = str(ap["mode"])
    max_parallel = max(1, int(ap["max_parallel"]))
    max_retries = max(0, int(ap["max_retries"]))
    target_branch = str(ap["target_branch"])
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    stage_order = {stage["id"]: stage["sort_order"] for stage in snap["stages"]}
    target_rank = stage_order.get(ap["target_milestone"], 100)
    events: list[str] = []
    significant_events: list[tuple[str, str, bool]] = []

    # 1. Reconcile orphaned running workers whose wrapper PID died unexpectedly
    for item in snap["intents"]:
        if item["status"] != "running":
            continue
        detail = store.get_intent_detail(item["id"])
        runs = detail.get("runs", [])
        run = next((run for run in runs if run["id"] == item["active_run_id"]), None)
        if run and run["status"] in ("starting", "running"):
            pid = int(run["pid"] or 0)
            age = (datetime.now(timezone.utc) - datetime.fromisoformat(run["started_at"])).total_seconds()
            if (pid > 0 and not is_pid_alive(pid)) or (run["status"] == "starting" and age > 120):
                store.finish_worker_run(
                    run_id=run["id"],
                    exit_code=1,
                    interrupted=True,
                    diff_stat="",
                    stdout_tail="Worker wrapper exited unexpectedly without updating DB.",
                    full_trace_text="Worker wrapper exited unexpectedly.",
                )
                events.append(f"回收异常退出工蜂 {item['id']}")

    # Refresh snapshot after orphan reconciliation
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)

    # 2. Handle failed intents -> retry or block
    for item in snap["intents"]:
        if item["status"] == "failed" and stage_order.get(item["stage_id"], 100) <= target_rank:
            last_tail = "Worker exited non-zero"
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
                significant_events.append((item["id"], f"intent {item['id']} blocked: {last_tail[:160]}", True))
            else:
                events.append(f"{item['id']} 失败，已排入自动重试")
                significant_events.append((item["id"], f"intent {item['id']} failed (retry queued): {last_tail[:160]}", True))

    # Each parent is made eligible transactionally by its own child's receipt.
    processed: set[str] = set()
    while True:
        snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
        pending = [item for item in snap["intents"] if item["status"] == "verifying" and item["id"] not in processed]
        if not pending:
            break
        for item in pending:
            if generation is not None and store.get_autopilot_state()["generation"] != generation:
                return {"state": store.get_autopilot_state(), "events": events, "still_running": 0}
            processed.add(item["id"])
            ok, message, merged, _ = verify_and_integrate_intent(
                store, item, target_branch=target_branch, generation=generation)
            events.append(f"{item['id']}: {message}")
            current = store.get_intent_detail(item["id"])
            if ok or current["status"] == "blocked":
                significant_events.append((item["id"], f"{item['id']} {current['status']}: {merged or message}", not ok))

    # 3.5 Event-driven Stateless Planner Tick (only when a significant graph event occurred!)
    current_state = store.get_autopilot_state()
    owns_dispatch = generation is None or (
        current_state["generation"] == generation and current_state["desired_state"] == "running")
    if status == "running" and owns_dispatch and mode == "planner" and planner_fn is not None and significant_events:
        grouped: dict[str, list[tuple[str, bool]]] = {}
        with store._connect() as conn:
            for iid, event, failed in significant_events:
                grouped.setdefault(store.root_id(conn, iid), []).append((event, failed))
        for root, changes in grouped.items():
            event = "; ".join(message for message, _ in changes)
            if planner_fn is run_stateless_planner_tick:
                plan = planner_fn(store, event, generation=generation, target_root_id=root,
                                  model=DEFAULT_ESCALATION_MODEL if any(failed for _, failed in changes) else DEFAULT_FAST_MODEL)
            else:
                plan = planner_fn(store, event)
            if plan.get("ok"):
                added = len(plan.get("added_intents", []))
                requeued = len(plan.get("requeued_intents", []))
                hints = len(plan.get("added_facts", []))
                if added or requeued or hints:
                    events.append(f"Planner {root}: +{added} 意图，重排 {requeued}，+{hints} 事实")

    # 4. Dispatch new ready intents if running (ordered by priority DESC, milestone ASC)
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    in_scope = [i for i in snap["intents"] if stage_order.get(i["stage_id"], 100) <= target_rank]
    running_count = sum(1 for i in snap["intents"] if i["status"] in ("running", "verifying"))

    if status == "running" and owns_dispatch:
        ready_list = sorted(
            [i for i in in_scope if i["status"] == "ready"],
            key=lambda x: (-int(x.get("priority", 5)), stage_order.get(x["stage_id"], 100), str(x["id"])),
        )
        slots = max(0, max_parallel - running_count)
        for item in ready_list[:slots]:
            prior_runs = store.count_intent_runs(str(item["id"]))
            model, escalated = select_worker_model(item, prior_runs=prior_runs)
            prompt = build_stateless_prompt(store, item, escalated=escalated)
            try:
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
                    **({"generation": generation} if generation is not None else {}),
                )
            except (ValueError, OSError):
                events.append(f"{item['id']}: worker dispatch declined")
                continue
            esc_tag = f"↑{model}" if escalated else (model or res["worker_kind"])
            events.append(f"自动派发 {item['id']} ({res['worker_kind']}/{esc_tag} · {res['run_id']})")
            running_count += 1

    # 5. Determine terminal / paused state
    snap = store.get_snapshot(include_fs_scan=False, include_git_info=False)
    in_scope = [i for i in snap["intents"] if stage_order.get(i["stage_id"], 100) <= target_rank]
    still_running = sum(1 for i in snap["intents"] if i["status"] in ("running", "verifying"))
    all_done = all(i["status"] in ("verified", "superseded") for i in in_scope)
    waiting_for_approval = any(i["status"] == "awaiting_approval" for i in in_scope)
    no_progress_left = still_running == 0 and not any(i["status"] == "ready" for i in in_scope) and not waiting_for_approval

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

    state = store.update_autopilot_state(generation=generation, status=next_ap_status, last_event=last_event)
    return {"state": state, "events": events, "still_running": still_running}


def _owns_daemon_pid(store: ForgeStore, state: dict[str, Any]) -> bool:
    pid = state["pid"]
    if not is_pid_alive(pid):
        return False
    try:
        argv = Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0")
    except OSError:
        return False
    args = [os.fsdecode(arg) for arg in argv]
    return all(flag in args and args.index(flag) + 1 < len(args) and args[args.index(flag) + 1] == value
               for flag, value in (("--db", str(store.db_path)), ("--generation", str(state["generation"]))))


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
    _target_ref(store.repo_path, target_branch)
    resolve_commit(store.repo_path, f"refs/heads/{target_branch}")
    revision = resolve_commit(Path(__file__).resolve().parent, "HEAD")
    logs = store.db_path.parent / "logs"
    logs.mkdir(parents=True, exist_ok=True)
    with _file_lock(store.db_path.parent / "autopilot-start.lock"):
        state = store.get_autopilot_state()
        settings = {
            "mode": "static" if mode == "static" else "planner",
            "target_milestone": target_milestone,
            "target_branch": target_branch,
            "max_parallel": max(1, min(max_parallel, 4)),
            "max_retries": max(0, min(max_retries, 4)),
        }
        if _owns_daemon_pid(store, state):
            if (state["running_revision"] == revision and state["desired_state"] == "running"
                    and all(state[key] == value for key, value in settings.items())):
                return state
            raise ValueError("Pause and drain the live daemon before changing configuration or revision")
        generation = store.claim_daemon(revision, **settings)
        cmd = [sys.executable, str(Path(__file__).resolve()), "--daemon", "--repo", str(store.repo_path),
               "--db", str(store.db_path), "--generation", str(generation)]
        try:
            with (logs / "autopilot.log").open("a", encoding="utf-8") as output:
                proc = subprocess.Popen(cmd, stdout=output, stderr=subprocess.STDOUT, start_new_session=True)
        except OSError:
            store.update_autopilot_state(generation=generation, status="paused", pid=0, last_event="Daemon launch failed")
            raise
        store.register_daemon_pid(generation, proc.pid)
        return store.get_autopilot_state()


def stop_autopilot_daemon(store: ForgeStore) -> dict[str, Any]:
    return store.pause_daemon()


def _run_daemon(repo: Path, db: Path, poll_sec: float, generation: int) -> int:
    store = ForgeStore(db_path=db, repo_path=repo)
    store.seed_v01_if_empty()
    stop_flag = False

    def request_pause(_signum: int, _frame: Any) -> None:
        nonlocal stop_flag
        stop_flag = True

    signal.signal(signal.SIGTERM, request_pause)
    signal.signal(signal.SIGINT, request_pause)
    with _file_lock(db.parent / "autopilot.lock"):
        try:
            if store.get_autopilot_state()["generation"] != generation:
                return 0
            store.update_autopilot_state(generation=generation, pid=os.getpid())
            reconcile_pending_integrations(store)
            while not stop_flag:
                state = store.get_autopilot_state()
                if state["generation"] != generation:
                    break
                result = step_autopilot(store, generation=generation)
                if result["state"]["status"] not in ("running", "pausing"):
                    break
                time.sleep(poll_sec)
        except Exception as exc:
            store.update_autopilot_state(generation=generation, status="paused",
                                         last_event=f"Autopilot tick failed ({type(exc).__name__})")
            return 1
        finally:
            store.clear_daemon_pid(generation)
    return 0


def main() -> None:
    parser = argparse.ArgumentParser(description="Ayin Forge ARTEX Autopilot Daemon")
    parser.add_argument("--daemon", action="store_true")
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--repo", default="/home/ayin/Current_Works/AyinOS")
    parser.add_argument("--db", default="/home/ayin/Current_Works/AyinOS/.local-state/forge.db")
    parser.add_argument("--poll-sec", type=float, default=3.0)
    parser.add_argument("--generation", type=int)
    args = parser.parse_args()

    if args.daemon:
        if args.generation is None:
            parser.error("--daemon requires --generation")
        raise SystemExit(_run_daemon(Path(args.repo), Path(args.db), args.poll_sec, args.generation))
    if args.once:
        store = ForgeStore(db_path=Path(args.db), repo_path=Path(args.repo))
        store.seed_v01_if_empty()
        print(step_autopilot(store))


if __name__ == "__main__":
    main()
