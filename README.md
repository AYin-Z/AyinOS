# AyinOS

AyinOS is a personal AI operating system for an owner-run Linux server. A conversation in Feishu or the browser can share a durable task, an approval history and a model budget. The server owns that state across model and harness changes.

## Architecture

| Microkernel primitive | Responsibility |
| --- | --- |
| **Axis** | Owns matters, runs, step transitions, approvals and budget reservations. |
| **Strata** | Keeps source records, corrections and access grants in separate user and system stores. |
| **Vessel** | Runs isolated work, mediates tool access and enforces provider clearance through Sentinel. |
| **Lens** | Records traces, costs and outcomes used to evaluate routing changes. |

Feishu and Cockpit are entry points to the same daemon. **ayin-forge** works out of band on repository changes and requires human approval for protected paths. **AyinLink** owns the independent Ring-0 private network and recovery path. The compiled manifest lists the workspace modules, provider ceilings, Envoy privileges and HTTP routes. [System manifest](docs/generated/system-manifest.md)

## What Is Live Today vs. Dormant by Design

| State | Capability | Operating boundary |
| --- | --- | --- |
| Live | Linux daemon | `ayinosd.service` runs under user systemd. The deployment measured about 22 MiB RSS with Feishu connected. |
| Live | S1 process isolation | Bubblewrap (`bwrap`) supplies the network namespace. Delegated cgroups v2 place a process in its lease at launch and verify the group is empty before retirement. |
| Live | Sentinel Ring-0 egress | A provider's configured clearance limits which data can leave. Unknown destinations are denied. |
| Live | Cockpit | The static daemon embeds the React 19 SPA. Cloudflare Access protects the deployed owner entry point. |
| Live | Feishu and DeepSeek chat | A Feishu WebSocket receives messages. DeepSeek streams replies through Sentinel into CardKit 2.0 cards. Cockpit supports streaming chat on the same backend. |
| Live | Ring-2 RSI | Routing changes run in a canary cohort. Lens records outcomes for promotion or rollback, with a cooldown after rollback. |
| Live | Read-only chat tools | Feishu and Cockpit can query Strata, Matters, blackboard summaries and daemon health within the Envoy and space grants. Project groups get only scoped Strata search. Each cloud turn passes Sentinel, with a six-turn, 90-second limit. |
| Live, repository binding required | Feishu `/codex <repo> <task>` | The owner approves a registered repository and task in Feishu or Cockpit before S1 starts on an independent Git worktree. The production unit currently has no repository bindings. Native Codex uses the local model route. |
| Owner CLI · Stage B | Strata ingestion and lake export | `ayinos strata sanitize` stages MemOS exports under `/srv/vol1/strata/quarantine`. The first batch awaits owner review. Search, explicit commit, JSONL lake export and golden evaluation have passed isolated smoke tests. |
| Dormant | Windows hands | Execution on the owner's Windows desktop remains a future node capability. |

For local review, run `ayinos strata --help`. Each batch directory contains the sanitized JSONL, checksum, rejection ledger and reports. The CLI accepts JSONL, JSON arrays and read-only SQLite exports with a `memories`, `memory` or `records` table. Commit verifies the reviewed bytes and publishes each source atomically. Tombstones and protected heads block replay. Conflicting versions without an explicit correction remain in staging for review. Blob IDs resolve under the selected CAS directory as `<first two hash digits>/<sha256>`. Run the DuckDB hint from the exported manifest’s directory. The five-case synthetic baseline exercises space isolation, clearance, withdrawal and correction. [Smoke dataset](tests/baselines/strata-eval-smoke.jsonl) · [Review status](docs/project/status.md)

## Vocabulary Freeze & Three-Painpoint Rule

Keep the four core primitives fixed for at least 30 days of daily use. A proposal for a new primitive must identify three concrete pain points observed during that period. Record the architectural decision in an ADR. Module boundaries, routes and registry declarations are compiled from source into `docs/generated/system-manifest.md`. The repository gate checks that file byte for byte. [Architecture decisions](docs/adr/README.md) · [Repository gate](ops/scripts/check_repo.py)

## Quickstart

From the repository root on Linux, use Go 1.25 or later and Python 3 with `jsonschema` and `PyYAML`. The race suite uses a C toolchain and Bubblewrap for the kernel sandbox tests. For a fully offline run, populate the Go module cache first.

```sh
go test ./cmd/ayinos
python3 ops/scripts/run_go_tests.py
go run ./cmd/ayinos inspect --export-docs
python3 ops/scripts/check_repo.py
CGO_ENABLED=0 go build -tags cockpit_embed -o ./ayinosd ./cmd/ayinosd
```

With the CLI installed, `ayinos inspect --export-docs` refreshes the tracked Markdown, `ayinos inspect --export-docs -` prints it and `ayinos inspect --json` prints the machine-readable manifest. All three read a checkout offline. Use `--repo DIR` to select it. [Current handoff](docs/project/status.md) · [Release history](CHANGELOG.md)
