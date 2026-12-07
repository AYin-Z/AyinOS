"""Isolated Git Worktree manager and Worker dispatcher (codex / dsh) for ayin-forge.

Pure dev-time orchestrator: never touches production services or holds production secrets.
Every worker run pins base_commit and streams logs to .local-state/logs/<run_id>.log.
"""

from __future__ import annotations

import hashlib
import os
import re
import shutil
import subprocess
import sys
import uuid
from pathlib import Path
from typing import Any

from store import ForgeStore

DEFAULT_WORKTREE_ROOT = Path("/home/ayin/Worktrees/AyinOS")
SHARED_DOC_FILES: frozenset[str] = frozenset({"CHANGELOG.md", "docs/project/status.md"})


def _git_wt(cwd: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["git", "-c", "core.hooksPath=/dev/null", "-C", str(cwd), *args],
                          capture_output=True, text=True, check=False, env=toolchain_env(), timeout=90)


def cleanup_worktree(repo_path: Path, wt_path: Path | str | None, branch_name: str = "") -> None:
    """Safely remove a temporary forge worktree and its forge/* branch if present."""
    if wt_path:
        wt = Path(wt_path)
        if wt.exists() and wt.resolve() != repo_path.resolve():
            _git_wt(repo_path, "worktree", "remove", "--force", str(wt))
    if branch_name and branch_name.startswith("forge/"):
        _git_wt(repo_path, "branch", "-D", branch_name)


def toolchain_env(*, worker: bool = False) -> dict[str, str]:
    keys = ("PATH", "LANG", "LC_ALL", "TZ")
    if worker:
        keys += ("HOME", "USER", "LOGNAME", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR")
    env = {key: os.environ[key] for key in keys if key in os.environ}
    env["PATH"] = "/snap/go/current/bin:" + env.get("PATH", os.defpath)
    env["GOCACHE"] = "/tmp/ayinos-go-cache"
    env["GOTOOLCHAIN"] = "local"
    if not worker:
        env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull, GIT_TERMINAL_PROMPT="0")
    return env


def resolve_commit(repo_path: Path, ref: str) -> str:
    proc = _git_wt(repo_path, "rev-parse", "--verify", "--end-of-options", f"{ref}^{{commit}}")
    sha = proc.stdout.strip()
    if proc.returncode or not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", sha):
        raise ValueError("Cannot resolve Git commit")
    return sha


