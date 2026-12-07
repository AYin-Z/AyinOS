"""Small reference classifier for the synthetic contract examples, not a runtime."""
import json
from pathlib import Path


def classify(case: dict) -> str:
    kind = case["kind"]
    if kind == "submission":
        return "created" if not case["existing"] else ("reused" if case["existing"] == case["incoming"] else "conflict")
    if kind == "correction":
        return "appended" if case["target"] in case["versions"] else "unknown_target"
    if kind == "receipt":
        levels = ["reference_received", "bytes_verified", "local_durable", "independent_replica_verified"]
        required = [True, case["bytes"], case["bytes"] and case["local"], case["bytes"] and case["local"] and case["independent"]]
        return case["level"] if required[levels.index(case["level"])] else "insufficient_evidence"
    if kind == "watermark":
        return "open" if case["applied"] >= max(case["snapshot"], case["latest"]) else "blocked"
    raise ValueError(f"unknown case kind: {kind}")


def main() -> None:
    cases = json.loads((Path(__file__).parent / "cases.json").read_text())
    print(json.dumps({case["id"]: classify(case) for case in cases}, sort_keys=True))


if __name__ == "__main__":
    main()
