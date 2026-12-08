#!/usr/bin/env python3
"""Run `go vet ./...` and `go test` across every Go module in the AyinOS repository."""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SEARCH_ROOTS = ("packages", "adapters", "tests", "cmd")
SKIP_PARTS = {".git", ".local-state", "node_modules", "dist", "__pycache__"}


def find_go_binary() -> str:
    if os.environ.get("GO"):
        return os.environ["GO"]
    snap_go = Path("/snap/go/current/bin/go")
    if snap_go.exists():
        return str(snap_go)
    return shutil.which("go") or "go"


def discover_go_modules(repo_root: Path, only: list[str] | None = None) -> list[Path]:
    modules: list[Path] = []
    for rel in SEARCH_ROOTS:
        base = repo_root / rel
        if not base.exists():
            continue
        for gm in sorted(base.rglob("go.mod")):
            if any(part in SKIP_PARTS for part in gm.parts):
                continue
            mod_dir = gm.parent
            rel_dir = str(mod_dir.relative_to(repo_root))
            if only and rel_dir not in only:
                continue
            modules.append(mod_dir)
    return modules


def main() -> int:
    parser = argparse.ArgumentParser(description="Run go vet and go test across all AyinOS Go modules")
    parser.add_argument("--no-race", action="store_true", help="Disable -race detector")
    parser.add_argument("--module", action="append", default=[], help="Specific module relative path (repeatable)")
    parser.add_argument("--allow-skip-bwrap", action="store_true", help="Allow namespace tests to skip when Bubblewrap is unavailable")
    args = parser.parse_args()

    go_bin = find_go_binary()
    env = dict(os.environ)
    env.setdefault("GOCACHE", "/tmp/ayinos-go-cache")

    if not args.allow_skip_bwrap and Path("/usr/bin/bwrap").exists():
        env["AYINOS_REQUIRE_BWRAP"] = "1"

    modules = discover_go_modules(ROOT, only=args.module or None)
    missing = sorted(set(args.module) - {mod.relative_to(ROOT).as_posix() for mod in modules})
    if missing:
        print(f"FAIL: unknown Go module path(s): {', '.join(missing)}", file=sys.stderr)
        return 1
    if not modules:
        print("FAIL: no Go modules found under packages/, adapters/, tests/, or cmd/", file=sys.stderr)
        return 1

    failures: list[str] = []
    for mod_dir in modules:
        rel = mod_dir.relative_to(ROOT)
        vet = subprocess.run([go_bin, "vet", "./..."], cwd=str(mod_dir), env=env, capture_output=True, text=True)
        if vet.returncode != 0:
            failures.append(f"{rel} (go vet):\n{(vet.stdout + vet.stderr).strip()}")
            print(f"FAIL vet  {rel}", flush=True)
            continue

        test_cmd = [go_bin, "test"]
        if not args.no_race:
            test_cmd.append("-race")
        if env.get("AYINOS_REQUIRE_BWRAP") == "1":
            test_cmd.append("-count=1")
        test_cmd.append("./...")
        tst = subprocess.run(test_cmd, cwd=str(mod_dir), env=env, capture_output=True, text=True)
        if tst.returncode != 0:
            failures.append(f"{rel} (go test):\n{(tst.stdout + tst.stderr).strip()}")
            print(f"FAIL test {rel}", flush=True)
            continue

        print(f"PASS {rel}", flush=True)

    if failures:
        print("\n--- FAILURE DETAILS ---", file=sys.stderr)
        for item in failures:
            print(item, file=sys.stderr)
            print("", file=sys.stderr)
        return 1

    print(f"ALL {len(modules)} GO MODULE(S) PASSED", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
