"""Engineering gate regressions bound in tests/contract/verification.json."""
import copy
import json
from pathlib import Path
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import dependencies
import nats_fixture
import release_manifest
import test_runner
import usecase_evidence
from _regression_proofs import fixture as regression_fixture


class EngineeringGates(unittest.TestCase):
    def test_framework_never_imports_examples(self):
        for area in ("kernel/runtime", "persistence/postgres", "security/authn", "events/nats", "transport/http"):
            with self.subTest(area=area), self.assertRaisesRegex(ValueError, "[Ff]ramework.*example"):
                contracts.check_imports([{"ImportPath": contracts.MODULE + "/" + area, "Imports": [contracts.MODULE + "/examples/bookstore/domain"]}])
        contracts.check_imports([{"ImportPath": contracts.MODULE + "/examples/bookstore/bootstrap", "Imports": [contracts.MODULE + "/kernel/runtime"]}])
        with self.assertRaises(ValueError):
            contracts.check_imports([{"ImportPath": contracts.MODULE + "/examples/bookstore/application", "Imports": [contracts.MODULE + "/examples/bookstore/transport/http"]}])
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            (root / "go.mod").write_text("module " + contracts.MODULE + "\n\ngo 1.27.0\n", encoding="utf-8")
            (root / "kernel/runtime").mkdir(parents=True)
            (root / "examples/bookstore/domain").mkdir(parents=True)
            (root / "examples/bookstore/domain/book.go").write_text("package domain\ntype Book struct{}\n", encoding="utf-8")
            (root / "kernel/runtime/host.go").write_text('package runtime\nimport _ "' + contracts.MODULE + '/examples/bookstore/domain"\n', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "framework imports example"):
                contracts.check_imports(contracts.json_stream(contracts.command(["go", "list", "-json", "./..."], root)))

    # A45/allowed-import, A45/forbidden-import-regression
    def test_A45_real_import_graph_injection(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            (root / "go.mod").write_text("module " + contracts.MODULE + "/fixture\n\ngo 1.27.0\n", encoding="utf-8")
            domain = root / "domain"
            domain.mkdir()
            source = domain / "domain.go"
            for imported, allowed in [("context", True), ("net/http", False), ("context", True)]:
                source.write_text('package domain\nimport _ "' + imported + '"\n', encoding="utf-8")
                packages = contracts.json_stream(contracts.command(["go", "list", "-json", "./..."], root))
                if allowed:
                    contracts.check_imports(packages)
                else:
                    with self.assertRaises(ValueError):
                        contracts.check_imports(packages)
            infrastructure = root / "infrastructure"
            infrastructure.mkdir()
            (infrastructure / "store.go").write_text("package infrastructure\ntype Store struct{}\n", encoding="utf-8")
            application = root / "application"
            application.mkdir()
            (application / "app.go").write_text('package application\nimport _ "' + contracts.MODULE + '/fixture/infrastructure"\n', encoding="utf-8")
            with self.assertRaises(ValueError):
                contracts.check_imports(contracts.json_stream(contracts.command(["go", "list", "-json", "./..."], root)))
            for imported in (contracts.MODULE + "/examples/bookstore/infrastructure", contracts.MODULE + "/events/nats"):
                with self.subTest(imported=imported), self.assertRaises(ValueError):
                    contracts.check_imports([{"ImportPath": contracts.MODULE + "/examples/bookstore/application", "Imports": [imported]}])

    # A69/required-case-fails, A69/required-case-skipped
    def test_A69_failure_skip_and_missing_case(self):
        event = {"Action": "pass", "Package": "pkg", "Test": "TestRequired"}
        self.assertIn("pkg:TestRequired", test_runner.validate_tests(json.dumps(event), ["pkg:TestRequired"]))
        for action in ("fail", "skip"):
            with self.subTest(action=action), self.assertRaises(ValueError):
                test_runner.validate_tests(json.dumps(dict(event, Action=action)))
        for text in ("", json.dumps(event)):
            with self.subTest(text=text), self.assertRaises(ValueError):
                test_runner.validate_tests(text, ["pkg:TestMissing"])
        test_runner.validate_python_output("Ran 6 tests in 0.1s\n\nOK\n")
        for text in ("Ran 0 tests in 0s\n\nOK\n", "Ran 6 tests in 0s\n\nOK (skipped=1)\n", ""):
            with self.subTest(text=text), self.assertRaises(ValueError):
                test_runner.validate_python_output(text)

    def test_review011_requires_every_upgrade_regression(self):
        cases = {
            "modules/approval:TestRegressionMigratedApproval",
            "modules/approval:TestRegressionBasicStore",
            "modules/filemanagement/database:TestRegressionFileUpgrade",
            "platform/jobs/database:TestRegressionCronUpgrade",
            "platform/cache/redis:TestRegressionRedisData",
            "platform/cache/redis:TestKernelCacheUnitAndModuleReplacement",
        }
        required = release_manifest.load_mapping(ROOT)["regression_tests"]
        for case in cases:
            with self.subTest(case=case):
                self.assertIn("github.com/pangolin-framework/pangolin/" + case, required)
        events = [json.dumps({"Action": "pass", "Package": name.split(":")[0],
                             "Test": name.split(":")[1]}) for name in required]
        test_runner.validate_tests("\n".join(events), required)
        for index, name in enumerate(required):
            if name.split("/", 3)[-1] in cases:
                with self.subTest(missing=name), self.assertRaises(ValueError):
                    test_runner.validate_tests("\n".join(events[:index] + events[index + 1:]), required)

    # A69/race-fails, A69/static-analysis-fails, A69/coverage-cannot-mask-failure
    def test_A69_independent_gates(self):
        test_runner.check_module_docs(release_manifest.load_mapping(ROOT))
        with self.assertRaises(ValueError):
            test_runner.check_module_docs({"module_docs": ["missing-module/README.md"]})
        names = [
            "inventory", "build", "vet", "go-module-verify",
            "python-gates", "unit", "unit-redis", "integration", "e2e",
            "template-source", "cli-build", "templates", "cli-coverage",
            "generation-version", "generation",
            "coverage", "quality-gate", "coverage-html", "race",
        ]
        commands = [{"name": name, "exit_code": 0} for name in names]
        test_runner.validate_commands(commands, True)
        for name in names:
            altered = copy.deepcopy(commands)
            next(c for c in altered if c["name"] == name)["exit_code"] = 1
            with self.subTest(name=name), self.assertRaises(ValueError):
                test_runner.validate_commands(altered, True)
        with self.assertRaises(ValueError):
            test_runner.validate_commands(commands[:-1], True)

    # A69/dependency-license-fails
    def test_A69_dependency_license_mutation(self):
        reviewed = contracts.load(ROOT / "deploy/dependencies.json")
        self.assertEqual(len(reviewed["modules"]), dependencies.check()["locked_modules"])
        actual = dependencies.inventory()
        self.assertTrue(all(x["sum"] and x["license_sha256"] for x in actual))
        for key in ("version", "sum", "license_sha256", "license"):
            altered = copy.deepcopy(reviewed)
            altered["modules"][0][key] = "unreviewed"
            with self.subTest(key=key), self.assertRaises(ValueError):
                dependencies.validate(altered, actual)

    # A71/new-increment, A71/previous-increment-regression
    def test_A71_coverage_union_metadata_and_previous_case(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            a = root / "a.out"
            b = root / "b.out"
            merged = root / "merged.out"
            a.write_text("mode: atomic\nx/a.go:1.1,2.1 2 1\nx/a.go:3.1,4.1 8 0\n", encoding="utf-8")
            b.write_text("mode: atomic\nx/a.go:1.1,2.1 2 2\nx/a.go:3.1,4.1 8 1\n", encoding="utf-8")
            test_runner.merge_profiles([a, b], merged)
            self.assertEqual(len(merged.read_text(encoding="utf-8").splitlines()), 3)
            b.write_text("mode: atomic\nx/a.go:1.1,2.1 3 1\n", encoding="utf-8")
            with self.assertRaises(ValueError):
                test_runner.merge_profiles([a, b], merged)
            b.write_text("", encoding="utf-8")
            with self.assertRaises(ValueError):
                test_runner.merge_profiles([a, b], merged)
        previous = {"Action": "pass", "Package": "old", "Test": "TestPrevious"}
        new = {"Action": "pass", "Package": "new", "Test": "TestNew"}
        test_runner.validate_tests(json.dumps(previous) + "\n" + json.dumps(new), ["old:TestPrevious", "new:TestNew"])
        with self.assertRaises(ValueError):
            test_runner.validate_tests(json.dumps(new), ["old:TestPrevious", "new:TestNew"])

    # A71/same-commit-evidence
    def test_A71_same_commit_and_artifact_integrity(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            self.assertTrue(root.resolve().is_relative_to((ROOT / ".cache").resolve()))
            names = [
                "unit.out", "integration.out", "usecases-root.out", "e2e.out", "cli.out", "merged.out",
                "coverage.json", "coverage.html", "go-list.json", "exclusions.json",
                "dependencies.json", "templates.json", "command.log",
            ]
            for name in names:
                (root / name).write_text("fixture evidence\n", encoding="utf-8")
            artifacts = {name: contracts.digest(root / name) for name in names}
            cmd_names = (
                "inventory", "build", "vet", "go-module-verify",
                "python-gates", "unit", "unit-redis", "integration", "e2e",
                "template-source", "cli-build", "templates", "cli-coverage",
                "generation-version", "generation",
                "coverage", "quality-gate", "coverage-html", "race",
            )
            commands = [{"name": name, "exit_code": 0, "log": "command.log", "sha256": artifacts["command.log"]} for name in cmd_names]
            e2e = {k: True for k in ("producer_consumer_processes", "signed_jwt", "commit_before_2xx", "cross_tenant_rejected", "crash_after_broker_ack")}
            e2e.update(outbox_attempts=2, inbox_processed=1)
            report = {
                "commit": "a" * 40,
                "baseline": "v1.3",
                "working_tree_dirty": False,
                "status": "passed",
                "platform": {"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "1"},
                "commands": commands,
                "e2e": e2e,
                "artifacts": artifacts,
                "tests": [*release_manifest.load_mapping(ROOT)["unit_tests"].values(),
                          *release_manifest.load_mapping(ROOT)["regression_tests"]],
            }
            for name in ("unit", "unit-redis"):
                filename = name + ".log"
                events = []
                for case in report["tests"]:
                    pkg, test = case.split(":", 1)
                    if pkg.endswith("/platform/cache/redis") == (name == "unit-redis"):
                        events.append(json.dumps({"Action": "pass", "Package": pkg, "Test": test}))
                (root / filename).write_text("\n".join(events), encoding="utf-8")
                artifacts[filename] = contracts.digest(root / filename)
                next(c for c in commands if c["name"] == name).update(log=filename, sha256=artifacts[filename])
            report["usecase_evidence"] = {}
            for module in ("root", *usecase_evidence.OPTIONAL):
                expected = usecase_evidence.catalog(ROOT, module)
                paths = {(key.split(":",1)[0], path) for key, contract in expected.items() for path in contract["paths"]}
                tests = set()
                for pkg, path in paths:
                    parts = path.split("/")
                    tests.update((pkg,"/".join(parts[:i])) for i in range(1,len(parts)+1))
                events = [{"Action":"run","Package":pkg,"Test":path} for pkg,path in sorted(tests)]
                events += [{"Action":"pass","Package":pkg,"Test":path} for pkg,path in sorted(tests,reverse=True)]
                events += [{"Action":"pass","Package":pkg} for pkg in sorted({p for p,_ in tests})]
                log = "\n".join(json.dumps(event) for event in events)
                filename = "usecases-" + module.replace("/","-") + ".log"
                (root/filename).write_text(log,encoding="utf-8")
                artifacts[filename] = contracts.digest(root/filename)
                commands.append({"name":"usecases-"+module.replace("/","-"),"exit_code":0,"log":filename,"sha256":artifacts[filename]})
                report["usecase_evidence"][module] = usecase_evidence.validate(log,expected,profile="release",commit="a"*40,expected_commit="a"*40)
            artifacts.update(regression_fixture(root)[0])
            test_runner.validate_report(report, "a" * 40, root)
            changes = {
                "wrong-commit": lambda r: r.update(commit="b" * 40),
                "missing-uc-records": lambda r: r.update(usecase_evidence={}),
                "missing-regression-proof": lambda r: r["artifacts"].pop("regression-mutations.json"),
                "dirty": lambda r: r.update(working_tree_dirty=True),
                "status-failed": lambda r: r.update(status="failed"),
                "wrong-baseline": lambda r: r.update(baseline="wrong"),
                "missing-redis-command": lambda r: r["commands"].remove(next(c for c in r["commands"] if c["name"] == "unit-redis")),
                "stale-redis-summary": lambda r: next(c for c in r["commands"] if c["name"] == "unit-redis").update(log="unit.log", sha256=artifacts["unit.log"]),
                "empty-tests": lambda r: r.update(tests=[]),
                "no-artifacts": lambda r: r.update(artifacts={}),
                "missing-cgo-on-linux": lambda r: r["platform"].update(CGO_ENABLED="0"),
                "missing-race-command": lambda r: r["commands"].pop(),
                "missing-build": lambda r: r["commands"].pop(1),
                "failed-command": lambda r: r["commands"][0].update(exit_code=1),
                "log-tamper": lambda r: r["artifacts"].update({"command.log": "0" * 64}),
                "command-hash-tamper": lambda r: r["commands"][0].update(sha256="0" * 64),
                "path-traversal": lambda r: r["artifacts"].update({"../command.log": artifacts["command.log"]}),
            }
            for name, change in changes.items():
                with self.subTest(name=name):
                    edited = copy.deepcopy(report)
                    change(edited)
                    with self.assertRaises(ValueError):
                        test_runner.validate_report(edited, "a" * 40, root)
            (root / "unit.out").write_text("tampered", encoding="utf-8")
            with self.assertRaises(ValueError):
                test_runner.validate_report(report, "a" * 40, root)

    # A27/no-savepoint-api, A27/no-suppress-api, A32/no-public-commit-handle
    def test_A27_no_public_transaction_control(self):
        surface = contracts.command(["go", "doc", "-all", "./persistence/uow"])
        self.assertNotRegex(surface, r"func\s+(?:\([^)]*\)\s*)?(?:Savepoint|Suppress)\b")
        contract = (ROOT / "persistence/uow/contracts.go").read_text(encoding="utf-8-sig")
        scope = contract.split("type Scope interface {", 1)[1].split("}", 1)[0]
        self.assertNotRegex(scope, r"\b(?:Commit|Rollback|Close|Complete|Savepoint|Suppress)\s*\(")

    # A82/tenant-only-build, A82/no-core-organization-import, A82/single-optional-module, A82/replacement-assembly
    def test_A82_real_import_graph(self):
        packages = contracts.json_stream(contracts.command(["go", "list", "-json", "./..."]))
        contracts.check_imports(packages)
        deps = contracts.command(["go", "list", "-deps", "./internal/testkit/assemblies/tenant", "./examples/bookstore/cmd/api"])
        self.assertNotIn(contracts.MODULE + "/modules/organization", deps)
        contracts.command(["go", "build", "./internal/testkit/assemblies/tenant", "./internal/testkit/assemblies/organization", "./internal/testkit/assemblies/replacement"])
        for area in ("kernel/runtime", "persistence/uow", "security/scope", "events/distributed"):
            with self.subTest(area=area), self.assertRaises(ValueError):
                contracts.check_imports([{"ImportPath": contracts.MODULE + "/" + area, "Imports": [contracts.MODULE + "/modules/organization"]}])

    def test_nats_fixture_namespace_guard(self):
        for project in ("pangolin-docs", "pangolin-m3-dev"):
            with self.subTest(project=project), self.assertRaises(ValueError):
                with nats_fixture.broker_restart(project, ROOT / "artifacts" / "must-not-run"):
                    pass


if __name__ == "__main__":
    unittest.main()
