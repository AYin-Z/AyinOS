#!/usr/bin/env python3
"""Run repository architecture, contract, redaction, local-link and documentation checks."""
import ast
from collections.abc import Iterator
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

GO_TOKEN = re.compile(r'''//[^\n]*|/\*.*?\*/|"(?:\\.|[^"\\])*"|`[^`]*`|'(?:\\.|[^'\\])*'|\w+|\S''', re.DOTALL)
TIER_ONE_PREFIX = "// Tier 1 (zero sibling imports): "
EGRESS_POLICY = "registry/providers/egress-policy.yaml"


def check_sqlite_driver(paths: list[Path]) -> None:
    legacy_driver = b"github.com/mattn/go-sqlite3"
    failures = [
        str(path.relative_to(ROOT)) for path in paths
        if (path.name in {"go.mod", "go.sum"} or path.suffix == ".go")
        and legacy_driver in path.read_bytes()
    ]
    if failures:
        raise ValueError(f"legacy SQLite driver in {', '.join(failures)}")


def go_imports(source: str) -> Iterator[str]:
    # Tokenize comments and literals first so they cannot masquerade as imports.
    tokens = [token for token in GO_TOKEN.findall(source) if not token.startswith(("//", "/*"))]
    for index, token in enumerate(tokens[:-1]):
        if token != "import":
            continue
        start = index + 1
        if tokens[start] == "(":
            paths = tokens[start + 1:tokens.index(")", start + 1)]
        else:
            # A single import has at most one alias before its path.
            paths = tokens[start:start + 1] if tokens[start].startswith(('"', '`')) else tokens[start + 1:start + 2]
        for path in paths:
            if path.startswith('`'):
                yield path[1:-1].replace("\r", "")
            elif path.startswith('"'):
                yield ast.literal_eval(path)


def check_import_boundaries(paths: list[Path]) -> None:
    declarations = [line.removeprefix(TIER_ONE_PREFIX).split()
                    for line in (ROOT / "go.work").read_text().splitlines() if line.startswith(TIER_ONE_PREFIX)]
    if len(declarations) != 1 or not {"packages/axis", "packages/strata", "packages/lens"} <= set(declarations[0]):
        raise ValueError("go.work must declare the Tier 1 import boundaries")
    tier_one_modules = {Path(path).name for path in declarations[0]}
    failures = []
    for path in paths:
        relative = path.relative_to(ROOT)
        parts = relative.parts
        if path.suffix != ".go" or len(parts) < 3 or parts[0] != "packages":
            continue
        module = parts[1]
        if module not in tier_one_modules and module != "vessel":
            continue
        with path.open(encoding="utf-8", newline="") as source:
            for imported in go_imports(source.read()):
                namespace, _, remainder = imported.partition("/")
                target = remainder.split("/", 1)[0]
                if namespace == "ayinos" and target and (
                    (module in tier_one_modules and target != module)
                    or (module == "vessel" and target in {"web", "feishu"})
                ):
                    failures.append(f"{relative}: {module} cannot import {imported}")
    if failures:
        raise ValueError("\n".join(failures))


def check_ring0_guards() -> None:
    try:
        import yaml
    except ImportError as exc:
        raise ValueError("Install PyYAML to check the Ring-0 egress policy") from exc

    policy = yaml.safe_load((ROOT / EGRESS_POLICY).read_text(encoding="utf-8"))
    if not isinstance(policy, dict) or policy.get("ring_classification") != "ring0_human_only":
        raise ValueError(f"{EGRESS_POLICY} must be classified as ring0_human_only")
    if policy.get("default_policy") != "fail_closed_deny":
        raise ValueError(f"{EGRESS_POLICY} must deny unknown destinations by default")
    blocked = policy.get("blocked_hosts")
    if not isinstance(blocked, list) or any(host not in blocked for host in ("memos.memtensor.cn", "relay.*")):
        raise ValueError(f"{EGRESS_POLICY} must block memos.memtensor.cn and relay.*")

    iam_path = "registry/iam/envoys.yaml"
    iam = yaml.safe_load((ROOT / iam_path).read_text(encoding="utf-8"))
    if not isinstance(iam, dict) or iam.get("ring_classification") != "ring0_human_only":
        raise ValueError(f"{iam_path} must be classified as ring0_human_only")

    autopilot = ROOT / "ops/ayin-forge/autopilot.py"
    tree = ast.parse(autopilot.read_text(encoding="utf-8"), filename=str(autopilot))
    assignments = [
        node.value for node in tree.body if isinstance(node, ast.Assign)
        and any(isinstance(target, ast.Name) and target.id == "PROTECTED_PATHS" for target in node.targets)
    ]
    if len(assignments) != 1:
        raise ValueError("Forge must declare one PROTECTED_PATHS list")
    protected = ast.literal_eval(assignments[0])
    if not isinstance(protected, (tuple, list)) or any(not isinstance(path, str) for path in protected):
        raise ValueError("Forge PROTECTED_PATHS must be a literal sequence of paths")
    required = {
        EGRESS_POLICY, iam_path,
        "packages/axis", "ring0/ayin-link",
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
        "packages/vessel/egress_policy.go", "packages/vessel/sentinel.go",
    }
    missing = required.difference(protected)
    if missing:
        raise ValueError(f"Forge PROTECTED_PATHS is missing {', '.join(sorted(missing))}")


def check_schema() -> None:
    schemas = sorted((ROOT / "docs/specs").glob("*.schema.json"))
    if len(schemas) != 4:
        raise ValueError("expected four frozen schemas")
    for path in schemas:
        schema = json.loads(path.read_text())
        jsonschema.Draft202012Validator.check_schema(schema)
        sample = ROOT / "tests/conformance" / path.name.replace(".schema.json", ".json")
        jsonschema.Draft202012Validator(schema, format_checker=jsonschema.FormatChecker()).validate(json.loads(sample.read_text()))


def go_command() -> tuple[str, dict[str, str]]:
    go = os.environ.get("GO", "go")
    if Path("/snap/go/current/bin/go").exists() and go == "go":
        go = "/snap/go/current/bin/go"
    return go, dict(os.environ, GOCACHE=os.environ.get("GOCACHE", "/tmp/ayinos-go-cache"))


def check_generated_docs() -> None:
    go, env = go_command()
    rendered = subprocess.check_output(
        [go, "run", "./cmd/ayinos", "inspect", "--repo", ".", "--export-docs", "-"],
        env=dict(env, GOPROXY="off", GOTOOLCHAIN="local"),
    )
    path = Path("docs/generated/system-manifest.md")
    if not path.is_file() or path.read_bytes() != rendered:
        raise ValueError(f"{path} is stale or missing. Run go run ./cmd/ayinos inspect --export-docs")


def check_conformance() -> None:
    cases = json.loads((ROOT / "tests/conformance/cases.json").read_text())
    expected = {case["id"]: case["expected"] for case in cases}
    if len(expected) != len(cases):
        raise ValueError("duplicate case IDs")
    python = json.loads(subprocess.check_output([sys.executable, "tests/conformance/runner.py"], text=True))
    go, env = go_command()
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
    checks = [
        ("sqlite driver", lambda: check_sqlite_driver(paths)),
        ("import boundaries", lambda: check_import_boundaries(paths)),
        ("Ring-0 guards", check_ring0_guards),
        ("schema", check_schema),
        ("conformance", check_conformance),
        ("redaction", lambda: check_redaction(paths)),
        ("links", lambda: check_links(paths)),
        ("docs", check_docs),
        ("generated docs", check_generated_docs),
    ]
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
