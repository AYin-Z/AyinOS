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
| Live | Pi Envoy chat (v0.3-alpha) | With `--pi-bin` and a provider credential, Feishu and Cockpit run Pi 0.73 in a private namespace. Both receive streaming assistant text and tool progress. The daemon alone authenticates to DeepSeek. |
| Live | Ring-2 RSI | Routing changes run in a canary cohort. Lens records outcomes for promotion or rollback, with a cooldown after rollback. |
| Live | Scoped MCP and skills | Each Pi step receives a short-lived bearer and a private loopback endpoint. The gateway lists the authorized tools. Pi receives cleared active skills, the Envoy persona, local time and recent Matter history. Project groups get scoped Strata search. Every cloud turn passes Sentinel, with a six-turn, 90-second limit. |
| Live | Owner orchestration | Authorized Envoys can write an 800-rune summary or artifact and request one Codex child per step. Axis binds L2 approval to the task and registered repository before S1 creates its worktree. Feishu and Cockpit share the decision. Native Codex uses the local model route. |
| Owner CLI · Stage B | Strata ingestion and lake export | `ayinos strata sanitize` stages MemOS exports under `/srv/vol1/strata/quarantine`. The user store holds 33,880 sanitized memories in 44,852 indexed chunks. Search, explicit commit, JSONL lake export and golden evaluation have passed isolated smoke tests. |
| Dormant | Windows hands | Execution on the owner's Windows desktop remains a future node capability. |

Pi sees its own runtime, materialized skills and a scoped gateway. The host databases and credentials stay outside its filesystem. A local-only hit ends the cloud conversation. The daemon admits one Pi process at a time within the service memory budget. Without `--pi-bin`, chat uses the existing direct Sentinel client.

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
