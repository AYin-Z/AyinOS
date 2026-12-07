# Axis work in progress

This is an incomplete, non-production ledger prototype. It must not be wired to
an external provider. In particular, approval policy and verified human identity
are not implemented, budget settlement currently charges the full reservation on confirmation and releases it on failure; actual usage accounting is absent. Concurrent
multi-process writers and crash recovery have not been validated. `RecoverUncertain`
requires exclusive startup and is not a substitute for ownership coordination.
The task/run, acceptance and gate APIs are absent. A persistent
handoff state machine is present, but its writer check is not yet atomically
combined with ledger mutations; it must not be used as production fencing.
Revocation and takeover receipts must be verified by a trusted caller.
The baseline test exercises the two concurrent action cases against SQLite; the other 28 vectors fail explicitly as unimplemented. This is partial replay, not baseline acceptance.

The currently cached SQLite driver requires CGO. Go commands may require a
writable `GOCACHE`; this environment exposes Go at `/snap/go/current/bin/go`.
