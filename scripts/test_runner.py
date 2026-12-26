"""Core Go/Python test validation, atomic coverage merging, and unified verification runner."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import traceback

import contracts
import e2e
import release_manifest
import usecase_evidence
import regression_mutations
import history_regressions
import regression_governance

ROOT = contracts.ROOT
INTEGRATION_PACKAGES = (
    "./tests/integration/flow",
    "./tests/integration/uow",
    "./tests/integration/isolation",
    "./tests/integration/resilience",
    "./tests/integration/cli",
    "./tests/integration/drills",
    "./tests/integration/realtime",
    "./tests/database",
    "./tests/portability",
)


def source_hash():
    paths = contracts.command(["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard"]).splitlines()
    digest = hashlib.sha256()
    for name in sorted(set(paths)):
        path = ROOT / name
        if path.is_file():
            digest.update(name.encode() + b"\0" + path.read_bytes())
    return digest.hexdigest()


def is_usecase_package(package):
    return package == "./tests/usecases" or package.startswith("./tests/usecases/")


def integration_tagged_packages(root=ROOT, exclude=()):
    """Return tracked Go package dirs containing //go:build integration files not in exclude."""
    excluded = set(exclude)
    dirs = set()
    out = subprocess.run(
        ["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard", "--", "*.go"],
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    if out.returncode != 0:
        raise ValueError("integration package discovery failed: " + out.stderr.strip())
    for raw in out.stdout.splitlines():
        rel = raw.strip().replace("\\", "/")
        if not rel or rel.startswith(("artifacts/", ".cache/", "docs/")):
            continue
        path = root / rel
        if not path.is_file():
            continue
        try:
            head = path.read_text(encoding="utf-8", errors="replace")[:512]
        except OSError:
            continue
        if any(
            (line.startswith("//go:build") or line.startswith("// +build")) and "integration" in line
            for line in head.splitlines()
        ):
            parent = rel.rsplit("/", 1)[0] if "/" in rel else ""
            pkg_dir = "./" + parent if parent else "./"
            if pkg_dir not in excluded and not is_usecase_package(pkg_dir):
                dirs.add(pkg_dir)
    return sorted(dirs)


def integration_race_commands(packages, root=ROOT):
    """Run each tagged package from its owning Go module, including nested modules."""
    groups = {}
    for package in packages:
        path = Path(package)
        module = next((p for p in (path, *path.parents) if (root / p / "go.mod").is_file()), Path("."))
        relative = path.relative_to(module).as_posix()
        groups.setdefault(module, []).append("." if relative == "." else "./" + relative)

    flags = ["test", "-p=1", "-count=1", "-json", "-race", "-tags=integration"]
    for module, dirs in sorted(groups.items()):
        if module == Path("."):
            yield "race", ["go", *flags, *dirs]
        else:
            name = "race-" + "-".join(module.parts)
            yield name, ["go", "-C", module.as_posix(), *flags, *dirs]


def validate_usecase_tests(text, *, profile="fast", module="root", commit=None):
    candidate = commit or contracts.revision()
    return usecase_evidence.validate(text, usecase_evidence.catalog(ROOT, module),
        profile=profile, commit=candidate, expected_commit=contracts.revision())["tests"]


def required_usecase_environment(env):
    values = dict(env)
    postgres = values.get("PANGOLIN_TEST_POSTGRES_DSN") or values.get("PANGOLIN_M1_ADMIN_DSN")
    mysql = values.get("PANGOLIN_TEST_MYSQL_DSN")
    required = ("PANGOLIN_REDIS_ADDR", "PANGOLIN_S3_ENDPOINT", "PANGOLIN_S3_BUCKET",
                "PANGOLIN_S3_ACCESS_KEY", "PANGOLIN_S3_SECRET_KEY")
    missing = [key for key in required if not values.get(key)]
    if not postgres: missing.append("PANGOLIN_TEST_POSTGRES_DSN (admin)")
    if not mysql: missing.append("PANGOLIN_TEST_MYSQL_DSN (CREATE DATABASE)")
    if not (values.get("PANGOLIN_NATS_URL") or values.get("PANGOLIN_M1_NATS_URL")): missing.append("PANGOLIN_NATS_URL")
    if missing: raise ValueError("UC-BLOCKED: required release services missing: " + ", ".join(missing))
    values.update(PANGOLIN_UC_REQUIRE_ALL_ENGINES="1", PANGOLIN_TEST_POSTGRES_DSN=postgres,
                  PANGOLIN_TEST_MYSQL_DSN=mysql, PANGOLIN_NATS_URL=values.get("PANGOLIN_NATS_URL") or values["PANGOLIN_M1_NATS_URL"])
    values.setdefault("PANGOLIN_REALTIME_NATS_URL", values["PANGOLIN_NATS_URL"])
    return values


def validate_tests(text, required=()):
    events = [json.loads(line) for line in text.splitlines() if line.startswith("{")]
    if not events or any(e.get("Action") == "fail" or e.get("Action") == "skip" and e.get("Test") for e in events):
        raise ValueError("test failure, skip or missing JSON events")
    passed = {e.get("Package", "") + ":" + e.get("Test", "") for e in events if e.get("Action") == "pass"}
    missing = set(required) - passed
    if missing:
        raise ValueError("missing required cases: " + ", ".join(sorted(missing)))
    return sorted(passed)


def validate_python_output(text, required=()):
    count = re.search(r"Ran ([0-9]+) tests?", text)
    if not count or int(count[1]) == 0 or "skipped=" in text or not re.search(r"\nOK\s*$", text):
        raise ValueError("Python verification suite failed, skipped or did not run")
    missing = [name for name in required if name not in text]
    if missing:
        raise ValueError("required Python acceptance case missing: " + ", ".join(sorted(missing)))


def regression_names(field):
    return list(field.values()) if isinstance(field, dict) else list(field or [])


def required_integration_tests(mapping):
    """Baseline flow plus every mapped and regression integration case."""
    required = [contracts.MODULE + "/tests/integration/flow:TestM1Flow"]
    required.extend((mapping.get("integration_tests") or {}).values())
    required.extend(regression_names(mapping.get("regression_integration_tests", [])))
    return required


def check_module_docs(mapping):
    for name in mapping["module_docs"]:
        path = ROOT / name
        if not path.is_file() or not path.read_text(encoding="utf-8-sig").strip():
            raise ValueError("module documentation missing: " + name)
        prose = re.sub(r"```.*?```", "", path.read_text(encoding="utf-8-sig"), flags=re.DOTALL)
        prose = re.sub(r"`[^`\n]+`", "", prose)
        for link in re.findall(r"\]\(([^)]+)\)", prose):
            target = link.split("#")[0]
            if target and not target.startswith(("http:", "https:", "mailto:")) and not (path.parent / target).exists():
                raise ValueError("broken module documentation link: " + name + " -> " + target)


def merge_profiles(paths, output):
    blocks = {}
    for path in paths:
        with Path(path).open("r", encoding="utf-8") as handle:
            header = handle.readline().strip()
            if header != "mode: atomic":
                raise ValueError("missing atomic suite profile")
            for raw in handle:
                line = raw.strip()
                if not line:
                    continue
                location, statements, count = line.rsplit(" ", 2)
                statements, count = int(statements), int(count)
                if location in blocks and blocks[location][0] != statements:
                    raise ValueError("coverage block metadata drift")
                previous = blocks.get(location, (statements, 0))
                blocks[location] = (statements, max(count, previous[1]))
    with Path(output).open("w", encoding="utf-8") as handle:
        handle.write("mode: atomic\n")
        for k, (s, c) in sorted(blocks.items()):
            handle.write(f"{k} {s} {c}\n")


def validate_commands(commands, race):
    required = {
        "inventory", "build", "vet", "go-module-verify",
        "python-gates", "unit", "unit-redis", "integration", "e2e",
        "template-source", "cli-build", "templates", "cli-coverage",
        "generation-version", "generation",
        "coverage", "quality-gate", "coverage-html",
    }
    if race:
        required.add("race")
    found = {c["name"] for c in commands if c["exit_code"] == 0}
    if not required <= found or any(c["exit_code"] != 0 for c in commands):
        raise ValueError("required engineering gate missing or failed")


def validate_report(report, commit, directory):
    directory = Path(directory)
    if report["commit"] != commit or report["working_tree_dirty"] or report["baseline"] != "v1.3" or report["status"] != "passed":
        raise ValueError("verification requires passed clean same-commit evidence")
    linux = report["platform"]["GOOS"] == "linux"
    validate_commands(report["commands"], linux)
    if linux and report["platform"]["CGO_ENABLED"] != "1":
        raise ValueError("race evidence requires CGO")
    if report["e2e"].get("outbox_attempts") != 2 or report["e2e"].get("inbox_processed") != 1 or not all(
        report["e2e"].get(k) for k in ("producer_consumer_processes", "signed_jwt", "commit_before_2xx", "cross_tenant_rejected", "crash_after_broker_ack")
    ):
        raise ValueError("missing multi-process E2E evidence")
    if not {"unit.out", "integration.out", "usecases-root.out", "e2e.out", "cli.out", "merged.out", "coverage.json", "coverage.html", "go-list.json", "exclusions.json", "dependencies.json", "templates.json"} <= report["artifacts"].keys():
        raise ValueError("required raw evidence missing")
    for name, digest in report["artifacts"].items():
        path = (directory / name).resolve()
        if not path.is_relative_to(directory.resolve()) or not path.is_file() or contracts.digest(path) != digest:
            raise ValueError("evidence hash mismatch: " + name)
    for command in report["commands"]:
        if command["name"] == "e2e":
            continue
        if command.get("log") not in report["artifacts"] or command.get("sha256") != report["artifacts"][command["log"]]:
            raise ValueError("command evidence missing: " + str(command.get("name")))
    uc_records = report.get("usecase_evidence", {})
    for filename, validator in (("history-regressions.json", history_regressions.validate), ("regression-mutations.json", regression_mutations.validate)):
        if filename not in report["artifacts"]:
            raise ValueError("required regression proof missing: " + filename)
        validator(json.loads((directory / filename).read_text(encoding="utf-8")), commit, directory)
    for module in ("root", *usecase_evidence.OPTIONAL):
        name = "usecases-" + module.replace("/", "-")
        commands = [c for c in report["commands"] if c["name"] == name]
        if len(commands) != 1 or module not in uc_records:
            raise ValueError("required UC evidence missing: " + module)
        raw = (directory / commands[0]["log"]).read_text(encoding="utf-8")
        expected = usecase_evidence.validate(raw, usecase_evidence.catalog(ROOT, module),
            profile="release", commit=commit, expected_commit=commit)
        if expected != uc_records[module]: raise ValueError("UC evidence differs from raw log: " + module)
    mapping = release_manifest.load_mapping(ROOT)
    required = set((mapping.get("unit_tests") or {}).values())
    required.update(mapping.get("regression_tests") or [])
    # Rebuild the case list from the hashed Go logs. A stale summary must
    # never substitute for a missing root or nested-module test run.
    actual = set()
    for name in ("unit", "unit-redis"):
        logs = [c["log"] for c in report["commands"] if c["name"] == name]
        if len(logs) != 1:
            raise ValueError("expected one unit log for " + name)
        cases = [case for case in required if
                 case.startswith("github.com/pangolin-framework/pangolin/platform/cache/redis:") == (name == "unit-redis")]
        actual.update(validate_tests((directory / logs[0]).read_text(encoding="utf-8"), cases))
    if actual != set(report["tests"]):
        raise ValueError("unit case evidence differs from raw logs")


def verify(args, mapping, extra_steps=None, coverage_steps=None, prepare=None):
    commit = contracts.revision()
    source = source_hash()
    dirty = not contracts.clean()
    platform = json.loads(contracts.command(["go", "env", "-json", "GOOS", "GOARCH", "GOVERSION", "CGO_ENABLED"]))
    if platform["GOVERSION"] != "go" + contracts.load(ROOT / "deploy/toolchain.json")["go"]:
        raise ValueError("unexpected toolchain")
    label = platform["GOOS"] + "-" + platform["GOARCH"]
    # Dirty development runs are inspectable but cannot become Verified evidence.
    output = ROOT / "artifacts" / ("verify-development-" + source[:12] + "/" + label if dirty else commit + "/verify/" + label)
    output.mkdir(parents=True, exist_ok=True)
    os.environ["PANGOLIN_M4_METRICS_DIR"] = str(output)
    report = {
        "commit": commit,
        "source_sha256": source,
        "working_tree_dirty": dirty,
        "baseline": "v1.3",
        "platform": platform,
        "requested_race": bool(args.race),
        "seed": 20261121,
        "project": args.project,
        "status": "failed",
        "commands": [],
    }
    check_module_docs(mapping)
    regression_governance.check()
    report["inputs"] = {
        name: contracts.digest(ROOT / name)
        for name in (
            "VERSION", "go.mod", "go.sum",
            "deploy/toolchain.json", "deploy/profiles/local.json", "deploy/dependencies.json",
            "tests/fixtures/manifest.json", "tests/contract/api.json",
            release_manifest.MAPPING_REL, release_manifest.MANIFEST_REL, release_manifest.CLIENT_DEPS_REL,
        )
    }

    def execute(argv, name=None, env=None):
        index = len(report["commands"])
        name = name or "e2e-step"
        log = output / f"{index:02d}-{name}.log"
        started = time.monotonic()
        result = subprocess.run(argv, cwd=ROOT, env=env or contracts.go_environment(ROOT), capture_output=True, text=True, encoding="utf-8", errors="replace")
        log.write_text(result.stdout + result.stderr, encoding="utf-8")
        report["commands"].append({"name": name, "argv": argv, "exit_code": result.returncode, "log": log.name, "sha256": contracts.digest(log), "seconds": round(time.monotonic() - started, 3)})
        if result.returncode:
            raise ValueError("gate failed: " + name + "; see " + str(log))
        if name == "python-gates":
            validate_python_output(result.stdout + result.stderr, (mapping.get("python_tests") or {}).values())
        print("PASS", name, flush=True)
        return result.stdout

    def record_composite(name, argv, log_text, seconds):
        index = len(report["commands"])
        log = output / f"{index:02d}-{name}.log"
        log.write_text(log_text, encoding="utf-8")
        report["commands"].append({"name": name, "argv": argv, "exit_code": 0, "log": log.name, "sha256": contracts.digest(log), "seconds": round(seconds, 3)})
        print("PASS", name, flush=True)
        return log

    try:
        execute([sys.executable, "scripts/contracts.py", "check"], "inventory")
        go_dirs = contracts.go_packages()
        build_dirs = contracts.go_build_packages()
        (output / "go-list.json").write_text(contracts.command(["go", "list", "-json", *go_dirs]), encoding="utf-8")
        (output / "exclusions.json").write_bytes((ROOT / "tests/coverage/exclusions.json").read_bytes())
        (output / "dependencies.json").write_bytes((ROOT / "deploy/dependencies.json").read_bytes())
        execute(["go", "build", *build_dirs], "build")
        execute(["go", "vet", *go_dirs], "vet")
        packages = ",".join(
            p for p in contracts.command(["go", "list", *go_dirs]).splitlines()
            if "/internal/testkit/" not in p and "/infrastructure/internal/" not in p and "/tests/usecases/" not in p and not p.endswith("/tests/usecases")
        )
        if prepare:
            report["prepare"] = prepare(report, output, record_composite, packages) or report.get("prepare")
        execute([sys.executable, "-m", "unittest", "discover", "-v", "-s", "tests/verification", "-p", "test_*.py"], "python-gates")
        unit_dirs = [p for p in go_dirs if not is_usecase_package(p)]
        unit_cmd = ["go", "test", "-count=1", "-json"]
        if args.race:
            unit_cmd.append("-race")
        unit_cmd.extend(["-covermode=atomic", "-coverpkg=" + packages, "-coverprofile=" + str(output / "unit.out"), *unit_dirs])
        unit = execute(unit_cmd, "unit")
        # Redis is a separate Go module. Neither the root unit command nor
        # the TestUC_ filter below executes its kernel cache regressions.
        redis_cmd = ["go", "-C", "platform/cache/redis", "test", "-count=1", "-json"]
        if args.race:
            redis_cmd.append("-race")
        redis_cmd.extend(["-run", "^Test(RegressionRedisData|KernelCacheUnitAndModuleReplacement)$", "."])
        redis_unit = execute(redis_cmd, "unit-redis")
        required = [*(mapping.get("unit_tests") or {}).values(), *(mapping.get("regression_tests") or [])]
        report["tests"] = validate_tests(unit + "\n" + redis_unit, required)
        for pkg_dir in INTEGRATION_PACKAGES:
            if not (ROOT / pkg_dir.removeprefix("./")).is_dir():
                raise ValueError("required integration suite directory missing: " + pkg_dir)
        integration_dirs = list(INTEGRATION_PACKAGES)
        integration_cmd = ["go", "test", "-p=1", "-count=1", "-json"]
        if args.race:
            integration_cmd.append("-race")
        integration_cmd.extend(["-tags=integration", "-covermode=atomic", "-coverpkg=" + packages, "-coverprofile=" + str(output / "integration.out"), *integration_dirs])
        integration = execute(integration_cmd, "integration")
        report["integration_tests"] = validate_tests(integration, required_integration_tests(mapping))
        uc_env = required_usecase_environment(contracts.go_environment(ROOT))
        # Provision only this disposable loopback bucket; real endpoints must be pre-provisioned.
        execute(["go", "-C", "platform/blob/s3", "run", "./internal/testkit/fixture"], "usecases-s3-fixture", env=uc_env)
        report["usecase_evidence"] = {}
        for module in ("root", *usecase_evidence.OPTIONAL):
            command = ["go"] + (["-C", module] if module != "root" else [])
            command += ["test", "-p=1", "-count=1", "-json"]
            if args.race: command.append("-race")
            if module == "root":
                command += ["-covermode=atomic", "-coverpkg=" + packages, "-coverprofile=" + str(output / "usecases-root.out")]
            command += (["./tests/usecases/..."] if module == "root" else ["-run", "^TestUC_", "."])
            name = "usecases-" + module.replace("/", "-")
            log = execute(command, name, env=uc_env)
            evidence = usecase_evidence.validate(log, usecase_evidence.catalog(ROOT, module),
                profile="release", commit=commit, expected_commit=contracts.revision())
            report["usecase_evidence"][module] = evidence
            (output / (name + ".json")).write_text(json.dumps(evidence, indent=2) + "\n", encoding="utf-8")
        execute([sys.executable, "scripts/history_regressions.py", "--output", str(output)], "history-regressions", env=uc_env)
        execute([sys.executable, "scripts/regression_mutations.py", "--output", str(output)], "regression-mutations", env=uc_env)
        report["e2e"] = e2e.run(output, args.project, packages, execute)
        report["commands"].append({"name": "e2e", "exit_code": 0})
        profiles = [output / "unit.out", output / "integration.out", output / "usecases-root.out", output / "e2e.out"]
        execute([sys.executable, "scripts/template_bundle.py", "--check"], "template-source")
        cli = output / ("pangolin.exe" if os.name == "nt" else "pangolin")
        execute(["go", "build", "-cover", "-covermode=atomic", "-coverpkg=" + packages, "-o", str(cli), "./cmd/pangolin"], "cli-build")
        covered = output / "cli-cov"
        covered.mkdir(exist_ok=True)
        previous = os.environ.get("GOCOVERDIR")
        os.environ["GOCOVERDIR"] = str(covered)
        try:
            execute([sys.executable, "scripts/templates_verify.py", "templates", "--output", str(output), "--cli", str(cli)], "templates")
        finally:
            if previous is None:
                os.environ.pop("GOCOVERDIR", None)
            else:
                os.environ["GOCOVERDIR"] = previous
        execute(["go", "tool", "covdata", "textfmt", "-i=" + str(covered), "-o=" + str(output / "cli.out")], "cli-coverage")
        profiles.append(output / "cli.out")
        sqlc = os.getenv("PANGOLIN_SQLC", str(ROOT / ".cache/bin" / ("sqlc.exe" if os.name == "nt" else "sqlc")))
        if execute([sqlc, "version"], "generation-version").strip() != "v1.31.1":
            raise ValueError("wrong sqlc version")
        generated = list((ROOT / "examples/bookstore/infrastructure/internal").glob("*/*.go"))
        before = {str(p.relative_to(ROOT)): contracts.digest(p) for p in generated}
        execute([sqlc, "generate"], "generation")
        if before != {str(p.relative_to(ROOT)): contracts.digest(p) for p in generated}:
            raise ValueError("sqlc generated source drift")
        if coverage_steps:
            profiles.extend(coverage_steps(report, output, record_composite, packages))
        merge_profiles(profiles, output / "merged.out")
        counts = execute(["go", "run", "./tools/check", "-coverage", str(output / "merged.out")], "coverage")
        (output / "coverage.json").write_text(json.dumps(json.loads(counts.splitlines()[0]), indent=2) + "\n", encoding="utf-8")
        execute([sys.executable, "scripts/test_quality_gate.py", "--check-static", "--check-coverage", str(output / "coverage.json")], "quality-gate")
        execute(["go", "tool", "cover", "-html=" + str(output / "merged.out"), "-o=" + str(output / "coverage.html")], "coverage-html")
        execute(["go", "mod", "verify"], "go-module-verify")
        if os.name == "nt" or os.getenv("PANGOLIN_TEMPLATES_COMPOSE") == "1" or os.getenv("PANGOLIN_M5_COMPOSE") == "1":
            execute([sys.executable, "scripts/templates_verify.py", "compose", "--output", str(output), "--project", args.project], "templates-compose")
        if args.race:
            # unit, usecases, and integration already ran with -race -covermode=atomic;
            # run only the remaining //go:build integration packages (e.g. persistence/seed,
            # tests/designcorrections) here so zero tests are executed twice.
            extra_race_dirs = integration_tagged_packages(ROOT, exclude=integration_dirs)
            race_dirs = extra_race_dirs or [p for p in contracts.go_packages(tags=True) if not is_usecase_package(p)]
            for name, argv in integration_race_commands(race_dirs):
                validate_tests(execute(argv, name))
        validate_commands(report["commands"], args.race)
        if extra_steps:
            extra_steps(report, output, execute)
        if source_hash() != source or contracts.revision() != commit:
            raise ValueError("source changed during verification")
        report["status"] = "passed"
        report["gate"] = "development-only" if dirty or platform["GOOS"] == "linux" and not args.race else "evidence-ready"
    except (ValueError, OSError, subprocess.SubprocessError) as error:
        report["error"] = str(error)
        (output / "failure.log").write_text(traceback.format_exc(), encoding="utf-8")
    report["artifacts"] = {str(p.relative_to(output)): contracts.digest(p) for p in output.rglob("*") if p.is_file() and p.name != "report.json"}
    (output / "report.json").write_text(json.dumps(report, indent=2) + "\n")
    print(json.dumps({"status": report["status"], "error": report.get("error"), "report": str(output / "report.json")}, indent=2), flush=True)
    return 0 if report["status"] == "passed" else 1
