"""Check reviewed bidirectional invariant coverage and honest governance status."""
import json
import re
from pathlib import Path
import contracts
import usecase_evidence


def validate(entries, invariants, governance, root=contracts.ROOT):
    cases = {e["id"]: e for e in entries}
    risk = {e["id"] for e in entries if e["priority"] in ("P0", "P1")}
    records = {r["id"]: r for r in invariants}
    if len(records) != len(invariants):
        raise ValueError("duplicate invariant ID")
    covered = set()
    for identifier, record in records.items():
        if not record.get("statement") or not record.get("owner") or not (root / record["owner"]).is_dir():
            raise ValueError("invariant statement or owning package missing")
        file, _, anchor = record["spec"].partition("#")
        if not anchor or 'id="' + anchor + '"' not in (root / file).read_text(encoding="utf-8"):
            raise ValueError("invariant authority reference missing")
        reverse = {e["id"] for e in entries if identifier in e.get("invariants", [])} & risk
        if set(record["usecases"]) != reverse or len(record["usecases"]) != len(reverse):
            raise ValueError("invariant reverse mapping differs")
        oracle = record.get("oracle", {})
        if not oracle.get("kind") or not oracle.get("observation") or set(oracle.get("sources", [])) != {cases[i]["test"] for i in reverse}:
            raise ValueError("independent oracle declaration missing")
        covered |= reverse
    if covered != risk or any(not e.get("invariants") or set(e["invariants"]) - records.keys() for e in entries):
        raise ValueError("high-risk UC invariant coverage incomplete")
    identifiers = set()
    for rule in governance["rules"]:
        if rule["rule_id"] in identifiers or rule["status"] not in ("PROPOSED", "ACCEPTED", "ENFORCED") or not rule["owner"] or not (root / rule["gate"]).is_file():
            raise ValueError("invalid governance record")
        identifiers.add(rule["rule_id"])
        if rule["status"] == "ENFORCED" and (not re.fullmatch("[0-9a-f]{40}", rule.get("effective_commit") or "") or not rule.get("evidence")):
            raise ValueError("ENFORCED requires effective commit and same-candidate evidence")
    return {"invariants": len(records), "high_risk_usecases": len(risk), "rules": len(identifiers)}


def check(root=contracts.ROOT):
    for module in ("root", *usecase_evidence.OPTIONAL):
        usecase_evidence.catalog(root, module)
    return validate(*[json.loads((root / path).read_text(encoding="utf-8")) for path in
                     ("tests/usecases/manifest.json", "tests/quality/invariants.json", "tests/quality/governance.json")], root=root)


if __name__ == "__main__":
    print(json.dumps(check(), indent=2))
