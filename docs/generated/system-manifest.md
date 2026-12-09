# AyinOS Compiled System Manifest

> **DO NOT EDIT.** Regenerate from the repository with `ayinos inspect --export-docs`.

## Modules & Tier Boundaries

| Module | Workspace path | Tier 1 boundary |
| --- | --- | --- |
| ayinos/feishu | adapters/feishu | — |
| ayinos/cmd | cmd | — |
| ayinos/axis | packages/axis | Zero sibling imports |
| ayinos/lens | packages/lens | Zero sibling imports |
| ayinos/strata | packages/strata | Zero sibling imports |
| ayinos/vessel | packages/vessel | — |
| ayinos/web | packages/web | — |
| ayinos/conformance | tests/conformance | — |
| ayinos/resilience | tests/resilience | — |

## Ring-0 Egress Policy

| Provider | Kind | Endpoint | Max egress rank |
| --- | --- | --- | --- |
| anthropic-official | owner_cloud | https://api.anthropic.com | 1 |
| bailian-official | official_compliant_direct | https://dashscope.aliyuncs.com | 2 |
| deepseek-official | official_compliant_direct | https://api.deepseek.com | 2 |
| local-gpu | local_loopback | http://127.0.0.1:8086 | 3 |
| openai-official | owner_cloud | https://api.openai.com | 1 |

Default policy `fail_closed_deny`. Blocked hosts `memos.memtensor.cn`, `relay.*`.

## Envoys & IAM Projections

| Envoy | Default route | Surface cap | Max egress rank | Allowed MCP tools | Default spaces |
| --- | --- | --- | --- | --- | --- |
| architect | local | T0_TRUSTED_API | 2 | strata.search, matters.list, blackboard.read, blackboard.write, axis.spawn_run, ops.read.health, extprod.read.health, extprod.read.logs, extprod.apply.static_bundle | owner:personal, project:*, research:* |
| project-manager | local | T0_TRUSTED_API | 2 | strata.search, matters.list, blackboard.read, blackboard.write, axis.spawn_run, ops.read.health, extprod.read.health, extprod.read.logs, extprod.apply.static_bundle, extprod.apply.upsert_batch | owner:personal, project:*, research:* |
| secretary | local | T0_TRUSTED_API | 2 | strata.search, matters.list, blackboard.read, blackboard.write, axis.spawn_run, ops.read.health, strata.ingest | owner:personal, project:*, research:* |
| teacher | local | T0_TRUSTED_API | 2 | — | owner:personal, project:*, research:* |

## Declarative Skills

| Skill | Lifecycle | Triggers | Required MCP tools | Egress floor |
| --- | --- | --- | --- | --- |
| external-prod-deploy | active | external-prod-static-deploy | extprod.read.health, extprod.read.logs, extprod.apply.static_bundle | 1 |
| gb-etl-normalizer | active | gb-data-normalization, resumable-production-import | extprod.apply.upsert_batch | 1 |
| go-offline-debug | active | go-test-failure, go-race-report, offline-go-build | — | 1 |
| lazy-memory-harvest | active | external-agent-history-request, p4-idle-sweep | strata.ingest | 3 |

## Cockpit API Routes

| Method | Browser API path |
| --- | --- |
| GET | `/api/v1/approvals` |
| GET | `/api/v1/assets/nodes` |
| GET | `/api/v1/envoys` |
| GET | `/api/v1/evolutions/daily-digest` |
| GET | `/api/v1/health` |
| GET | `/api/v1/lens/summary` |
| GET | `/api/v1/matters` |
| GET | `/api/v1/matters/{id}/blackboard` |
| GET | `/api/v1/matters/{id}/tree` |
| GET | `/api/v1/previews` |
| GET | `/api/v1/profile` |
| GET | `/api/v1/runs/{id}/pty` |
| GET | `/api/v1/runs/{id}/trace` |
| GET | `/api/v1/strata/provenance/{id}` |
| GET | `/api/v1/stream` |
| POST | `/api/v1/approvals/{id}/decide` |
| POST | `/api/v1/evolutions/{id}/rollback` |
| POST | `/api/v1/matters/adopt` |
| POST | `/api/v1/runs` |
| POST | `/api/v1/runs/{id}/attach` |
| POST | `/api/v1/runs/{id}/cancel` |
| POST | `/api/v1/runs/{id}/handoff` |
| POST | `/api/v1/runs/{id}/preview/decide` |
| POST | `/api/v1/ws-ticket` |

## Runtime Ports & Systemd Delegation

| Unit setting or daemon flag | Configured value |
| --- | --- |
| --listen | 127.0.0.1:8780 |
| --preview-listen | 127.0.0.1:8781 |
| Delegate | yes |
| DelegateSubgroup | daemon |

Registry and workspace source digest (SHA-256) `bfa31190ac318fda58b3e2c6526f9e8d25bd24f547f354261e0a3ae551957e99`.
