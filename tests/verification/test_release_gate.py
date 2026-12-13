"""Unified release gate regressions: fail-closed manifest, drills, coverage, and immutability.

Bound release acceptance cases in tests/contract/verification.json (A70/*, A95/*) live here.
"""
import copy
import json
from pathlib import Path
import sys
import tempfile
from tempfile import TemporaryDirectory
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import client_dependencies
import contracts
import evidence_index
import release_manifest
import test_runner
import verify

COMMIT = "a" * 40
SOURCE = "b" * 64
MODULE = contracts.MODULE


def drill_fixture(commit=COMMIT, source=SOURCE, platform="windows-amd64", project="pangolin-verify-test", dirty=False):
    """A complete drill report matching scripts/release_drills.py's emitted shape."""
    data = {
        "interface": "python scripts/release_drills.py --output <dir> --project <project>",
        "baseline": "v1.3",
        "product_version": release_manifest.PRODUCT_VERSION,
        "commit": commit,
        "source_sha256": source,
        "working_tree_dirty": dirty,
        "evidence_class": "development-only" if dirty else "evidence-ready",
        "platform": platform,
        "platform_details": {"GOOS": platform.split("-")[0], "GOARCH": "amd64", "GOVERSION": "go1.27.4", "CGO_ENABLED": "1"},
        "compose": {"project": project.removesuffix("-drills"), "files": ["deploy/compose/ci.yaml"]},
        "project": project,
        "status": "passed",
        "error": None,
        "commands": [{"argv": ["go", "version"], "exit_code": 0, "log": "report-00.log", "sha256": ""}],
        "artifacts": {},
        "drills": {
            "clean-rebuild": {
                "status": "passed",
                "commands": [],
                "checks": {"clean_source": True, "clean_database": True, "clean_build": True, "tests_passed": True},
                "exported_files": 100,
                "database": "drill_rebuild_x",
            },
            "forward-upgrade": {
                "status": "passed",
                "commands": [],
                "checks": {"seeded_tenant_rows": 2, "owner_preserved": True, "force_rls": True, "permissive_policy_left": False},
                "database": "drill_upgrade_x",
                "upgrade_seconds": 3.2,
            },
            "backup-restore": {
                "status": "passed",
                "commands": [],
                "checks": {"restore_verified": True, "row_counts_match": True, "checksums_match": True, "independent_connection": True},
                "database": "drill_backup_x",
                "restore_database": "drill_restore_x",
                "pg": {"mode": "host", "dump_exit": 0, "restore_exit": 0, "dump_sha256": "0" * 64},
                "rpo": {"rows_missing": 0, "window_seconds": 1.5},
                "rto": {"total_seconds": 9.0},
            },
            "load-baseline": {
                "status": "passed",
                "commands": [],
                "checks": {
                    "hardware": "test-host",
                    "go_version": "go1.27.4",
                    "database": "PostgreSQL 18.7",
                    "broker": "NATS 2.15.3",
                    "pool_size": 8,
                    "load_count": 12,
                    "concurrency": 16,
                    "p95_ms": 30.1,
                    "p99_ms": 30.1,
                    "methodology": "fixed 12-write load with wall-clock sampling",
                    "samples": [11.1, 12.0, 12.5, 13.0, 14.2, 15.0, 16.3, 17.0, 18.4, 20.0, 22.5, 30.1],
                },
                "database": "drill_load_x",
                "duration_seconds": 31.25,
                "ops_per_second": 16.0,
            },
            "security-review": {
                "status": "passed",
                "commands": [],
                "checks": {
                    "categories": list(release_manifest.THREAT_CATEGORIES),
                    "unresolved_high_risk": 0,
                    "controls": [
                        {
                            "category": category,
                            "attack_surface": "surface",
                            "abuse_path": "path",
                            "control": "control",
                            "test": "package:TestX",
                            "residual_risk": "accepted",
                        }
                        for category in release_manifest.THREAT_CATEGORIES
                    ],
                },
                "executable_tests": ["github.com/pangolin-framework/pangolin/security/authn:TestX"],
                "review_document": "docs/security/release-review.md",
                "database": "drill_security_x",
            },
        },
    }
    for entry in data["drills"].values():
        entry["commands"].append({"argv": ["pg_dump", "--version"], "exit_code": 0, "log": "cmd-00.log", "sha256": ""})
    return data


def write_drills(directory, data):
    directory = Path(directory)
    directory.mkdir(parents=True, exist_ok=True)
    logs = [data["commands"][0]["log"]]
    for entry in data["drills"].values():
        logs.extend(command["log"] for command in entry["commands"])
    for name in logs:
        (directory / name).write_text("drill command output\n", encoding="utf-8")
    data["commands"][0]["sha256"] = contracts.digest(directory / data["commands"][0]["log"])
    for entry in data["drills"].values():
        for command in entry["commands"]:
            command["sha256"] = contracts.digest(directory / command["log"])
    for name in ("clean-rebuild.json", "upgrade-drill.json", "backup-restore.json", "load-baseline.json", "security-drill.json"):
        (directory / name).write_text(json.dumps({"fixture": True}, indent=2) + "\n", encoding="utf-8")
    data["artifacts"] = {
        name: contracts.digest(directory / name)
        for name in ("clean-rebuild.json", "upgrade-drill.json", "backup-restore.json", "load-baseline.json", "security-drill.json")
    }
    (directory / "release-drills.json").write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    return directory


