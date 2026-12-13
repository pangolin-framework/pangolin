"""Unified cumulative verification and two-platform release Gate CLI.

Usage:
  python scripts/verify.py verify --project <name> [--race] [--external-broker-fixture]
  python scripts/verify.py gate --commit <40-hex-sha>

Runs the complete framework acceptance pipeline in a single unified flow:
104 requirements / 593 named subtests, real PostgreSQL/MySQL/SQLite/NATS/IdP
suites, Bookstore multi-process E2E, CLI-generated Bookstore profiles, official
@microsoft/signalr client E2E across all three profiles, five executable release
drills, raw >=92% overall / >=90% per-framework-package statement coverage, and
a single Spec 13.6 per-profile evidence index.
"""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time
from urllib.parse import urlsplit, urlunsplit
import uuid

import contracts
import evidence_index
import nats_fixture
import product_version
import release_manifest
import test_runner

ROOT = contracts.ROOT
PROJECT_RE = release_manifest.PROJECT_RE
REALTIME_DATABASE_FORMAT = re.compile(r"pangolin_rt_[0-9a-f]{12}")


def database_env(env=None):
    """Resolve both real backend DSNs; explicit values win over the host fixture."""
    values = dict(os.environ if env is None else env)
    postgres = (values.get("PANGOLIN_DATABASE_POSTGRES_DSN") or "").strip()
    if not postgres:
        postgres = values.get("PANGOLIN_M1_APP_DSN") or "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"
    port = (values.get("PANGOLIN_M5_MYSQL_PORT") or "").strip() or "15543"
    int(port)
    mysql = (values.get("PANGOLIN_DATABASE_MYSQL_DSN") or "").strip() or "pangolin_database:local-database-only@tcp(127.0.0.1:" + port + ")/pangolin_db_contracts"
    if not postgres.strip() or not mysql.strip():
        raise ValueError("database acceptance requires non-empty PANGOLIN_DATABASE_POSTGRES_DSN and PANGOLIN_DATABASE_MYSQL_DSN")
    return {"PANGOLIN_DATABASE_POSTGRES_DSN": postgres, "PANGOLIN_DATABASE_MYSQL_DSN": mysql}


def prepare_pg_clients(project):
    """Select PostgreSQL clients before cumulative integration and race."""
    mode = os.getenv("PANGOLIN_M6_PG_MODE", "")
    if mode:
        if mode not in ("host", "container"):
            raise ValueError("unknown PostgreSQL client mode")
        if mode == "container" and not os.getenv("PANGOLIN_M6_PG_CONTAINER_ARGV"):
            raise ValueError("container PostgreSQL clients require a command prefix")
        return
    major = int(contracts.load(ROOT / "deploy/toolchain.json")["postgres"].split(".")[0])
    native = True
    for program in ("pg_dump", "pg_restore"):
        executable = shutil.which(program)
        if not executable:
            native = False
            break
        version = subprocess.run([executable, "--version"], capture_output=True, text=True, check=False)
        match = re.search(r"PostgreSQL\)\s+(\d+)", version.stdout)
        if version.returncode or not match or int(match[1]) < major:
            native = False
            break
    if native:
        os.environ["PANGOLIN_M6_PG_MODE"] = "host"
    else:
        if not re.fullmatch(PROJECT_RE, project):
            raise ValueError("PostgreSQL client fallback requires an isolated verification project")
        os.environ["PANGOLIN_M6_PG_MODE"] = "container"
        os.environ["PANGOLIN_M6_PG_CONTAINER_ARGV"] = json.dumps([
            "docker", "compose", "-p", project, "-f", str(ROOT / "deploy/compose/ci.yaml"),
            "exec", "-T", "postgres",
        ])


def validate_mapping(mapping):
    """Fail closed unless tests/contract/verification.json covers every named subtest cleanly."""
    groups = contracts.load(ROOT / "tests/contract/subtests.json")["groups"]
    release_manifest.check_closure(mapping, groups)
    return mapping


