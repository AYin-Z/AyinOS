#!/usr/bin/env python3
"""Run repository contract, redaction, local-link and documentation checks."""
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[2]
os.chdir(ROOT)
try:
    import jsonschema
except ImportError:
    sys.exit("Install jsonschema (Draft 2020-12 support) to run this gate")


def check_schema() -> None:
    schemas = sorted((ROOT / "docs/specs").glob("*.schema.json"))
    if len(schemas) != 4:
        raise ValueError("expected four frozen schemas")
    for path in schemas:
        schema = json.loads(path.read_text())
        jsonschema.Draft202012Validator.check_schema(schema)
        sample = ROOT / "tests/conformance" / path.name.replace(".schema.json", ".json")
        jsonschema.Draft202012Validator(schema, format_checker=jsonschema.FormatChecker()).validate(json.loads(sample.read_text()))


def check_conformance() -> None:
    cases = json.loads((ROOT / "tests/conformance/cases.json").read_text())
    expected = {case["id"]: case["expected"] for case in cases}
    if len(expected) != len(cases):
        raise ValueError("duplicate case IDs")
    python = json.loads(subprocess.check_output([sys.executable, "tests/conformance/runner.py"], text=True))
    go = os.environ.get("GO", "go")
    if Path("/snap/go/current/bin/go").exists() and go == "go":
        go = "/snap/go/current/bin/go"
    env = dict(os.environ, GOCACHE=os.environ.get("GOCACHE", "/tmp/ayinos-go-cache"))
    actual = json.loads(subprocess.check_output([go, "run", "tests/conformance/main.go"], text=True, env=env))
    if python != expected:
        raise ValueError(f"Python mismatch: {python} != {expected}")
    if actual != expected:
        raise ValueError(f"Go mismatch: {actual} != {expected}")
    subprocess.run([go, "test", "-count=1", "./..."], cwd=ROOT / "tests/conformance", env=env, check=True)


def files() -> list[Path]:
    result = subprocess.check_output(["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"])
    return [ROOT / os.fsdecode(p) for p in result.split(b"\0") if p and (ROOT / os.fsdecode(p)).is_file()]


def check_redaction(paths: list[Path]) -> None:
    # Detect likely credentials and public IPv4 addresses; print locations only.
    secret = re.compile(r'(?i)\b(?:api[_-]?key|access[_-]?token|password|secret)\s*[:=]\s*["\'][A-Za-z0-9_./+\-=]{20,}["\']')
    ip = re.compile(r'(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?![\w.])')
    failures = []
    for path in paths:
        try:
            content = path.read_text(encoding="utf-8")
        except (UnicodeError, OSError):
            continue
        for n, line in enumerate(content.splitlines(), 1):
            if secret.search(line):
                failures.append(f"{path.relative_to(ROOT)}:{n}: credential-like assignment")
            for match in ip.finditer(line):
                try:
                    addr = ipaddress.ip_address(match.group())
                except ValueError:
                    continue
                if addr.is_global:
                    failures.append(f"{path.relative_to(ROOT)}:{n}: public IP")
    if failures:
        raise ValueError("\n".join(failures))


def check_links(paths: list[Path]) -> None:
    failures = []
    for path in paths:
        if path.suffix != ".md":
            continue
        text = path.read_text(encoding="utf-8")
        text = re.sub(r"```.*?```", "", text, flags=re.S)
        for target in re.findall(r'(?<!!)\[[^\]]+\]\(([^\s)]+)', text):
            target = target.strip('<>')
            parts = urlsplit(target)
            if parts.scheme or target.startswith(('#', '/', '//')):
                continue
            candidate = path.parent / unquote(parts.path)
            if parts.path and not candidate.exists():
                failures.append(f"{path.relative_to(ROOT)}: {target}")
    if failures:
        raise ValueError("\n".join(failures))


def check_docs() -> None:
    index = (ROOT / "docs/specs/README.md").read_text()
    for schema in (ROOT / "docs/specs").glob("*.schema.json"):
        if schema.name not in index or schema.name.replace(".schema.json", ".md") not in index:
            raise ValueError(f"spec index missing {schema.name}")
    for name in ("docs/project/status.md", "CHANGELOG.md", "tests/conformance/README.md"):
        if not (ROOT / name).is_file():
            raise ValueError(f"missing {name}")
    readme = (ROOT / "tests/conformance/README.md").read_text()
    if "check_repo.py" not in readme or "cases.json" not in readme:
        raise ValueError("conformance documentation is stale")


def main() -> int:
    paths = files()
    checks = [("schema", check_schema), ("conformance", check_conformance), ("redaction", lambda: check_redaction(paths)), ("links", lambda: check_links(paths)), ("docs", check_docs)]
    failed = False
    for name, check in checks:
        try:
            check()
            print(f"PASS {name}", flush=True)
        except Exception as exc:
            failed = True
            print(f"FAIL {name}: {exc}", flush=True)
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