def worktree_identity(repo_path: Path, worktree: Path, branch: str) -> bool:
    git_dirs = [_git_wt(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
                for path in (repo_path, worktree)]
    top = _git_wt(worktree, "rev-parse", "--show-toplevel")
    ref = _git_wt(worktree, "symbolic-ref", "-q", "HEAD")
    return (not any(proc.returncode for proc in [*git_dirs, top, ref])
            and Path(git_dirs[0].stdout.strip()).resolve() == Path(git_dirs[1].stdout.strip()).resolve()
            and Path(top.stdout.strip()).resolve() == worktree.resolve()
            and ref.stdout.strip() == f"refs/heads/{branch}")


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
    frozen_base_sha: str = "",
) -> tuple[Path, str, str]:
    """Create or reuse a registered, clean worktree pinned to the intended full baseline."""
    worktree_root.mkdir(parents=True, exist_ok=True)
    identity = hashlib.sha256(f"{repo_path.resolve()}\0{domain_id}\0{intent_id}".encode()).hexdigest()[:16]
    slug = f"{slugify(f'{domain_id}-{intent_id}')}-{identity}"
    wt_path = worktree_root / slug
    branch_name = f"forge/{slug}"
    base = resolve_commit(repo_path, frozen_base_sha or f"refs/heads/{target_branch}")
    if frozen_base_sha and frozen_base_sha != base:
        raise ValueError("Frozen worktree base must be a full commit SHA")
    if wt_path.exists():
        if not worktree_identity(repo_path, wt_path, branch_name):
            raise ValueError("Worktree repository or branch does not match intent")
        dirty = _git_wt(wt_path, "status", "--porcelain")
        if dirty.returncode or dirty.stdout:
            raise ValueError("Worktree has local changes")
    else:
        ref = _git_wt(repo_path, "show-ref", "--verify", f"refs/heads/{branch_name}")
        args = ([str(wt_path), branch_name] if ref.returncode == 0
                else ["-b", branch_name, str(wt_path), base])
        if _git_wt(repo_path, "worktree", "add", *args).returncode:
            raise ValueError("Unable to create intent worktree")
    head = resolve_commit(wt_path, "HEAD")
    if _git_wt(wt_path, "merge-base", "--is-ancestor", base, head).returncode:
        if frozen_base_sha:
            raise ValueError("Existing worktree diverges from frozen base")
        rebase = _git_wt(wt_path, "-c", "core.hooksPath=/dev/null", "rebase", base)
        if rebase.returncode:
            _git_wt(wt_path, "rebase", "--abort")
            raise ValueError("Worktree rebase conflicts with the target baseline")
    return wt_path, branch_name, base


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
    generation: int | None = None,
) -> dict[str, Any]:
    """Dispatch a scoped worker in a detached wrapper subprocess that updates forge.db upon exit."""
    detail = store.get_intent_detail(intent_id)
    domain_id = str(detail["domain_id"])
    run_id = f"RUN-{uuid.uuid4().hex}"

    logs_dir = store.db_path.parent / "logs"
    logs_dir.mkdir(parents=True, exist_ok=True)
    prompt_path = logs_dir / f"{run_id}.prompt.txt"
    log_path = logs_dir / f"{run_id}.log"

    if not (use_worktree or read_only):
        raise ValueError("Writable workers require an isolated worktree")
    if worker_kind not in ("codex", "dsh"):
        raise ValueError("Unsupported worker kind")
    mode = "readonly" if read_only else "worktree"
    target_branch = store.get_autopilot_state()["target_branch"]
    store.claim_run(intent_id, detail["revision"], run_id=run_id, worker_kind=worker_kind, model=model,
                    mode=mode, target_ref=f"refs/heads/{target_branch}", generation=generation, log_path=str(log_path))
    try:
        if read_only:
            work_dir = store.repo_path
            branch_name = ""
            base_commit = resolve_commit(store.repo_path, "HEAD")
        else:
            work_dir, branch_name, base_commit = ensure_worktree(
                store.repo_path, domain_id, intent_id, worktree_root=worktree_root, target_branch=target_branch,
                frozen_base_sha=detail["frozen_base_sha"])
    except (ValueError, OSError, subprocess.TimeoutExpired) as exc:
        message = str(exc) if isinstance(exc, ValueError) else f"Worktree setup failed ({type(exc).__name__})"
        store.finish_run(run_id, exit_code=1, stdout_tail=message, blocked=True)
        store.record_fact(title=f"{intent_id} worktree blocked", body=message, fact_type="blocker", intent_id=intent_id)
        raise

    try:
        wrapped_prompt = (
            f"[Ayin Forge Worker Run: {run_id} | Intent: {intent_id} ({detail['title']}) | "
            f"Domain: {domain_id} | Base Commit: {base_commit}]\n"
            f"Allowed paths: {detail['scopes']}\n"
            f"Goal: {detail['goal']}\n"
            f"Acceptance Criteria:\n"
            + "\n".join(f"- {c}" for c in detail["acceptance"])
            + "\n\nTask Instructions:\n"
            + prompt.strip()
            + "\n"
        )
        prompt_path.write_text(wrapped_prompt, encoding="utf-8")

        cmd = build_worker_command(
            worker_kind, work_dir, prompt_path, model=model, read_only=read_only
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

        store.configure_run(run_id, str(work_dir), branch_name, base_commit, cmd_preview)
        proc = subprocess.Popen(
            wrapper_cmd, env=toolchain_env(worker=True),
            stdout=subprocess.DEVNULL if detached else None,
            stderr=subprocess.DEVNULL if detached else None,
            start_new_session=detached,
        )
    except (OSError, ValueError) as exc:
        store.finish_run(run_id, exit_code=127, stdout_tail=f"Worker launch failed ({type(exc).__name__})")
        raise
    pid = proc.pid
    store.mark_run_started(run_id, pid)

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
    )

    if not store.mark_run_started(ns.run_id, os.getpid()):
        return 1
    exit_code = 1
    try:
        with prompt_file.open("r", encoding="utf-8") as fin, log_file.open("w", encoding="utf-8") as fout:
            proc = subprocess.run(
                cmd,
                cwd=str(work_dir),
                env=toolchain_env(worker=True),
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
    try:
        head_commit = resolve_commit(work_dir, "HEAD")
    except (ValueError, OSError, subprocess.TimeoutExpired):
        head_commit = ""
        exit_code = exit_code or 1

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