def _run_checked(argv, logs, env=None):
    result = subprocess.run(argv, cwd=ROOT, env=env or contracts.go_environment(ROOT), capture_output=True, text=True, encoding="utf-8", errors="replace")
    logs.append(f"$ {' '.join(map(str, argv))}\n{result.stdout}{result.stderr}")
    if result.returncode != 0:
        raise ValueError(f"command failed (exit {result.returncode}): {' '.join(map(str, argv))}\n{result.stdout}{result.stderr}")
    return result.stdout


def replace_database(dsn, database):
    parts = urlsplit(dsn)
    return urlunsplit(parts._replace(path="/" + database))


def prepare_realtime(report, output, record_composite, packages):
    """Prepare the isolated realtime database, covered demo binary, and npm client dependencies in one composite step."""
    started = time.monotonic()
    output = Path(output)
    required = ("PANGOLIN_M1_ADMIN_DSN", "PANGOLIN_M1_APP_DSN", "PANGOLIN_M1_WORKER_DSN", "PANGOLIN_M1_NATS_URL", "PANGOLIN_M1_ISSUER")
    missing = [name for name in required if not os.getenv(name)]
    if missing:
        raise ValueError("realtime preparation environment missing: " + ", ".join(missing))
    demo_key = os.getenv("PANGOLIN_REALTIME_DEMO_KEY") or os.getenv("PANGOLIN_M7_DEMO_KEY") or "local-ci-realtime-demo-key"
    node = shutil.which("node")
    npm = shutil.which("npm.cmd" if os.name == "nt" else "npm")
    if not node or not npm:
        raise ValueError("official-client harness requires Node.js and npm on the runner")
    covered = output / "realtime-cov"
    covered.mkdir(exist_ok=True)
    race = bool(report.get("requested_race")) and report["platform"]["GOOS"] == "linux"
    db_tool = output / ("realtime-db.exe" if os.name == "nt" else "realtime-db")
    database = "pangolin_rt_" + uuid.uuid4().hex[:12]
    binary = output / ("realtime-demo.exe" if os.name == "nt" else "realtime-demo")
    logs = []
    _run_checked(["node", "--version"], logs)
    _run_checked([npm, "--version"], logs)
    _run_checked([npm, "--prefix", "examples/realtime/client", "ci", "--ignore-scripts"], logs)
    _run_checked(["go", "build", "-o", str(db_tool), "./internal/testkit/cmd/template-db"], logs)
    _run_checked([str(db_tool), "create", database], logs)
    build_argv = ["go", "build", "-cover", "-covermode=atomic"]
    if race:
        build_argv.append("-race")
    build_argv += ["-coverpkg=" + packages, "-o", str(binary), "./examples/realtime"]
    _run_checked(build_argv, logs)
    os.environ.update({
        "GOCOVERDIR": str(covered),
        "PANGOLIN_REALTIME_BINARY": str(binary),
        "PANGOLIN_REALTIME_DEMO_KEY": demo_key,
        "PANGOLIN_M7_DEMO_KEY": demo_key,
        "PANGOLIN_REALTIME_ADMIN_DSN": replace_database(os.environ["PANGOLIN_M1_ADMIN_DSN"], database),
        "PANGOLIN_REALTIME_APP_DSN": replace_database(os.environ["PANGOLIN_M1_APP_DSN"], database),
        "PANGOLIN_REALTIME_WORKER_DSN": replace_database(os.environ["PANGOLIN_M1_WORKER_DSN"], database),
        "PANGOLIN_REALTIME_NATS_URL": os.environ["PANGOLIN_M1_NATS_URL"],
    })
    _run_checked(["go", "run", "./examples/realtime", "--provision"], logs)
    _run_checked([str(binary), "--cleanup-stream", "PANGOLIN_REALTIME_DEMO"], logs)
    record_composite("prepare-realtime", ["prepare-realtime", database], "\n".join(logs), time.monotonic() - started)
    return {
        "realtime": {
            "database": database,
            "database_tool": db_tool.name,
            "binary": binary.name,
            "provisioned": True,
            "race": race,
            "coverage_dir": covered.name,
            "covered_child_binary": True,
        }
    }


