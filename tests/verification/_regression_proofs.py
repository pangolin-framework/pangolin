"""Synthetic protocol fixtures for verifier tests; never runtime acceptance evidence."""
import json
import contracts
import regression_mutations
import history_regressions


def fixture(root, candidate="a" * 40):
    artifacts = {}
    def write(name, value, raw=False):
        (root / name).write_text(value if raw else json.dumps(value), encoding="utf-8")
        artifacts[name] = contracts.digest(root / name)
        return artifacts[name]
    mutation = {"candidate": candidate, "source_sha256": regression_mutations.source_hash(), "status": "passed", "mutants": []}
    for identifier, _, _, _, _, _, target in regression_mutations.MUTANTS:
        record = {"id": identifier}
        for phase in ("baseline", "mutant"):
            action = "pass" if phase == "baseline" else "fail"
            events = [{"Action": "run", "Package": "fixture", "Test": target}, {"Action": action, "Package": "fixture", "Test": target}, {"Action": action, "Package": "fixture"}]
            name = identifier + "-" + phase + ".jsonl"
            digest = write(name, "\n".join(json.dumps(e) for e in events), True)
            record[phase] = {"log": name, "sha256": digest, "exit_code": 0 if phase == "baseline" else 1}
        mutation["mutants"].append(record)
    history = {"candidate": candidate, "source_sha256": mutation["source_sha256"], "status": "passed", "legacy_commit": history_regressions.LEGACY,
               "histories": ["v0.5.0-real-runtime-upgrade", "restart-after-settings-change", "keyed-counter-high-water", "concurrent-process-writers"], "commands": []}
    seed = [*[f"ORD-{i:03d}" for i in range(1, 8)], "TPE-001", "TPE-002", "TPE-003", "KHH-001", "KHH-002"]
    for phase, result in [(None, None), (None, None), ("seed", seed), ("upgrade", {"Migrated": 3}), ("update", None), *[("next", [v]) for v in ("ORD-008", "ORD-009", "TPE-004", "KHH-003", "ORD-010", "ORD-011")]]:
        name = "history-" + str(len(history["commands"])) + ".log"
        digest = write(name, result)
        history["commands"].append({"argv": ["fixture", "-phase", phase] if phase else ["go", "build"], "exit_code": 0, "log": name, "sha256": digest})
    history["observer_sha256"] = write("history-observer.json", [[3], [4], [11]])
    write("regression-mutations.json", mutation)
    write("history-regressions.json", history)
    return artifacts, mutation, history
