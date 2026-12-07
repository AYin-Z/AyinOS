"""Isolated Git Worktree manager and Worker dispatcher (codex / dsh) for ayin-forge.

Pure dev-time orchestrator: never touches production services or holds production secrets.
Every worker run pins base_commit and streams logs to .local-state/logs/<run_id>.log.
"""

from __future__ import annotations

import os
import re
import shutil
import subprocess
import sys
import uuid
from pathlib import Path
from typing import Any

from store import ForgeStore, git_head_info

DEFAULT_WORKTREE_ROOT = Path("/home/ayin/Worktrees/AyinOS")
SHARED_DOC_FILES: frozenset[str] = frozenset({"CHANGELOG.md", "docs/project/status.md"})


def _git_wt(cwd: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["git", "-C", str(cwd), *args], capture_output=True, text=True, check=False)


def cleanup_worktree(repo_path: Path, wt_path: Path | str | None, branch_name: str = "") -> None:
    """Safely remove a temporary forge worktree and its forge/* branch if present."""
    if wt_path:
        wt = Path(wt_path)
        if wt.exists() and wt.resolve() != repo_path.resolve():
            _git_wt(repo_path, "worktree", "remove", "--force", str(wt))
    if branch_name and branch_name.startswith("forge/"):
        _git_wt(repo_path, "branch", "-D", branch_name)


def _sync_existing_worktree(repo_path: Path, wt_path: Path, target_branch: str = "main") -> str:
    """Rebase a clean reused worktree onto target_branch; reset if stale branch only touched shared docs."""
    head_info = git_head_info(repo_path)
    main_head = head_info.get("head_short", "")
    if not target_branch:
        return git_head_info(wt_path).get("head_short", main_head)

    # Verify target_branch ref exists
    if _git_wt(repo_path, "rev-parse", "--verify", target_branch).returncode != 0:
        return git_head_info(wt_path).get("head_short", main_head)

    # Check whether target_branch is already an ancestor of worktree HEAD
    is_anc = _git_wt(wt_path, "merge-base", "--is-ancestor", target_branch, "HEAD")
    if is_anc.returncode == 0:
        mb = _git_wt(wt_path, "merge-base", target_branch, "HEAD").stdout.strip()[:7]
        return mb or main_head

    # Worktree is behind target_branch. Check dirty state first.
    dirty = _git_wt(wt_path, "status", "--porcelain").stdout.strip()
    if dirty:
        mb = _git_wt(wt_path, "merge-base", target_branch, "HEAD").stdout.strip()[:7]
        return mb or git_head_info(wt_path).get("head_short", main_head)

    # Count commits strictly ahead of target_branch
    ahead_list = [
        c.strip()
        for c in _git_wt(wt_path, "rev-list", f"{target_branch}..HEAD").stdout.splitlines()
        if c.strip()
    ]
    if not ahead_list:
        _git_wt(wt_path, "reset", "--hard", target_branch)
        return main_head

    # Attempt clean rebase onto latest target_branch
    rb = _git_wt(wt_path, "rebase", target_branch)
    if rb.returncode == 0:
        return main_head

    # Rebase conflicted: abort and check if stale commits ONLY touched shared doc files
    _git_wt(wt_path, "rebase", "--abort")
    mb_full = _git_wt(wt_path, "merge-base", target_branch, "HEAD").stdout.strip()
    diff_range = f"{mb_full}..HEAD" if mb_full else f"{target_branch}..HEAD"
    touched = {
        f.strip()
        for f in _git_wt(wt_path, "diff", "--name-only", diff_range).stdout.splitlines()
        if f.strip()
    }
    if not touched or touched.issubset(SHARED_DOC_FILES):
        _git_wt(wt_path, "reset", "--hard", target_branch)
        return main_head

    return mb_full[:7] if mb_full else git_head_info(wt_path).get("head_short", main_head)


def slugify(value: str) -> str:
    clean = re.sub(r"[^a-zA-Z0-9_-]+", "-", value.strip().lower()).strip("-")
    return clean[:48] or "intent"


def is_pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