def realtime_e2e_step(report, output, record_composite, packages):
    """Run client license audit, official @microsoft/signalr TAP E2E, coverage export, and guaranteed DB cleanup as one step."""
    started = time.monotonic()
    output = Path(output)
    prepared = (report.get("prepare") or {}).get("realtime")
    if not isinstance(prepared, dict) or not prepared.get("provisioned"):
        raise ValueError("realtime fixture was not prepared before E2E")
    npm = shutil.which("npm.cmd" if os.name == "nt" else "npm")
    if not shutil.which("node") or not npm:
        raise ValueError("official-client harness requires Node.js and npm on the runner")
    binary = Path(os.environ["PANGOLIN_REALTIME_BINARY"])
    if not binary.is_file():
        raise ValueError("prepared realtime binary is missing: " + str(binary))
    covered = output / prepared["coverage_dir"]
    logs = []
    tap_stdout = ""
    failed = False
    try:
        _run_checked([sys.executable, "scripts/client_dependencies.py", "--check", "--output", str(output / "client-dependencies.json")], logs)
        tap_result = subprocess.run(
            [npm, "--prefix", "examples/realtime/client", "test", "--", "--test-reporter=tap"],
            cwd=ROOT,
            env=contracts.go_environment(ROOT),
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
        tap_stdout = tap_result.stdout
        if tap_result.returncode != 0:
            raise ValueError(f"official-client harness failed (exit {tap_result.returncode}):\n{tap_result.stdout}{tap_result.stderr}")
        parsed = evidence_index.parse_official_log(tap_stdout)
        raw = {
            "kind": "official-client-harness",
            "status": "passed",
            "command": "e2e-realtime",
            "tests": parsed["tests"],
            "skipped": 0,
            "failed": 0,
            "profiles": parsed["profiles"],
        }
        (output / evidence_index.RELEASE_E2E_FILE).write_bytes((json.dumps(raw, indent=2) + "\n").encode("utf-8"))
        if not list(covered.glob("covmeta.*")) or not list(covered.glob("covcounters.*")):
            raise ValueError("official-client harness produced no coverage instrumentation")
        _run_checked(["go", "tool", "covdata", "textfmt", "-i=" + str(covered), "-o=" + str(output / "e2e-realtime.out")], logs)
    except Exception:
        failed = True
        raise
    finally:
        if prepared.get("database_tool") and prepared.get("database"):
            db_tool = output / prepared["database_tool"]
            if db_tool.is_file():
                drop = subprocess.run([str(db_tool), "drop", str(prepared["database"])], cwd=ROOT, env=contracts.go_environment(ROOT), capture_output=True, text=True, encoding="utf-8", errors="replace")
                logs.append(f"$ {db_tool} drop {prepared['database']} (exit {drop.returncode})\n{drop.stdout}{drop.stderr}")
                if drop.returncode != 0 and not failed:
                    raise ValueError(f"realtime database drop failed (exit {drop.returncode}): {drop.stdout}{drop.stderr}")
    step_comments = "\n".join("# [step] " + line for entry in logs for line in entry.splitlines())
    record_composite("e2e-realtime", [npm, "--prefix", "examples/realtime/client", "test", "--", "--test-reporter=tap"], tap_stdout.rstrip("\n") + "\n" + step_comments + "\n", time.monotonic() - started)
    return [output / "e2e-realtime.out"]


def drills_project(project):
    if not re.fullmatch(PROJECT_RE, project):
        raise ValueError("release drills require a dedicated verification service project: " + project)
    return project


def adopt_host_drills(report, source, target):
    """Check a host-run drill report's provenance, then copy it byte-exact."""
    source = Path(source).resolve()
    target = Path(target)
    if source == target.resolve() or not source.is_relative_to((ROOT / "artifacts").resolve()):
        raise ValueError("host drills must come from a distinct directory inside workspace artifacts")
    report_path = source / "release-drills.json"
    if not report_path.is_file():
        raise ValueError("host drill report missing: " + str(report_path))
    data = contracts.load(report_path)
    platform = report["platform"]["GOOS"] + "-" + report["platform"]["GOARCH"]
    release_manifest.validate_drills(data, source, report["commit"], report["source_sha256"], platform, project=data.get("project"), host_run=True)
    target.mkdir(parents=True, exist_ok=True)
    for path in sorted(path for path in source.rglob("*") if path.is_file()):
        destination = target / path.relative_to(source)
        if not destination.resolve().is_relative_to(target.resolve()):
            raise ValueError("drill artifact escapes its directory: " + str(path))
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(path, destination)
    copied = contracts.load(target / "release-drills.json")
    release_manifest.validate_drills(copied, target, report["commit"], report["source_sha256"], platform, project=copied.get("project"), host_run=True)
    return {"host_run": True, "project": copied["project"]}


def release_steps(report, output, execute):
    """Post-coverage release gate: validate manifest, run drills, emit single release-manifest.json and profile-evidence.json."""
    execute([sys.executable, "scripts/release_manifest.py", "--check"], "release-manifest")
    output = Path(output)
    drills = output / "release-drills"
    host = os.getenv("PANGOLIN_DRILLS_DIR") or os.getenv("PANGOLIN_M6_DRILLS_DIR")
    if host:
        report["release_drills"] = adopt_host_drills(report, host, drills)
    else:
        project = drills_project(report["project"])
        execute([sys.executable, "scripts/release_drills.py", "--output", str(drills), "--project", project], "release-drills")
        report["release_drills"] = {"host_run": False, "project": project}
    if os.getenv("PANGOLIN_RUNNER_IMAGE_ID"):
        report["runner_image"] = {
            "name": os.environ["PANGOLIN_RUNNER_IMAGE"],
            "id": os.environ["PANGOLIN_RUNNER_IMAGE_ID"],
            "dockerfile_sha256": contracts.digest(ROOT / release_manifest.RUNNER_DOCKERFILE_REL),
        }
    evidence = release_manifest.build_evidence(report, output)
    index = evidence_index.write_index({**report, "status": "passed"}, output)
    report["profile_evidence"] = {"path": evidence_index.EVIDENCE_FILE, "totals": index["totals"]}
    report["release"] = {
        "status": evidence["status"],
        "product_version": evidence["product_version"],
        "requirements": evidence["requirements"],
        "subtests": evidence["subtests"],
        "drills": [entry["name"] for entry in evidence["drills"]["entries"]],
        "critical_packages": [entry["package"] for entry in evidence["coverage"]["critical"]],
        "drills_provenance": evidence["drills"]["provenance"],
    }


def validate_realtime_prepared(report, artifacts):
    """Per-platform realtime fixture evidence, fail-closed on the whole shape."""
    realtime = (report.get("prepare") or {}).get("realtime")
    goos = (report.get("platform") or {}).get("GOOS")
    if (
        not isinstance(realtime, dict)
        or not realtime.get("provisioned")
        or realtime.get("covered_child_binary") is not True
        or realtime.get("race") is not (goos == "linux")
        or not isinstance(realtime.get("database"), str)
        or not REALTIME_DATABASE_FORMAT.fullmatch(realtime["database"])
        or realtime.get("binary") not in artifacts
    ):
        raise ValueError("realtime preparation evidence is missing or forged")


def validate_report(report, commit, directory, mapping=None):
    """Validate a single platform verification report and all raw bound artifacts read-only."""
    directory = Path(directory)
    test_runner.validate_report(report, commit, directory)
    mapping = validate_mapping(mapping if mapping is not None else release_manifest.load_mapping(ROOT))
    commands = {command["name"] for command in report["commands"]}
    required_commands = {"python-gates", "prepare-realtime", "e2e-realtime", "release-manifest"}
    if not report.get("release_drills", {}).get("host_run"):
        required_commands.add("release-drills")
    if not required_commands <= commands:
        raise ValueError("verification acceptance commands missing: " + ", ".join(sorted(required_commands - commands)))
    for path in (release_manifest.MAPPING_REL, release_manifest.MANIFEST_REL, release_manifest.CLIENT_DEPS_REL):
        if report["inputs"].get(path) != contracts.digest(ROOT / path):
            raise ValueError("verification input changed after execution: " + path)
    artifacts = {name.replace("\\", "/"): digest for name, digest in report["artifacts"].items()}
    for name in (
        "operations.json", "resilience.json", "drain-normal.json", "drain-deadline.json",
        "release-manifest.json", "release-drills/release-drills.json", "coverage.json",
        "templates.json", "e2e-realtime.out", "client-dependencies.json",
        evidence_index.EVIDENCE_FILE, evidence_index.RELEASE_E2E_FILE,
    ):
        if name not in artifacts:
            raise ValueError("raw verification evidence missing: " + name)
    load = contracts.load(directory / "operations.json")
    if load["records"] != 10000 or load["concurrency"] != 64 or load["reconciled"] != 10000 or len(load["samples"]) < 2:
        raise ValueError("load/recovery reconciliation incomplete")
    resilience = contracts.load(directory / "resilience.json")
    if resilience["sent"] != 4 or resilience["lost"] != 0 or len(resilience["curve"]) < 3:
        raise ValueError("broker recovery reconciliation missing")
    for name, state in (("normal", "succeeded"), ("deadline", "pending")):
        drain = contracts.load(directory / ("drain-" + name + ".json"))
        if not drain["database_last"] or drain["final_state"] != state:
            raise ValueError("drain ordering missing")
    data = contracts.load(directory / "templates.json")
    expected_version = product_version.read(ROOT)
    if data["status"] != "passed" or data["version"] != expected_version or {p["profile"] for p in data["profiles"]} != {"tenant-only", "organization-enabled"}:
        raise ValueError("both generated profiles required for current product version")
    for profile in data["profiles"]:
        if not profile["build_test_start"] or not profile["custom_migration_applied"] or not {"write-tenant-a", "write-tenant-b", "tenant-hint-denied", "owner-dto-rejected", "key-conflict", "semantic-validation"} <= set(profile["checks"]):
            raise ValueError("generated security/UOW contracts missing")
        if profile["profile"] == "organization-enabled" and not {"org-write-2", "org-write-3", "complete-control-plane", "profile-downgrade-blocked"} <= set(profile["checks"]):
            raise ValueError("complete organization template not exercised")
        if not profile["reconciliation"]["force_rls"] or not profile["reconciliation"]["non_privileged_app"] or profile["reconciliation"]["organization_schema"] != (profile["profile"] == "organization-enabled"):
            raise ValueError("generated privilege/RLS reconciliation failed")
        expected = 6 if profile["profile"] == "organization-enabled" else 2
        if any(profile["reconciliation"]["counts"][table] != expected for table in ("pangolin_audit.records", "pangolin_events.outbox", "pangolin_idempotency.results")):
            raise ValueError("generated atomic effects reconciliation missing")
    for command in data["commands"]:
        if command["log"] not in artifacts:
            raise ValueError("template command log missing")
    if report["platform"]["GOOS"] == "windows":
        if "compose.json" not in artifacts or "templates-compose" not in commands:
            raise ValueError("generated Compose execution missing")
        compose = contracts.load(directory / "compose.json")
        if compose["status"] != "passed" or {p["profile"] for p in compose["profiles"]} != {"tenant", "organization"} or not all(p["ready"] and p["read_write"] for p in compose["profiles"]):
            raise ValueError("both generated Compose profiles required")
    validate_realtime_prepared(report, artifacts)
    release_manifest.validate_client_dependencies(directory)
    evidence = contracts.load(directory / "release-manifest.json")
    release_manifest.validate_evidence(evidence, report, commit, directory)
    if contracts.load(directory / evidence_index.EVIDENCE_FILE) != evidence_index.build_index(report, directory):
        raise ValueError("per-profile evidence index cannot be reproduced from the raw artifacts")
    evidence_index.read_release_e2e(directory)


def compare_release_declarations(windows, linux):
    """Cross-platform agreement on every platform-independent release declaration."""
    for key in (
        "status", "baseline", "product_version", "version_scope", "versions", "event_schemas",
        "requirements", "subtests", "deliveries", "profiles", "closure", "regressions",
        "template_bundle", "template_profiles", "realtime_official_client", "client_dependencies",
        "manifest_sha256", "gates",
    ):
        if windows[key] != linux[key]:
            raise ValueError("release declarations differ across platforms: " + key)
    for key in ("provisioned", "covered_child_binary"):
        if windows["realtime_prepared"][key] != linux["realtime_prepared"][key]:
            raise ValueError("realtime fixture invariants differ across platforms: " + key)


def gate(commit, mapping=None):
    root = ROOT / "artifacts" / commit / "verify"
    reports = {}
    for label in ("windows-amd64", "linux-amd64"):
        directory = root / label
        report = contracts.load(directory / "report.json")
        validate_report(report, commit, directory, mapping=mapping)
        if report["platform"]["GOOS"] + "-" + report["platform"]["GOARCH"] != label:
            raise ValueError("wrong evidence platform")
        reports[label] = report
    if reports["windows-amd64"]["source_sha256"] != reports["linux-amd64"]["source_sha256"]:
        raise ValueError("different source trees")
    evidence = {label: contracts.load(root / label / "release-manifest.json") for label in reports}
    for label, report in reports.items():
        if evidence[label]["commit"] != commit or evidence[label]["source_sha256"] != report["source_sha256"]:
            raise ValueError("release evidence is not bound to the verified source: " + label)
    compare_release_declarations(evidence["windows-amd64"], evidence["linux-amd64"])
    result = {
        "status": "verified",
        "source_commit": commit,
        "source_sha256": reports["windows-amd64"]["source_sha256"],
        "baseline": "v1.3",
        "requirements": evidence["windows-amd64"]["requirements"],
        "total_named_subtests": evidence["windows-amd64"]["subtests"],
        "reports": {label: contracts.digest(root / label / "report.json") for label in reports},
        "profile_evidence": {label: contracts.digest(root / label / evidence_index.EVIDENCE_FILE) for label in reports},
        "release_manifest": {label: contracts.digest(root / label / "release-manifest.json") for label in reports},
    }
    (root / "gate.json").write_bytes((json.dumps(result, indent=2) + "\n").encode("utf-8"))
    print(json.dumps(result, indent=2))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["verify", "gate"])
    parser.add_argument("--project")
    parser.add_argument("--commit")
    parser.add_argument("--race", action="store_true")
    parser.add_argument("--external-broker-fixture", action="store_true")
    args = parser.parse_args()
    mapping = validate_mapping(release_manifest.load_mapping(ROOT))
    if args.action == "gate":
        if not args.commit or not re.fullmatch(r"[0-9a-f]{40}", args.commit):
            parser.error("gate requires full --commit")
        gate(args.commit, mapping=mapping)
        return 0
    if not args.project:
        parser.error("verify requires --project")
    os.environ.update(database_env())
    prepare_pg_clients(args.project)
    verify_kwargs = {
        "mapping": mapping,
        "prepare": prepare_realtime,
        "coverage_steps": realtime_e2e_step,
        "extra_steps": release_steps,
    }
    if args.external_broker_fixture:
        if not os.getenv("PANGOLIN_M3_BROKER_RESTART_DIR"):
            parser.error("external broker fixture requires barrier directory")
        return test_runner.verify(args, **verify_kwargs)
    barrier = ROOT / "artifacts" / "verify-broker-barrier"
    with nats_fixture.broker_restart(args.project, barrier) as directory:
        os.environ["PANGOLIN_M3_BROKER_RESTART_DIR"] = str(directory)
        return test_runner.verify(args, **verify_kwargs)


if __name__ == "__main__":
    raise SystemExit(main())