class ReleaseGates(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.manifest = release_manifest.load_manifest()
        cls.groups = contracts.load(ROOT / "tests/contract/subtests.json")["groups"]
        cls.mapping = release_manifest.load_mapping()

    # A70/missing-release-item
    def test_A70_missing_release_item(self):
        mutations = {
            "asset": lambda m: m["assets"].remove("docs/release-notes/0.1.0.md"),
            "delivery": lambda m: m["deliveries"].pop("REL-003"),
            "drill": lambda m: m["drills"].remove("backup-restore"),
            "profile": lambda m: m["profiles"].pop(),
            "schema": lambda m: m["event_schemas"]["entries"].pop(),
            "gate": lambda m: m["gates"].remove("linux-amd64"),
        }
        for name, mutate in mutations.items():
            with self.subTest(item=name):
                manifest = copy.deepcopy(self.manifest)
                mutate(manifest)
                with self.assertRaises(ValueError):
                    release_manifest.check_manifest(manifest)
        missing = [path for path in self.manifest["assets"] if not (ROOT / path).is_file()]
        if missing:
            with self.assertRaises(ValueError) as caught:
                release_manifest.check_assets(self.manifest)
            for path in missing:
                self.assertIn(path, str(caught.exception))

    # A70/unknown-requirement
    def test_A70_unknown_requirement(self):
        manifest = copy.deepcopy(self.manifest)
        manifest["deliveries"]["REL-096"] = manifest["deliveries"].pop("REL-003")
        with self.assertRaisesRegex(ValueError, "unknown requirement"):
            release_manifest.check_manifest(manifest)
        mapping = copy.deepcopy(self.mapping)
        mapping["python_tests"]["A99/phantom"] = "test_release_gate.ReleaseGates.test_phantom"
        with self.assertRaisesRegex(ValueError, "unknown subtest"):
            release_manifest.check_closure(mapping, self.groups)
        mapping2 = copy.deepcopy(self.mapping)
        mapping2["drills"]["A72/clean-rebuild-x"] = "clean-rebuild"
        with self.assertRaises(ValueError):
            verify.validate_mapping(mapping2)

    # A70/duplicate-delivery
    def test_A70_duplicate_delivery(self):
        manifest = copy.deepcopy(self.manifest)
        manifest["deliveries"]["REL-004"]["case"] = "A70"
        with self.assertRaisesRegex(ValueError, "duplicate delivery"):
            release_manifest.check_manifest(manifest)
        mapping = copy.deepcopy(self.mapping)
        stolen = next(iter(mapping["python_tests"]))
        mapping["unit_tests"][stolen] = MODULE + "/kernel/module:TestStolen"
        with self.assertRaisesRegex(ValueError, "duplicate subtest"):
            release_manifest.check_closure(mapping, self.groups)

    # A70/template-runtime-version
    def test_A70_template_runtime_version(self):
        expected = release_manifest.PRODUCT_VERSION
        versions = release_manifest.check_versions(self.manifest, ROOT)
        self.assertEqual(versions, {"runtime": expected, "cli": expected, "template": expected, "template_runtime_require": "v" + expected})
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            for name in ("VERSION", "internal/scaffold/cli.go", "examples/bookstore/bootstrap/run.go", "tests/fixtures/modules.json", "docs/site/package.json", "docs/site/package-lock.json"):
                target = root / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes((ROOT / name).read_bytes())
            template = root / "internal/scaffold/assets/common/go.mod.tmpl"
            template.parent.mkdir(parents=True, exist_ok=True)
            template.write_bytes((ROOT / "internal/scaffold/assets/common/go.mod.tmpl").read_bytes())
            originals = {name: (root / name).read_bytes() for name in ("VERSION", "internal/scaffold/cli.go")}
            originals["template"] = template.read_bytes()
            release_manifest.check_versions(self.manifest, root)

            def drift_template():
                text = template.read_text(encoding="utf-8-sig")
                template.write_text(text.replace("require github.com/pangolin-framework/pangolin v" + expected, "require github.com/pangolin-framework/pangolin v9.9.9", 1), encoding="utf-8")

            for name, mutate in {
                "template": drift_template,
                "runtime": lambda: (root / "VERSION").write_text("9.9.9", encoding="utf-8"),
                "cli": lambda: (root / "internal/scaffold/cli.go").write_text((root / "internal/scaffold/cli.go").read_text(encoding="utf-8-sig").replace('"' + expected + '"', '"9.9.9"', 1), encoding="utf-8"),
            }.items():
                with self.subTest(drift=name):
                    mutate()
                    with self.assertRaises(ValueError):
                        release_manifest.check_versions(self.manifest, root)
                    (root / "VERSION").write_bytes(originals["VERSION"])
                    (root / "internal/scaffold/cli.go").write_bytes(originals["internal/scaffold/cli.go"])
                    template.write_bytes(originals["template"])
        for entry in self.manifest["event_schemas"]["entries"]:
            self.assertNotEqual(str(entry["schema_version"]), self.manifest["product_version"])
            self.assertGreaterEqual(int(entry["schema_version"]), 1)

    # A95/organization-contract-fails
    def test_A95_organization_contract_fails(self):
        report = {
            "tests": sorted(set(self.mapping["unit_tests"].values()) | set(self.mapping.get("regression_tests") or [])),
            "integration_tests": sorted(set(self.mapping["integration_tests"].values()) | set(self.mapping.get("regression_integration_tests") or [])),
        }
        release_manifest.check_report_closure(report, self.mapping, self.groups)
        organization = sorted(name for name in report["integration_tests"] if "/tests/integration/isolation:" in name)[:1]
        self.assertTrue(organization)
        broken = copy.deepcopy(report)
        broken["integration_tests"] = [name for name in broken["integration_tests"] if name != organization[0]]
        with self.assertRaisesRegex(ValueError, "missing required case"):
            release_manifest.check_report_closure(broken, self.mapping, self.groups)

    # A95/applicable-case-skipped
    def test_A95_applicable_case_skipped(self):
        log = "test_example (test_release_gate.ReleaseGates.test_example) ... ok\n\nRan 1 test in 0.001s\n\nOK (skipped=1)\n"
        with self.assertRaisesRegex(ValueError, "skip"):
            test_runner.validate_python_output(log)
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            data = drill_fixture()
            write_drills(directory, data)
            release_manifest.validate_drills(data, directory, COMMIT, SOURCE, "windows-amd64", host_run=False)
            data["drills"]["backup-restore"]["status"] = "skipped"
            with self.assertRaisesRegex(ValueError, "skip|failed"):
                release_manifest.validate_drills(data, directory, COMMIT, SOURCE, "windows-amd64", host_run=False)
        mapping = copy.deepcopy(self.mapping)
        mapping["python_tests"].pop(next(iter(mapping["python_tests"])))
        with self.assertRaisesRegex(ValueError, "missing subtest"):
            release_manifest.check_closure(mapping, self.groups)

    # A95/critical-package-below-threshold
    def test_A95_critical_package_below_threshold(self):
        critical = {prefix: MODULE + "/" + prefix + "/fixture" for prefix in self.manifest["critical_packages"]}
        base = {package: {"covered_statements": 90, "total_statements": 100} for package in critical.values()}
        passing = {"overall": {"covered_statements": 1170, "total_statements": 1300}, "packages": dict(base)}
        release_manifest.release_coverage(passing, self.manifest["critical_packages"])
        below = copy.deepcopy(passing)
        below["packages"][MODULE + "/modules/organization/management"] = {"covered_statements": 89, "total_statements": 100}
        below["overall"] = {"covered_statements": 1260, "total_statements": 1400}
        with self.assertRaisesRegex(ValueError, "below 90"):
            release_manifest.release_coverage(below, self.manifest["critical_packages"])
        exact = copy.deepcopy(passing)
        exact["packages"][MODULE + "/modules/organization/management"] = {"covered_statements": 90, "total_statements": 100}
        exact["overall"] = {"covered_statements": 1260, "total_statements": 1400}
        release_manifest.release_coverage(exact, self.manifest["critical_packages"])
        absent = copy.deepcopy(passing)
        with self.assertRaisesRegex(ValueError, "missing critical"):
            release_manifest.release_coverage(absent, ["kernel", "persistence/noop"])
        aggregate = copy.deepcopy(passing)
        aggregate["packages"][MODULE + "/modules/organization/management"] = {"covered_statements": 0, "total_statements": 50}
        aggregate["overall"] = {"covered_statements": 99, "total_statements": 100}
        with self.assertRaisesRegex(ValueError, "below 90"):
            release_manifest.release_coverage(aggregate, self.manifest["critical_packages"])
        for name, mutate in {
            "float-counts": lambda c: c["packages"][MODULE + "/kernel/fixture"].update(covered_statements=90.5),
            "negative-counts": lambda c: c["packages"][MODULE + "/kernel/fixture"].update(total_statements=-100),
            "covered-exceeds-total": lambda c: c["packages"][MODULE + "/kernel/fixture"].update(covered_statements=101),
            "overall-not-integer": lambda c: c["overall"].update(covered_statements="990"),
        }.items():
            with self.subTest(counts=name):
                mutated = copy.deepcopy(passing)
                mutate(mutated)
                with self.assertRaises(ValueError):
                    release_manifest.release_coverage(mutated, self.manifest["critical_packages"])

    # A95/tenant-only-build-independent
    def test_A95_tenant_only_build_independent(self):
        deps = contracts.command(["go", "list", "-deps", "./internal/testkit/assemblies/tenant"]).splitlines()
        release_manifest.check_tenant_only(deps)
        with self.assertRaisesRegex(ValueError, "organization"):
            release_manifest.check_tenant_only(deps + [MODULE + "/modules/organization/store"])

    def test_unified_manifest_mapping_and_closure(self):
        verify.validate_mapping(self.mapping)
        test_runner.check_module_docs(self.mapping)
        closure = release_manifest.check_closure(self.mapping, self.groups)
        self.assertEqual(closure["mapped"], 593)
        summary = release_manifest.check_manifest(self.manifest, ROOT)
        self.assertEqual(summary["requirements"], 104)
        self.assertEqual(summary["subtests"], 593)
        self.assertIn("events/nats", summary["critical_packages"])
        self.assertIn("modules/realtime", summary["critical_packages"])
        self.assertIn("deploy/release/client-dependencies.json", self.manifest["assets"])
        self.assertIn("deploy/compose/ci.yaml", self.manifest["assets"])
        self.assertIn("deploy/docker/Dockerfile.ci-runner", self.manifest["assets"])
        rows = {row["profile"]: row for row in summary["profiles"]}
        self.assertEqual((rows["tenant-only"]["required"], rows["tenant-only"]["not_applicable"]), (512, 81))
        self.assertEqual((rows["organization-enabled"]["required"], rows["organization-enabled"]["not_applicable"]), (593, 0))
        self.assertEqual((rows["replacement-contract"]["required"], rows["replacement-contract"]["not_applicable"]), (593, 0))
        profile = contracts.load(ROOT / "tests/contract/profiles/tenant-only.json")
        plan = {entry["id"]: entry for entry in profile["subtests"]}
        org_owned = {"A98/enterprise-child-negative", "A98/multi-membership", "A99/disabled-scope"}
        for ident in org_owned:
            with self.subTest(subtest=ident):
                self.assertEqual(plan[ident]["applicability"], "not-applicable")
                self.assertEqual(plan[ident]["status"], "not-applicable")
                self.assertTrue(plan[ident]["reason"].strip().startswith("§13.4:"))
        for ident in (
            "A98/tenant-collision", "A98/unsubscribe", "A98/user-devices", "A98/scope-collision",
            "A99/invalid-credential", "A99/membership-revocation", "A99/permission-deny", "A96/token-binding",
        ):
            with self.subTest(subtest=ident):
                self.assertEqual(plan[ident]["applicability"], "required")

    def test_manifest_and_mapping_negatives(self):
        manifest_negatives = {
            "unknown-key": lambda m: m.update(extra="x"),
            "missing-key": lambda m: m.pop("version_bindings"),
            "requirements-drift": lambda m: m.update(requirements=95),
            "subtests-drift": lambda m: m.update(subtests=532),
            "version-scope-drift": lambda m: m.update(version_scope="v99.99.99"),
            "critical-drift": lambda m: m.update(critical_packages=["events/nats"]),
            "drill-drift": lambda m: m.update(drills=["clean-rebuild"]),
            "asset-missing": lambda m: m.update(assets=["deploy/release/manifest.json"]),
            "profile-source-drift": lambda m: m["profiles"][0].update(applicability_source="tests/contract/profiles/replacement.json"),
        }
        for name, mutate in manifest_negatives.items():
            with self.subTest(manifest_negative=name):
                edited = copy.deepcopy(self.manifest)
                mutate(edited)
                with self.assertRaises(ValueError):
                    release_manifest.check_manifest(edited, ROOT)
        mapping_negatives = {
            "pending-nonempty": lambda m: m.update(pending=[{"id": next(iter(m["unit_tests"]))}]),
            "incomplete": lambda m: m["unit_tests"].pop(next(iter(m["unit_tests"]))),
            "unknown-subtest": lambda m: m["unit_tests"].update({"A96/not-a-subtest": MODULE + "/modules/realtime:TestX/x"}),
            "empty-identity": lambda m: m["unit_tests"].update({next(iter(m["unit_tests"])): ""}),
            "go-identity-shape": lambda m: m["unit_tests"].update({next(iter(m["unit_tests"])): "some:Plain"}),
            "unsupported-template": lambda m: m["template_tests"].update({next(iter(m["template_tests"])): "compile-only"}),
            "gate-contract": lambda m: m["gate_checks"].update({"A104/cumulative-gates": "self-attested"}),
            "wrong-baseline": lambda m: m.update(baseline="v0"),
            "blank-regression-integration": lambda m: m.update(regression_integration_tests={"db/blank": ""}),
        }
        for name, mutate in mapping_negatives.items():
            with self.subTest(mapping_negative=name):
                edited = copy.deepcopy(self.mapping)
                mutate(edited)
                with self.assertRaises(ValueError):
                    verify.validate_mapping(edited)

    def test_drill_report_provenance_and_evidence(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            data = drill_fixture()
            write_drills(directory, data)
            summary = release_manifest.validate_drills(data, directory, COMMIT, SOURCE, "windows-amd64", host_run=False)
            self.assertEqual({entry["name"] for entry in summary["entries"]}, set(release_manifest.DRILLS))
            for name, mutate in {
                "wrong-commit": lambda d: d.update(commit="c" * 40),
                "wrong-source": lambda d: d.update(source_sha256="d" * 64),
                "wrong-baseline": lambda d: d.update(baseline="v0"),
                "wrong-product-version": lambda d: d.update(product_version="99.99.99"),
                "dirty-drills-for-clean-verify": lambda d: d.update(working_tree_dirty=True, evidence_class="development-only"),
                "wrong-evidence-class": lambda d: d.update(evidence_class="development-only"),
                "inline-platform-mismatch": lambda d: d.update(platform="linux-amd64", platform_details={"GOOS": "linux", "GOARCH": "amd64"}),
                "unknown-platform": lambda d: d.update(platform="windows-arm64"),
                "platform-details-mismatch": lambda d: d["platform_details"].update(GOARCH="arm64"),
                "top-command-failed": lambda d: d["commands"][0].update(exit_code=1),
                "artifact-hash-tamper": lambda d: d["artifacts"].update({"load-baseline.json": "0" * 64}),
                "status-failed": lambda d: d["drills"]["load-baseline"].update(status="failed"),
                "command-failed": lambda d: d["drills"]["clean-rebuild"]["commands"][0].update(exit_code=1),
                "log-tampered": lambda d: d["drills"]["clean-rebuild"]["commands"][0].update(sha256="0" * 64),
                "no-commands": lambda d: d["drills"]["backup-restore"].update(commands=[]),
                "no-checks": lambda d: d["drills"]["clean-rebuild"].update(checks={}),
                "upgrade-rls-missing": lambda d: d["drills"]["forward-upgrade"]["checks"].update(force_rls=False),
                "permissive-policy": lambda d: d["drills"]["forward-upgrade"]["checks"].update(permissive_policy_left=True),
                "owner-lost": lambda d: d["drills"]["forward-upgrade"]["checks"].update(owner_preserved=False),
                "restore-unverified": lambda d: d["drills"]["backup-restore"]["checks"].update(restore_verified=False),
                "no-samples": lambda d: d["drills"]["load-baseline"]["checks"].update(samples=[]),
                "sample-count-mismatch": lambda d: d["drills"]["load-baseline"]["checks"].update(load_count=500),
                "plausible-invented-p95": lambda d: d["drills"]["load-baseline"]["checks"].update(p95_ms=22.5),
                "invented-p95": lambda d: d["drills"]["load-baseline"]["checks"].update(p95_ms=0),
                "nan-p95": lambda d: d["drills"]["load-baseline"]["checks"].update(p95_ms=float("nan")),
                "nan-sample": lambda d: d["drills"]["load-baseline"]["checks"]["samples"].__setitem__(0, float("nan")),
                "percentile-contradiction": lambda d: d["drills"]["load-baseline"]["checks"].update(p95_ms=99.0),
                "percentile-outside-samples": lambda d: d["drills"]["load-baseline"]["checks"].update(p99_ms=500.0),
                "artifact-path-escape": lambda d: d["artifacts"].update({"../escape.log": "0" * 64}),
                "missing-category": lambda d: d["drills"]["security-review"]["checks"]["categories"].pop(),
                "unresolved-high-risk": lambda d: d["drills"]["security-review"]["checks"].update(unresolved_high_risk=1),
                "no-controls": lambda d: d["drills"]["security-review"]["checks"].update(controls=[]),
                "missing-drill": lambda d: d["drills"].pop("clean-rebuild"),
            }.items():
                with self.subTest(name=name):
                    broken = copy.deepcopy(data)
                    mutate(broken)
                    with self.assertRaises(ValueError):
                        release_manifest.validate_drills(broken, directory, COMMIT, SOURCE, "windows-amd64", host_run=False)
            host = copy.deepcopy(data)
            release_manifest.validate_drills(host, directory, COMMIT, SOURCE, "linux-amd64", host_run=True)
            development = drill_fixture(platform="linux-amd64", dirty=True)
            write_drills(Path(directory) / "development", development)
            release_manifest.validate_drills(development, Path(directory) / "development", COMMIT, SOURCE, "linux-amd64", host_run=False, dirty=True)


class CoverageThresholdTestCase(unittest.TestCase):
    def _coverage(self, overall, nats):
        return {
            "overall": overall,
            "packages": {
                MODULE + "/events/nats": nats,
                MODULE + "/modules/realtime/signalr": {"total_statements": 100, "covered_statements": 99},
            },
        }

    def test_ninety_percent_and_each_critical_package_is_enforced(self):
        coverage = self._coverage({"total_statements": 1000, "covered_statements": 900}, {"total_statements": 100, "covered_statements": 90})
        result = release_manifest.release_coverage(coverage, ["events/nats", "modules/realtime"])
        self.assertEqual(result["overall"]["total_statements"], 1000)
        self.assertEqual([entry["package"] for entry in result["critical"]], [MODULE + "/events/nats", MODULE + "/modules/realtime/signalr"])

    def test_below_ninety_percent_fails_closed(self):
        base = self._coverage({"total_statements": 1000, "covered_statements": 899}, {"total_statements": 100, "covered_statements": 90})
        with self.assertRaises(ValueError):
            release_manifest.release_coverage(base, ["events/nats"])
        low_critical = self._coverage({"total_statements": 1000, "covered_statements": 900}, {"total_statements": 100, "covered_statements": 89})
        with self.assertRaises(ValueError):
            release_manifest.release_coverage(low_critical, ["events/nats", "modules/realtime"])
        with self.assertRaises(ValueError):
            release_manifest.release_coverage(
                self._coverage({"total_statements": 1000, "covered_statements": 1001}, {"total_statements": 100, "covered_statements": 90}),
                ["events/nats"],
            )
        foreign = self._coverage({"total_statements": 1000, "covered_statements": 900}, {"total_statements": 100, "covered_statements": 90})
        foreign["packages"]["github.com/foreign/pkg"] = {"total_statements": 10, "covered_statements": 9}
        with self.assertRaises(ValueError):
            release_manifest.release_coverage(foreign, ["events/nats"])


class ClientDependenciesProofTestCase(unittest.TestCase):
    def test_missing_artifact_fails_closed(self):
        with TemporaryDirectory() as temporary:
            with self.assertRaises((OSError, ValueError)):
                release_manifest.validate_client_dependencies(Path(temporary))

    def test_tampered_actual_inventory_is_rejected(self):
        actual = client_dependencies.inventory()
        manifest = {
            "package_json_sha256": actual["package_json_sha256"],
            "lockfile_sha256": actual["lockfile_sha256"],
            "packages": actual["packages"],
            "allowed_licenses": ["MIT", "BSD-2-Clause", "BSD-3-Clause", "Unlicense"],
        }
        client_dependencies.validate(manifest, actual)
        forged = json.loads(json.dumps(actual))
        forged["package_json_sha256"] = "0" * 64
        with self.assertRaises(ValueError):
            client_dependencies.validate(manifest, forged)
        dropped = json.loads(json.dumps(actual))
        dropped["packages"].pop(next(iter(dropped["packages"])))
        with self.assertRaises(ValueError):
            client_dependencies.validate(manifest, dropped)
        unknown = json.loads(json.dumps(actual))
        name = next(iter(unknown["packages"]))
        unknown["packages"][name]["license"] = "Proprietary"
        with self.assertRaises(ValueError):
            client_dependencies.validate(manifest, unknown)

    def test_committed_manifest_and_required_command_stay_wired(self):
        self.assertEqual(
            verify.validate_mapping(release_manifest.load_mapping(ROOT))["gate_checks"],
            {"A104/cumulative-gates": evidence_index.GATE_CONTRACT},
        )
        manifest = release_manifest.load_manifest(ROOT)
        self.assertIn("deploy/release/client-dependencies.json", manifest["assets"])


class RealtimePreparedGateTestCase(unittest.TestCase):
    def _report(self, goos, database, race, binary):
        return {
            "platform": {"GOOS": goos, "GOARCH": "amd64"},
            "prepare": {
                "realtime": {
                    "database": database,
                    "database_tool": "realtime-db.exe",
                    "binary": binary,
                    "provisioned": True,
                    "race": race,
                    "coverage_dir": "realtime-cov",
                    "covered_child_binary": True,
                }
            },
            "artifacts": {binary: "0" * 64},
        }

    def _evidence(self, database, child_race):
        ver = release_manifest.PRODUCT_VERSION
        return {
            "status": "passed",
            "baseline": "v1.3",
            "product_version": ver,
            "version_scope": "v" + ver,
            "versions": {"runtime": ver},
            "event_schemas": [],
            "requirements": 104,
            "subtests": 593,
            "deliveries": {},
            "profiles": [],
            "closure": {},
            "regressions": {},
            "template_bundle": "verified",
            "template_profiles": ["organization-enabled", "tenant-only"],
            "realtime_official_client": {"status": "passed", "profiles": ["organization-enabled", "replacement-contract", "tenant-only"], "tests": 3, "command": "e2e-realtime"},
            "realtime_prepared": {"database": database, "provisioned": True, "covered_child_binary": True, "child_race": child_race},
            "client_dependencies": {"status": "locked"},
            "manifest_sha256": "0" * 64,
            "gates": ["windows-amd64", "linux-amd64"],
        }

    def test_differing_database_and_child_race_are_valid_per_platform(self):
        windows = self._report("windows", "pangolin_rt_1a2b3c4d5e6f", False, "realtime-demo.exe")
        linux = self._report("linux", "pangolin_rt_7f8e9d0c1b2a", True, "realtime-demo")
        self.assertNotEqual(windows["prepare"]["realtime"]["database"], linux["prepare"]["realtime"]["database"])
        self.assertNotEqual(windows["prepare"]["realtime"]["race"], linux["prepare"]["realtime"]["race"])
        verify.validate_realtime_prepared(windows, windows["artifacts"])
        verify.validate_realtime_prepared(linux, linux["artifacts"])

    def test_differing_database_and_child_race_pass_the_cross_platform_gate(self):
        verify.compare_release_declarations(
            self._evidence("pangolin_rt_1a2b3c4d5e6f", False),
            self._evidence("pangolin_rt_7f8e9d0c1b2a", True),
        )

    def test_wrongly_configured_child_race_fails_per_platform(self):
        raced_windows = self._report("windows", "pangolin_rt_1a2b3c4d5e6f", True, "realtime-demo.exe")
        with self.assertRaises(ValueError):
            verify.validate_realtime_prepared(raced_windows, raced_windows["artifacts"])
        unraced_linux = self._report("linux", "pangolin_rt_7f8e9d0c1b2a", False, "realtime-demo")
        with self.assertRaises(ValueError):
            verify.validate_realtime_prepared(unraced_linux, unraced_linux["artifacts"])
        absent_race = self._report("linux", "pangolin_rt_7f8e9d0c1b2a", True, "realtime-demo")
        del absent_race["prepare"]["realtime"]["race"]
        with self.assertRaises(ValueError):
            verify.validate_realtime_prepared(absent_race, absent_race["artifacts"])

    def test_database_identity_format_fails_closed(self):
        for database in (
            "pangolin_rt_1a2b3c4d5e6",
            "pangolin_rt_1a2b3c4d5e6ff",
            "pangolin_rt_g1a2b3c4d5e6",
            "pangolin_rtX1a2b3c4d5e6f",
            17,
        ):
            forged = self._report("linux", database, True, "realtime-demo")
            with self.assertRaises(ValueError):
                verify.validate_realtime_prepared(forged, forged["artifacts"])

    def test_missing_prepared_invariants_fail_per_platform(self):
        for field in ("provisioned", "covered_child_binary"):
            forged = self._report("linux", "pangolin_rt_1a2b3c4d5e6f", True, "realtime-demo")
            forged["prepare"]["realtime"][field] = False
            with self.assertRaises(ValueError):
                verify.validate_realtime_prepared(forged, forged["artifacts"])
        unrecorded = self._report("linux", "pangolin_rt_1a2b3c4d5e6f", True, "realtime-demo")
        unrecorded["artifacts"] = {}
        with self.assertRaises(ValueError):
            verify.validate_realtime_prepared(unrecorded, unrecorded["artifacts"])
        with self.assertRaises(ValueError):
            verify.validate_realtime_prepared({"platform": {"GOOS": "linux", "GOARCH": "amd64"}, "artifacts": {}}, {})

    def test_realtime_invariant_and_declaration_divergence_still_gates(self):
        windows = self._evidence("pangolin_rt_1a2b3c4d5e6f", False)
        linux = self._evidence("pangolin_rt_7f8e9d0c1b2a", True)
        for field in ("provisioned", "covered_child_binary"):
            forged = copy.deepcopy(linux)
            forged["realtime_prepared"][field] = False
            with self.assertRaises(ValueError):
                verify.compare_release_declarations(windows, forged)
        declared = copy.deepcopy(linux)
        declared["requirements"] = 103
        with self.assertRaises(ValueError):
            verify.compare_release_declarations(windows, declared)


class ReleaseEvidenceImmutabilityTestCase(unittest.TestCase):
    """Stored release-manifest.json must be emitted once with LF and validated strictly read-only."""

    maxDiff = None

    def _snapshot(self, directory):
        return {
            str(path.relative_to(directory)): (path.read_bytes(), path.stat().st_mtime_ns)
            for path in sorted(Path(directory).rglob("*"))
            if path.is_file()
        }

    def _fixture(self, directory):
        mapping = release_manifest.load_mapping(ROOT)
        report = {
            "commit": COMMIT,
            "source_sha256": SOURCE,
            "baseline": "v1.3",
            "status": "passed",
            "working_tree_dirty": False,
            "gate": "evidence-ready",
            "requested_race": False,
            "platform": {"GOOS": "windows", "GOARCH": "amd64"},
            "tests": sorted(set(mapping["unit_tests"].values()) | set(mapping.get("regression_tests") or [])),
            "integration_tests": sorted(set(mapping["integration_tests"].values()) | set(mapping.get("regression_integration_tests") or [])),
            "prepare": {
                "realtime": {
                    "database": "pangolin_rt_1a2b3c4d5e6f",
                    "database_tool": "realtime-db.exe",
                    "binary": "realtime-demo.exe",
                    "provisioned": True,
                    "race": False,
                    "coverage_dir": "realtime-cov",
                    "covered_child_binary": True,
                }
            },
            "release_drills": {"host_run": False, "project": "pangolin-verify-fixture"},
            "commands": [{"name": "template-source", "exit_code": 0}],
            "artifacts": {},
        }
        required_py = sorted(set((mapping.get("python_tests") or {}).values()))
        py_body = "".join(identity + " ... ok\n" for identity in required_py) + f"Ran {len(required_py)} tests in 0.001s\n\nOK\n"
        py_log = directory / "04-python-gates.log"
        py_log.write_bytes(py_body.encode("utf-8"))
        report["commands"].append({"name": "python-gates", "exit_code": 0, "log": py_log.name, "sha256": contracts.digest(py_log)})
        critical = sorted(set(release_manifest.load_manifest(ROOT)["critical_packages"]))
        packages = {MODULE + "/" + prefix: {"total_statements": 100, "covered_statements": 95} for prefix in critical}
        (directory / "coverage.json").write_bytes(
            json.dumps({"overall": {"total_statements": 1000, "covered_statements": 950}, "packages": packages}, indent=2, sort_keys=True).encode("utf-8") + b"\n"
        )
        (directory / "templates.json").write_bytes(
            json.dumps({"status": "passed", "profiles": [{"profile": name} for name in evidence_index.TEMPLATE_PROFILES]}).encode("utf-8") + b"\n"
        )
        (directory / evidence_index.RELEASE_E2E_FILE).write_bytes(
            json.dumps({
                "kind": "official-client-harness",
                "status": "passed",
                "command": "e2e-realtime",
                "tests": 3,
                "skipped": 0,
                "failed": 0,
                "profiles": sorted(evidence_index.OFFICIAL_PROFILES),
            }).encode("utf-8") + b"\n"
        )
        inventory = client_dependencies.inventory()
        (directory / "client-dependencies.json").write_bytes((json.dumps(inventory, indent=2, sort_keys=True) + "\n").encode("utf-8"))
        report["artifacts"]["client-dependencies.json"] = contracts.digest(directory / "client-dependencies.json")
        drills = directory / "release-drills"
        write_drills(drills, drill_fixture(project="pangolin-verify-fixture"))
        evidence = release_manifest.collect_evidence(report, directory)
        path = release_manifest.write_evidence(evidence, directory)
        report["artifacts"]["release-manifest.json"] = contracts.digest(path)
        return report, evidence, path

    def test_write_is_canonical_lf_and_only_once(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            evidence = {"b": 2, "a": "x"}
            path = release_manifest.write_evidence(evidence, directory)
            raw = path.read_bytes()
            self.assertEqual(raw, (json.dumps(evidence, indent=2, sort_keys=True) + "\n").encode("utf-8"))
            self.assertNotIn(b"\r\n", raw)
            with self.assertRaises(ValueError):
                release_manifest.write_evidence({"a": "tampered"}, directory)
            self.assertEqual(raw, path.read_bytes())

    def test_stored_lf_artifact_validates_without_writes(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, evidence, path = self._fixture(directory)
            before = self._snapshot(directory)
            release_manifest.validate_evidence(contracts.load(path), report, COMMIT, directory)
            self.assertEqual(before, self._snapshot(directory))

    def test_stored_crlf_artifact_validates_without_modification(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, evidence, path = self._fixture(directory)
            crlf = (json.dumps(evidence, indent=2, sort_keys=True) + "\n").encode("utf-8").replace(b"\n", b"\r\n")
            path.write_bytes(crlf)
            report["artifacts"]["release-manifest.json"] = contracts.digest(path)
            before = self._snapshot(directory)
            release_manifest.validate_evidence(contracts.load(path), report, COMMIT, directory)
            self.assertEqual(before, self._snapshot(directory))

    def test_stored_content_tamper_is_rejected_without_rewrite(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, _, path = self._fixture(directory)
            stored = json.loads(path.read_text(encoding="utf-8-sig"))
            stored["realtime_official_client"]["tests"] += 1
            path.write_bytes((json.dumps(stored, indent=2, sort_keys=True) + "\n").encode("utf-8"))
            before = self._snapshot(directory)
            with self.assertRaises(ValueError):
                release_manifest.validate_evidence(stored, report, COMMIT, directory)
            self.assertEqual(before, self._snapshot(directory))

    def test_recorded_hash_drift_is_rejected_without_rewrite(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, evidence, path = self._fixture(directory)
            report["artifacts"]["release-manifest.json"] = "0" * 64
            before = self._snapshot(directory)
            with self.assertRaises(ValueError):
                release_manifest.validate_evidence(evidence, report, COMMIT, directory)
            self.assertEqual(before, self._snapshot(directory))

    def test_missing_stored_artifact_fails_without_emitting(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, evidence, path = self._fixture(directory)
            path.unlink()
            before = self._snapshot(directory)
            with self.assertRaises(OSError):
                release_manifest.validate_evidence(evidence, report, COMMIT, directory)
            self.assertFalse(path.exists())
            self.assertEqual(before, self._snapshot(directory))

    def test_pure_builder_writes_nothing(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report, evidence, _ = self._fixture(directory)
            before = self._snapshot(directory)
            self.assertEqual(release_manifest.collect_evidence(report, directory), evidence)
            self.assertEqual(before, self._snapshot(directory))


if __name__ == "__main__":
    unittest.main()