def ensure_worktree(
    repo_path: Path,
    domain_id: str,
    intent_id: str,
    worktree_root: Path = DEFAULT_WORKTREE_ROOT,
    *,
    target_branch: str = "main",
) -> tuple[Path, str, str]:
    """Create or reuse an isolated Git Worktree synced to latest target_branch HEAD."""
    worktree_root.mkdir(parents=True, exist_ok=True)
    slug = slugify(f"{domain_id}-{intent_id}")
    wt_path = worktree_root / slug
    branch_name = f"forge/{slug}"
    head = git_head_info(repo_path).get("head_short", "")

    if wt_path.exists() and (wt_path / ".git").exists():
        base = _sync_existing_worktree(repo_path, wt_path, target_branch=target_branch)
        return wt_path, branch_name, base

    # Check if branch exists already
    branch_check = subprocess.run(
        ["git", "-C", str(repo_path), "show-ref", "--verify", f"refs/heads/{branch_name}"],
        capture_output=True,
        text=True,
        check=False,
    )
    if branch_check.returncode == 0:
        cmd = ["git", "-C", str(repo_path), "worktree", "add", str(wt_path), branch_name]
        reused = True
    else:
        cmd = ["git", "-C", str(repo_path), "worktree", "add", "-b", branch_name, str(wt_path), "HEAD"]
        reused = False

    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0:
        raise RuntimeError(f"Failed to create worktree {wt_path}: {res.stderr.strip()}")
    if reused:
        base = _sync_existing_worktree(repo_path, wt_path, target_branch=target_branch)
        return wt_path, branch_name, base
    return wt_path, branch_name, head


def build_worker_command(
    worker_kind: str,
    work_dir: Path,
    prompt_file: Path,
    model: str = "",
    read_only: bool = False,
    git_common_dir: Path | None = None,
) -> list[str]:
    if worker_kind == "codex":
        codex_bin = shutil.which("codex") or "/home/ayin/.local/bin/codex"
        sandbox = "read-only" if read_only else "workspace-write"
        cmd = [
            codex_bin,
            "exec",
            "--ignore-user-config",
            "--ephemeral",
            "-s",
            sandbox,
            "-C",
            str(work_dir),
        ]
        if not read_only and git_common_dir is not None and git_common_dir.exists():
            cmd.extend(["--add-dir", str(git_common_dir)])
        if model:
            cmd.extend(["-m", model])
        cmd.append("-")
        return cmd
    if worker_kind == "dsh":
        dsh_bin = shutil.which("dsh") or "/home/ayin/.local/bin/dsh"
        perm = "read-only" if read_only else "workspace-write"
        cmd = [
            dsh_bin,
            "--profile",
            "headless",
            "--approval-policy",
            "never",
            "--permission-mode",
            perm,
        ]
        if not read_only and git_common_dir is not None and git_common_dir.exists():
            cmd.extend(["--add-dir", str(git_common_dir)])
        cmd.append("-")
        return cmd
    raise ValueError(f"Unsupported worker_kind: {worker_kind}")


