"""Real v0.5.0 binary -> candidate binary, process restart and counter recovery."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tarfile
import tempfile
import threading
from concurrent.futures import ThreadPoolExecutor

import contracts
import regression_mutations

ROOT = contracts.ROOT
LEGACY = "3855fc7b4d1a5d4f9d1fca53e974a77f7f81b594"


def write_raw_log(path, raw):
    # Preserve exact bytes on Windows too; text-mode newline conversion must
    # never make the recorded digest differ from the delivered raw evidence.
    Path(path).write_bytes(raw.encode("utf-8"))
    return contracts.digest(path)


def run(output):
    output = Path(output)
    output.mkdir(parents=True, exist_ok=True)
    report = {"candidate": contracts.revision(), "legacy_commit": LEGACY,
              "source_sha256": regression_mutations.source_hash(),
              "working_tree_dirty": not contracts.clean(), "status": "failed", "commands": []}
    env = contracts.go_environment(ROOT)
    env.update(GOWORK="off", GOTOOLCHAIN="local", GOFLAGS="-buildvcs=false")
    records_lock = threading.Lock()

    def execute(argv, cwd=ROOT):
        result = subprocess.run(list(map(str, argv)), cwd=cwd, env=env, capture_output=True,
                                text=True, encoding="utf-8", errors="replace", timeout=180)
        raw = result.stdout + result.stderr
        with records_lock:
            name = f"history-{len(report['commands']):02d}.log"
            digest = write_raw_log(output / name, raw)
            report["commands"].append({"argv": list(map(str, argv)), "exit_code": result.returncode,
                                       "log": name, "sha256": digest})
        if result.returncode:
            raise ValueError("historical regression failed: " + name + "\n" + raw)
        return json.loads(result.stdout) if result.stdout.strip().startswith(("[", "{")) else result.stdout

    try:
        actual = contracts.command(["git", "rev-parse", "refs/tags/v0.5.0^{commit}"]).strip()
        if actual != LEGACY:
            raise ValueError("immutable legacy tag missing or changed; fetch the fixed v0.5.0 history")
        archive = subprocess.run(["git", "archive", LEGACY, "go.mod", "go.sum", "VERSION", "application",
                                  "domain", "events", "kernel", "modules", "observability", "persistence",
                                  "platform", "security", "tenancy", "transport"],
                                 cwd=ROOT, capture_output=True, check=True).stdout
        report["legacy_archive_sha256"] = hashlib.sha256(archive).hexdigest()
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(prefix="history-regression-", dir=ROOT / ".cache") as directory:
            root = Path(directory)
            old = root / "legacy"
            old.mkdir()
            with tarfile.open(fileobj=io.BytesIO(archive)) as bundle:
                bundle.extractall(old, filter="data")
            fixture = ROOT / "tests/fixtures/history/_serialnumber"
            legacy_fixture = old / "fixture"
            legacy_fixture.mkdir()
            (legacy_fixture / "main.go").write_bytes((fixture / "main.go").read_bytes())
            (legacy_fixture / "upgrade.go").write_text('''package main
import("context";"errors";"github.com/pangolin-framework/pangolin/persistence/sqlite";"github.com/pangolin-framework/pangolin/modules/serialnumber")
func upgradeCounters(context.Context,*sqlite.Resource,*serialnumber.ValueSourceRegistry)error{return errors.New("v0.5.0 has no forward-upgrade implementation")}
''', encoding="utf-8")
            suffix = ".exe" if os.name == "nt" else ""
            old_binary, current_binary = root / ("legacy-fixture" + suffix), root / ("candidate-fixture" + suffix)
            execute(["go", "build", "-o", old_binary, "./fixture"], old)
            execute(["go", "build", "-o", current_binary, fixture / "main.go", fixture / "upgrade.go"])
            database = root / "history.db"
            seed = execute([old_binary, "-phase", "seed", "-db", database])
            if seed != [*[f"ORD-{i:03d}" for i in range(1, 8)], "TPE-001", "TPE-002", "TPE-003", "KHH-001", "KHH-002"]:
                raise ValueError("legacy runtime did not create the expected historical high-water marks")
            execute([current_binary, "-phase", "upgrade", "-db", database])
            if execute([current_binary, "-phase", "next", "-db", database]) != ["ORD-008"]:
                raise ValueError("upgrade reset or reused an issued serial")
            execute([current_binary, "-phase", "update", "-db", database])
            if execute([current_binary, "-phase", "next", "-db", database]) != ["ORD-009"]:
                raise ValueError("settings update/restart reset the high-water mark")
            for key, expected in (("TPE", "TPE-004"), ("KHH", "KHH-003")):
                if execute([current_binary, "-phase", "next", "-db", database, "-name", "branches", "-key", key]) != [expected]:
                    raise ValueError("keyed historical counter was not preserved: " + key)
            with ThreadPoolExecutor(max_workers=2) as writers:
                results = list(writers.map(lambda _: execute([current_binary, "-phase", "next", "-db", database]), range(2)))
            if sorted(results) != [["ORD-010"], ["ORD-011"]]:
                raise ValueError("independent processes reused an issued number: " + repr(results))
            # Independent readers reconcile the real persisted counter rows.
            with sqlite3.connect(database) as observer:
                counters = observer.execute("SELECT value FROM pangolin_sequence_sequences ORDER BY value").fetchall()
                if counters != [(3,), (4,), (11,)]:
                    raise ValueError("persisted high-water marks differ: " + repr(counters))
            observer.close()
            (output / "history-observer.json").write_text(json.dumps(counters) + "\n", encoding="utf-8")
            report["observer_sha256"] = contracts.digest(output / "history-observer.json")
            report["histories"] = ["v0.5.0-real-runtime-upgrade", "restart-after-settings-change", "keyed-counter-high-water", "concurrent-process-writers"]
        if regression_mutations.source_hash() != report["source_sha256"]:
            raise ValueError("source changed during historical verification")
        report["status"] = "passed"
    finally:
        (output / "history-regressions.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    return report


def validate(report, candidate, directory):
    required = {"v0.5.0-real-runtime-upgrade", "restart-after-settings-change", "keyed-counter-high-water", "concurrent-process-writers"}
    if report.get("candidate") != candidate or report.get("source_sha256") != regression_mutations.source_hash() or report.get("status") != "passed" or report.get("legacy_commit") != LEGACY or set(report.get("histories", [])) != required:
        raise ValueError("historical evidence is incomplete or for another candidate")
    if len(report.get("commands", [])) != 11:
        raise ValueError("historical command evidence missing")
    outcomes = {}
    for command in report["commands"]:
        path = (Path(directory) / command["log"]).resolve()
        if not path.is_relative_to(Path(directory).resolve()) or command["exit_code"] != 0 or contracts.digest(path) != command["sha256"]:
            raise ValueError("historical command failed or raw hash mismatch")
        argv = command["argv"]
        if "-phase" in argv:
            phase = argv[argv.index("-phase") + 1]
            outcomes.setdefault(phase, []).append(json.loads(path.read_text(encoding="utf-8")))
    seed = [*[f"ORD-{i:03d}" for i in range(1, 8)], "TPE-001", "TPE-002", "TPE-003", "KHH-001", "KHH-002"]
    if outcomes.get("seed") != [seed] or sorted(outcomes.get("next", [])) != sorted([[x] for x in ("ORD-008", "ORD-009", "ORD-010", "ORD-011", "TPE-004", "KHH-003")]) or outcomes.get("update") != [None] or len(outcomes.get("upgrade", [])) != 1 or outcomes["upgrade"][0].get("Migrated") != 3:
        raise ValueError("historical raw outcomes differ from required high-water history")
    observer = Path(directory) / "history-observer.json"
    if contracts.digest(observer) != report.get("observer_sha256") or json.loads(observer.read_text()) != [[3], [4], [11]]:
        raise ValueError("historical independent counter reconciliation failed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", default="artifacts/history-regressions")
    print(json.dumps(run(parser.parse_args().output), indent=2))