def dispatch_worker(
    store: ForgeStore,
    *,
    intent_id: str,
    prompt: str,
    worker_kind: str = "codex",
    model: str = "",
    use_worktree: bool = True,
    read_only: bool = False,
    detached: bool = True,
    worktree_root: Path = DEFAULT_WORKTREE_ROOT,
) -> dict[str, Any]:
    """Dispatch a scoped worker in a detached wrapper subprocess that updates forge.db upon exit."""
    detail = store.get_intent_detail(intent_id)
    domain_id = str(detail["domain_id"])
    run_id = f"RUN-{uuid.uuid4().hex[:8]}"

    logs_dir = store.db_path.parent / "logs"
    logs_dir.mkdir(parents=True, exist_ok=True)
    prompt_path = logs_dir / f"{run_id}.prompt.txt"
    log_path = logs_dir / f"{run_id}.log"

    if use_worktree and not read_only:
        work_dir, branch_name, base_commit = ensure_worktree(
            store.repo_path, domain_id, intent_id, worktree_root=worktree_root
        )
        mode = "worktree"
    else:
        work_dir = store.repo_path
        branch_name = git_head_info(store.repo_path).get("branch", "main")
        base_commit = git_head_info(store.repo_path).get("head_short", "")
        mode = "readonly" if read_only else "repo"

    wrapped_prompt = (
        f"[Ayin Forge Worker Run: {run_id} | Intent: {intent_id} ({detail['title']}) | "
        f"Domain: {domain_id} | Base Commit: {base_commit}]\n"
        f"Goal: {detail['goal']}\n"
        f"Acceptance Criteria:\n"
        + "\n".join(f"- {c}" for c in detail["acceptance"])
        + "\n\nTask Instructions:\n"
        + prompt.strip()
        + "\n"
    )
    prompt_path.write_text(wrapped_prompt, encoding="utf-8")

    git_common = store.repo_path / ".git"
    cmd = build_worker_command(
        worker_kind, work_dir, prompt_path, model=model, read_only=read_only, git_common_dir=git_common
    )
    cmd_preview = " ".join(cmd[:10]) + (" ..." if len(cmd) > 10 else "")

    runner_script = Path(__file__).resolve()
    wrapper_cmd = [
        sys.executable,
        str(runner_script),
        "--internal-run",
        "--db",
        str(store.db_path),
        "--repo",
        str(store.repo_path),
        "--run-id",
        run_id,
        "--worker-kind",
        worker_kind,
        "--work-dir",
        str(work_dir),
        "--prompt-file",
        str(prompt_path),
        "--log-file",
        str(log_path),
        "--model",
        model,
        "--read-only" if read_only else "--writable",
    ]

    if detached:
        proc = subprocess.Popen(
            wrapper_cmd,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            start_new_session=True,
        )
        pid = proc.pid
    else:
        proc = subprocess.Popen(wrapper_cmd)
        pid = proc.pid

    store.create_worker_run(
        run_id=run_id,
        intent_id=intent_id,
        worker_kind=worker_kind,
        model=model,
        mode=mode,
        pid=pid,
        worktree_path=str(work_dir),
        branch_name=branch_name,
        base_commit=base_commit,
        command_preview=cmd_preview,
        log_path=str(log_path),
    )

    if not detached:
        proc.wait()

    return {
        "run_id": run_id,
        "intent_id": intent_id,
        "worker_kind": worker_kind,
        "mode": mode,
        "pid": pid,
        "worktree_path": str(work_dir),
        "branch_name": branch_name,
        "base_commit": base_commit,
        "log_path": str(log_path),
        "detached": detached,
    }


def _execute_internal_run(args: list[str]) -> int:
    import argparse

    parser = argparse.ArgumentParser()
    parser.add_argument("--internal-run", action="store_true")
    parser.add_argument("--db", required=True)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--worker-kind", required=True)
    parser.add_argument("--work-dir", required=True)
    parser.add_argument("--prompt-file", required=True)
    parser.add_argument("--log-file", required=True)
    parser.add_argument("--model", default="")
    parser.add_argument("--read-only", action="store_true")
    parser.add_argument("--writable", action="store_true")
    ns = parser.parse_args(args)

    repo_path = Path(ns.repo)
    store = ForgeStore(db_path=Path(ns.db), repo_path=repo_path)
    work_dir = Path(ns.work_dir)
    prompt_file = Path(ns.prompt_file)
    log_file = Path(ns.log_file)
    cmd = build_worker_command(
        ns.worker_kind,
        work_dir,
        prompt_file,
        model=ns.model,
        read_only=ns.read_only,
        git_common_dir=repo_path / ".git",
    )

    exit_code = 1
    try:
        with prompt_file.open("r", encoding="utf-8") as fin, log_file.open("w", encoding="utf-8") as fout:
            proc = subprocess.run(
                cmd,
                cwd=str(work_dir),
                stdin=fin,
                stdout=fout,
                stderr=subprocess.STDOUT,
                text=True,
                check=False,
            )
            exit_code = proc.returncode
    except OSError as exc:
        log_file.write_text(f"Worker launch error: {exc}\n", encoding="utf-8")
        exit_code = 127

    full_text = log_file.read_text(encoding="utf-8", errors="replace") if log_file.exists() else ""
    tail = "\n".join(full_text.splitlines()[-40:])[-3500:]
    diff_proc = subprocess.run(
        ["git", "-C", str(work_dir), "diff", "--stat"],
        capture_output=True,
        text=True,
        check=False,
    )
    diff_stat = diff_proc.stdout.strip() if diff_proc.returncode == 0 else ""
    head_commit = git_head_info(work_dir).get("head_short", "")

    store.finish_worker_run(
        run_id=ns.run_id,
        exit_code=exit_code,
        diff_stat=diff_stat,
        stdout_tail=tail,
        full_trace_text=full_text,
        head_commit=head_commit,
    )
    return exit_code


if __name__ == "__main__":
    if "--internal-run" in sys.argv:
        raise SystemExit(_execute_internal_run(sys.argv[1:]))
