"""Unit tests for the unified Spec 13.6 per-profile evidence index (104 reqs / 593 subtests)."""
import copy
import json
from contextlib import ExitStack
from pathlib import Path
from tempfile import TemporaryDirectory
import sys
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import evidence_index
import release_manifest

COMMIT = "a" * 40
SOURCE = "b" * 64
MODULE = contracts.MODULE
NA_REASON = "§13.4: tenant-only plan excludes organization-owned data"
MAPPED_REASON = "§13.4: applicable named subtest for this profile"
GO_IDENTITY = MODULE + "/pkg:TestOne/one"
GO_IDENTITY_2 = MODULE + "/pkg:TestTwo/two"
REALTIME_IDENTITY = MODULE + "/modules/realtime/signalr:TestA96RT001/official-negotiate"
TAP_LOG = "\n".join([
    "TAP version 13",
    "# Subtest: tenant-only official clients and two independent live nodes",
    "ok 1 - tenant-only official clients and two independent live nodes",
    "    ok 1 - nested assertion",
    "# Subtest: organization-enabled official clients and two independent live nodes",
    "ok 2 - organization-enabled official clients and two independent live nodes",
    "# Subtest: replacement-contract official clients and two independent live nodes",
    "ok 3 - replacement-contract official clients and two independent live nodes",
    "1..3",
    "# tests 3",
    "# suites 0",
    "# pass 3",
    "# fail 0",
    "# cancelled 0",
    "# skipped 0",
    "# todo 0",
]) + "\n"
GROUPS = {"groups": [
    {"id": "A01", "milestone": "M1", "requirement": "MOD-001", "subtests": [
        {"id": "A01/one", "evidence": "artifacts/{commit}/{profile}/A01/one/"},
        {"id": "A01/two", "evidence": "artifacts/{commit}/{profile}/A01/two/"},
    ]},
    {"id": "A45", "milestone": "M1", "requirement": "SEC-045", "subtests": [
        {"id": "A45/x", "evidence": "artifacts/{commit}/{profile}/A45/x/"},
    ]},
    {"id": "A67", "milestone": "M5", "requirement": "CLI-001", "subtests": [
        {"id": "A67/gen", "evidence": "artifacts/{commit}/{profile}/A67/gen/"},
    ]},
    {"id": "A72", "milestone": "M6", "requirement": "REL-005", "subtests": [
        {"id": "A72/clean-rebuild", "evidence": "artifacts/{commit}/{profile}/A72/clean-rebuild/"},
        {"id": "A72/forward-upgrade", "evidence": "artifacts/{commit}/{profile}/A72/forward-upgrade/"},
        {"id": "A72/backup-restore", "evidence": "artifacts/{commit}/{profile}/A72/backup-restore/"},
        {"id": "A72/load-baseline", "evidence": "artifacts/{commit}/{profile}/A72/load-baseline/"},
        {"id": "A72/security-review", "evidence": "artifacts/{commit}/{profile}/A72/security-review/"},
    ]},
    {"id": "A96", "milestone": "M7", "requirement": "RT-001", "subtests": [
        {"id": "A96/one", "evidence": "artifacts/{commit}/{profile}/A96/one/"},
        {"id": "A96/rt", "evidence": "artifacts/{commit}/{profile}/A96/rt/"},
    ]},
    {"id": "A104", "milestone": "M7", "requirement": "RT-009", "subtests": [
        {"id": "A104/gates", "evidence": "artifacts/{commit}/{profile}/A104/gates/"},
    ]},
]}
NAMES = tuple(subtest["id"] for group in GROUPS["groups"] for subtest in group["subtests"])
PROFILES = ("tenant-only", "organization-enabled", "replacement-contract")


def fixture_mapping():
    return {
        "baseline": "v1.3",
        "pending": [],
        "unit_tests": {"A01/one": GO_IDENTITY, "A01/two": GO_IDENTITY_2, "A96/one": REALTIME_IDENTITY},
        "integration_tests": {},
        "python_tests": {"A45/x": "test_engineering_gates.EngineeringGates.test_x"},
        "template_tests": {"A67/gen": evidence_index.TEMPLATE_CONTRACT, "A96/rt": evidence_index.REALTIME_CONTRACT},
        "drills": {
            "A72/clean-rebuild": "clean-rebuild",
            "A72/forward-upgrade": "forward-upgrade",
            "A72/backup-restore": "backup-restore",
            "A72/load-baseline": "load-baseline",
            "A72/security-review": "security-review",
        },
        "gate_checks": {"A104/gates": evidence_index.GATE_CONTRACT},
    }


def fixture_profiles(na_identity="A01/two"):
    manifests = {}
    for name in PROFILES:
        rows = []
        for ident in NAMES:
            applicability, reason = "required", MAPPED_REASON
            if name == "tenant-only" and ident == na_identity:
                applicability, reason = "not-applicable", NA_REASON
            rows.append({
                "id": ident,
                "requirement": next(g["requirement"] for g in GROUPS["groups"] for s in g["subtests"] if s["id"] == ident),
                "applicability": applicability,
                "reason": reason,
                "evidence": "artifacts/{commit}/{profile}/" + ident + "/",
            })
        manifests[name] = {"profile": name, "baseline": "v1.3", "status": "planned", "subtests": rows}
    return list(zip(PROFILES, [manifests[name] for name in PROFILES]))


class IndexTestCase(unittest.TestCase):
    maxDiff = None

    def setUp(self):
        self._temporary = TemporaryDirectory()
        self.addCleanup(self._temporary.cleanup)
        self.directory = Path(self._temporary.name)
        self.hashes = {}
        self._write("01-unit.log", "\n".join([
            json.dumps({"Action": "run", "Package": MODULE + "/pkg"}),
            json.dumps({"Action": "pass", "Package": MODULE + "/pkg", "Test": "TestOne/one"}),
            json.dumps({"Action": "pass", "Package": MODULE + "/pkg", "Test": "TestTwo/two"}),
            json.dumps({"Action": "run", "Package": MODULE + "/modules/realtime/signalr"}),
            json.dumps({"Action": "pass", "Package": MODULE + "/modules/realtime/signalr", "Test": "TestA96RT001/official-negotiate"}),
        ]) + "\n")
        self._write("02-python-gates.log", "test_x (test_engineering_gates.EngineeringGates.test_x) ... ok\nRan 1 test in 0.001s\n\nOK\n")
        self._write("03-templates.log", "Both generated Bookstore profiles passed\n")
        self._write("templates.json", json.dumps({
            "status": "passed",
            "profiles": [
                {"profile": "tenant-only", "build_test_start": True},
                {"profile": "organization-enabled", "build_test_start": True},
            ],
        }))
        self._write("04-e2e-realtime.log", TAP_LOG + "# [step] cleanup exit 0\n")
        self._write(evidence_index.RELEASE_E2E_FILE, json.dumps({
            "kind": "official-client-harness",
            "status": "passed",
            "command": "e2e-realtime",
            "tests": 3,
            "skipped": 0,
            "failed": 0,
            "profiles": sorted(PROFILES),
        }))
        (self.directory / "release-drills").mkdir()
        self._write(str(Path("release-drills") / "release-drills.json"), json.dumps({
            "status": "passed",
            "commit": COMMIT,
            "source_sha256": SOURCE,
            "platform": "windows-amd64",
            "project": "pangolin-verify-fixture",
            "drills": {name: {"status": "passed", "commands": []} for name in release_manifest.DRILLS},
        }))
        self.report = {
            "commit": COMMIT,
            "source_sha256": SOURCE,
            "baseline": "v1.3",
            "status": "passed",
            "working_tree_dirty": False,
            "platform": {"GOOS": "windows", "GOARCH": "amd64"},
            "commands": [
                {"name": "unit", "exit_code": 0, "log": "01-unit.log", "sha256": self.hashes["01-unit.log"]},
                {"name": "python-gates", "exit_code": 0, "log": "02-python-gates.log", "sha256": self.hashes["02-python-gates.log"]},
                {"name": "templates", "exit_code": 0, "log": "03-templates.log", "sha256": self.hashes["03-templates.log"]},
                {"name": "e2e-realtime", "exit_code": 0, "log": "04-e2e-realtime.log", "sha256": self.hashes["04-e2e-realtime.log"]},
            ],
            "artifacts": {},
        }

    def _write(self, name, text):
        path = self.directory / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        self.hashes[name] = contracts.digest(path)
        return path

    def _sync_hashes(self):
        for command in self.report["commands"]:
            if command["log"] in self.hashes:
                command["sha256"] = self.hashes[command["log"]]

    def _patched(self, mapping=None, na_identity="A01/two"):
        stack = ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(mock.patch.object(evidence_index, "TOTAL_SUBTESTS", len(NAMES)))
        stack.enter_context(mock.patch.object(evidence_index, "_gates_proof", lambda report, directory, artifacts: {
            "kind": "cumulative-gates",
            "commit": report["commit"],
            "source_sha256": report["source_sha256"],
            "commands": [],
            "linux_race": False,
            "coverage": {"total_statements": 1, "covered_statements": 1},
            "artifacts": {},
        }))
        stack.enter_context(mock.patch.object(evidence_index, "_mapping", lambda root: mapping or fixture_mapping()))
        stack.enter_context(mock.patch.object(evidence_index, "_subtest_groups", lambda root: GROUPS["groups"]))
        stack.enter_context(mock.patch.object(evidence_index, "_profiles", lambda root, groups: fixture_profiles(na_identity)))
        return stack

    def _index(self, report=None, mapping=None, na_identity="A01/two"):
        self._patched(mapping, na_identity)
        return evidence_index.build_index(report or self.report, self.directory, root=ROOT)

    def _row(self, index, subtest, profile):
        return next(row for row in index["rows"] if row["subtest"] == subtest)["profiles"][profile]

    def test_required_rows_link_exact_raw_proofs(self):
        index = self._index()
        self.assertEqual(index["totals"], {"subtests": len(NAMES), "rows": len(NAMES) * 3, "required_rows": len(NAMES) * 3 - 1, "not_applicable_rows": 1})
        unit = self._row(index, "A01/one", "tenant-only")["evidence"]
        self.assertEqual(unit["kind"], "go-test")
        self.assertEqual(unit["identity"], GO_IDENTITY)
        self.assertEqual(unit["log"], "01-unit.log")
        self.assertTrue(unit["shared_contract"])
        self.assertEqual(unit["linked_profiles"], sorted(PROFILES))
        python = self._row(index, "A45/x", "replacement-contract")["evidence"]
        self.assertEqual(python["kind"], "python-gates")
        self.assertEqual(python["identity"], "test_engineering_gates.EngineeringGates.test_x")
        template = self._row(index, "A67/gen", "tenant-only")["evidence"]
        self.assertEqual(template["kind"], "template")
        self.assertEqual(template["build_test_start_profiles"], ["organization-enabled", "tenant-only"])
        drill = self._row(index, "A72/clean-rebuild", "organization-enabled")["evidence"]
        self.assertEqual(drill["entry"], "clean-rebuild")
        realtime = self._row(index, "A96/rt", "tenant-only")["evidence"]
        self.assertEqual(realtime["kind"], "realtime-e2e")
        self.assertEqual(realtime["command"], "e2e-realtime")
        self.assertEqual(realtime["tests"], 3)
        gates = self._row(index, "A104/gates", "organization-enabled")["evidence"]
        self.assertEqual(gates["kind"], "cumulative-gates")
        written = evidence_index.write_index(self.report, self.directory, root=ROOT)
        self.assertEqual(written, index)
        self.assertEqual(json.loads((self.directory / evidence_index.EVIDENCE_FILE).read_text(encoding="utf-8")), index)

    def test_artifacts_dict_and_tamper_checks(self):
        self.assertEqual(self._index()["totals"]["subtests"], len(NAMES))
        self.report["artifacts"] = {
            "01-unit.log": contracts.digest(self.directory / "01-unit.log"),
            "release-drills\\release-drills.json": contracts.digest(self.directory / "release-drills" / "release-drills.json"),
        }
        self.assertEqual(self._index()["totals"]["subtests"], len(NAMES))
        self.report["artifacts"] = {"01-unit.log": "0" * 64}
        with self.assertRaises(ValueError):
            self._index()

    def test_missing_changed_and_skipped_logs_are_rejected(self):
        (self.directory / "01-unit.log").unlink()
        with self.assertRaises(ValueError):
            self._index()
        self._write("01-unit.log", json.dumps({"Action": "pass", "Package": MODULE + "/pkg", "Test": "TestOne/one"}) + "\n")
        with self.assertRaises(ValueError):
            self._index()
        self._sync_hashes()
        with self.assertRaises(ValueError):
            self._index()
        self._write("01-unit.log", "\n".join([
            json.dumps({"Action": "skip", "Package": MODULE + "/pkg", "Test": "TestOne/one"}),
            json.dumps({"Action": "pass", "Package": MODULE + "/pkg", "Test": "TestTwo/two"}),
        ]) + "\n")
        self._sync_hashes()
        with self.assertRaises(ValueError):
            self._index()

    def test_skipped_or_failed_harness_log_and_tap_summary_negatives(self):
        self.assertEqual(evidence_index.parse_official_log(TAP_LOG), {"profiles": sorted(PROFILES), "tests": 3})
        negatives = {
            "not-ok": lambda t: t.replace("ok 2 - organization-enabled", "not ok 2 - organization-enabled"),
            "skip-tag": lambda t: t.replace("ok 1 - tenant-only", "ok 1 - tenant-only # SKIP unimplemented"),
            "fail-count": lambda t: t.replace("# fail 0", "# fail 1"),
            "skipped-count": lambda t: t.replace("# skipped 0", "# skipped 2"),
            "missing-cancelled": lambda t: t.replace("# cancelled 0\n", ""),
            "missing-tests": lambda t: t.replace("# tests 3\n", ""),
            "missing-pass": lambda t: t.replace("# pass 3\n", ""),
            "missing-fail": lambda t: t.replace("# fail 0\n", ""),
            "missing-skipped": lambda t: t.replace("# skipped 0\n", ""),
            "truncated-summary": lambda t: t[:t.index("# tests 3")] + "1..3\n",
            "count-mismatch": lambda t: t.replace("# tests 3", "# tests 4"),
            "pass-mismatch": lambda t: t.replace("# pass 3", "# pass 2"),
            "extra-ok": lambda t: t.replace("1..3", "1..3\nok 4 - tenant-only extra run"),
            "duplicate-profile": lambda t: t.replace("ok 3 - replacement-contract official clients and two independent live nodes", "ok 3 - tenant-only duplicate profile run"),
            "unknown-profile": lambda t: t.replace("ok 3 - replacement-contract official clients and two independent live nodes", "ok 3 - bootstrap-only other profile"),
            "subset-profile": lambda t: t.replace("replacement-contract official clients", "removed profile test"),
        }
        for name, mutate in negatives.items():
            with self.subTest(name=name), self.assertRaises(ValueError):
                evidence_index.parse_official_log(mutate(TAP_LOG))

    def test_release_e2e_artifact_revalidation_and_tamper(self):
        path = self.directory / evidence_index.RELEASE_E2E_FILE
        original = json.loads(path.read_text(encoding="utf-8"))
        for mutation in (
            lambda d: d.update(status="forged"),
            lambda d: d.update(profiles=["tenant-only"]),
            lambda d: d.update(skipped=1),
            lambda d: d.update(tests=1),
        ):
            data = copy.deepcopy(original)
            mutation(data)
            path.write_text(json.dumps(data), encoding="utf-8")
            with self.assertRaises(ValueError):
                evidence_index.read_release_e2e(self.directory)
        path.write_text(json.dumps(original).replace("replacement-contract", "replacement"), encoding="utf-8")
        with self.assertRaises(ValueError):
            self._index()

    def test_not_applicable_row_preserves_reason_without_pass_claim(self):
        index = self._index(na_identity="A01/two")
        row = self._row(index, "A01/two", "tenant-only")
        self.assertEqual(row["applicability"], "not-applicable")
        self.assertEqual(row["reason"], NA_REASON)
        self.assertIsNone(row["evidence"])
        self.assertNotIn("status", row)
        self.assertNotIn("passed", row)
        shared = self._row(index, "A01/two", "organization-enabled")["evidence"]
        self.assertEqual(shared["identity"], GO_IDENTITY_2)

    def test_development_reports_are_never_labelled_verified(self):
        self.assertEqual(self._index()["evidence_class"], "evidence-ready")
        self.report["working_tree_dirty"] = True
        self.assertEqual(self._index()["evidence_class"], "development-only")
        self.report["working_tree_dirty"] = False
        self.report["gate"] = "development-only"
        self.assertEqual(self._index()["evidence_class"], "development-only")
        self.report.pop("gate")
        self.report["platform"] = {"GOOS": "linux", "GOARCH": "amd64"}
        self.assertEqual(self._index()["evidence_class"], "development-only")
        self.report["gate"] = "evidence-ready"
        self.report["status"] = "failed"
        self.assertEqual(self._index()["evidence_class"], "development-only")

    def test_path_escape_drill_provenance_and_bad_mapping_rejected(self):
        self.report["commands"][0]["log"] = "..\\escape.log"
        with self.assertRaises(ValueError):
            self._index()
        self.report["commands"][0]["log"] = "01-unit.log"
        drill_path = self.directory / "release-drills" / "release-drills.json"
        data = contracts.load(drill_path)
        data["commit"] = "9" * 40
        drill_path.write_text(json.dumps(data), encoding="utf-8")
        with self.assertRaises(ValueError):
            self._index()
        data["commit"] = COMMIT
        data["drills"]["clean-rebuild"]["status"] = "failed"
        drill_path.write_text(json.dumps(data), encoding="utf-8")
        with self.assertRaises(ValueError):
            self._index()
        data["drills"]["clean-rebuild"]["status"] = "passed"
        drill_path.write_text(json.dumps(data), encoding="utf-8")
        bad_tpl = fixture_mapping()
        bad_tpl["template_tests"]["A67/gen"] = "single-profile-build"
        with self.assertRaises(ValueError):
            self._index(mapping=bad_tpl)
        dup_map = fixture_mapping()
        dup_map["integration_tests"]["A01/one"] = GO_IDENTITY
        with self.assertRaises(ValueError):
            self._index(mapping=dup_map)


class GateChecksProofTestCase(unittest.TestCase):
    maxDiff = None
    raw_artifacts = {
        "merged.out": "mode: atomic\n",
        "go-list.json": "{}\n",
        "exclusions.json": "{}\n",
        "dependencies.json": "{}\n",
        "templates.json": json.dumps({"status": "passed", "profiles": []}) + "\n",
        "client-dependencies.json": json.dumps({"packages": {}}) + "\n",
    }

    def _report(self, directory, **overrides):
        logs = {
            "02-integration.log": [{"Action": "run", "Package": "p"}, {"Action": "pass", "Package": "p", "Test": "T"}],
            "07-coverage.log": [{"Action": "pass", "Package": "p", "Test": "T"}],
            "08-race.log": [{"Action": "pass", "Package": "p", "Test": "T"}],
            "21-release-manifest.log": ["release evidence"],
        }
        written = {}
        for name, payload in logs.items():
            text = "\n".join(item if isinstance(item, str) else json.dumps(item) for item in payload) + "\n"
            path = directory / name
            path.write_text(text, encoding="utf-8")
            written[name] = contracts.digest(path)
        report = {
            "commit": COMMIT,
            "source_sha256": SOURCE,
            "baseline": "v1.3",
            "status": "passed",
            "working_tree_dirty": False,
            "gate": "evidence-ready",
            "platform": {"GOOS": "windows", "GOARCH": "amd64"},
            "release_drills": {"host_run": False},
            "commands": [
                {"name": name, "exit_code": 0}
                for name in [
                    "inventory", "build", "vet", "go-module-verify",
                    "python-gates", "prepare-realtime",
                    "unit", "integration", "e2e", "e2e-realtime",
                    "templates", "template-source", "cli-build", "cli-coverage",
                    "generation", "generation-version",
                    "coverage", "quality-gate", "coverage-html",
                    "release-manifest", "release-drills", "templates-compose",
                ]
            ] + [{"name": "e2e-step", "exit_code": 0} for _ in range(4)],
            "artifacts": {},
        }
        for name, body in self.raw_artifacts.items():
            (directory / name).write_text(body, encoding="utf-8")
        for command in report["commands"]:
            log = {"integration": "02-integration.log", "coverage": "07-coverage.log", "race": "08-race.log", "release-manifest": "21-release-manifest.log"}.get(command["name"])
            if log:
                command["log"], command["sha256"] = log, written[log]
        report.update(overrides)
        (directory / "coverage.json").write_text(json.dumps({"overall": {"total_statements": 1000, "covered_statements": 950}, "packages": {}}), encoding="utf-8")
        report["artifacts"] = {
            name: contracts.digest(directory / name)
            for name in ("coverage.json", *self.raw_artifacts.keys())
        }
        return report

    def test_complete_windows_proof_passes_without_circular_hash(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report = self._report(directory)
            proof = evidence_index._gates_proof(report, directory, report["artifacts"])
            self.assertEqual(proof["kind"], "cumulative-gates")
            self.assertEqual(proof["commit"], COMMIT)
            self.assertIn("coverage.json", proof["artifacts"])
            self.assertNotIn("report", proof)

    def test_missing_failed_duplicated_commands_fail(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            trimmed = self._report(directory)
            trimmed["commands"] = [c for c in trimmed["commands"] if c["name"] != "vet"]
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(trimmed, directory, trimmed["artifacts"])
            broken = self._report(directory)
            broken["commands"][0]["exit_code"] = 1
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(broken, directory, broken["artifacts"])
            duplicated = self._report(directory)
            duplicated["commands"].append({"name": "vet", "exit_code": 0})
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(duplicated, directory, duplicated["artifacts"])
            thin = self._report(directory)
            thin["commands"] = [c for c in thin["commands"] if c["name"] != "e2e-step"]
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(thin, directory, thin["artifacts"])

    def test_missing_binding_artifacts_and_low_coverage_fail(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report = self._report(directory)
            (directory / "coverage.json").unlink()
            try:
                with self.assertRaises((ValueError, OSError)):
                    evidence_index._gates_proof(report, directory, report["artifacts"])
            finally:
                (directory / "coverage.json").write_text(json.dumps({"overall": {"total_statements": 1000, "covered_statements": 950}, "packages": {}}), encoding="utf-8")
            tampered_map = self._report(directory)
            tampered_map["artifacts"]["coverage.json"] = "f" * 64
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(tampered_map, directory, tampered_map["artifacts"])
            tampered = self._report(directory)
            (directory / "coverage.json").write_text(json.dumps({"overall": {"total_statements": 1000, "covered_statements": 1001}, "packages": {}}), encoding="utf-8")
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(tampered, directory, tampered["artifacts"])
            (directory / "coverage.json").write_text(json.dumps({"overall": {"total_statements": 1000, "covered_statements": 899}, "packages": {}}), encoding="utf-8")
            with self.assertRaises(ValueError):
                evidence_index._gates_proof(tampered, directory, tampered["artifacts"])

    def test_linux_requires_the_race_command(self):
        with TemporaryDirectory() as temporary:
            directory = Path(temporary)
            report = self._report(directory, platform={"GOOS": "linux", "GOARCH": "amd64"})
            report["commands"].append({"name": "race", "exit_code": 0, "log": "08-race.log", "sha256": contracts.digest(directory / "08-race.log")})
            with self.assertRaises(ValueError):
                evidence_index._gates_proof({**report, "commands": [c for c in report["commands"] if c.get("name") != "race"]}, directory, report["artifacts"])
            proof = evidence_index._gates_proof(report, directory, report["artifacts"])
            self.assertTrue(proof["linux_race"])

    def test_classification_rejects_unknown_gate_contract(self):
        with self.assertRaises(ValueError):
            evidence_index._classify("gate_checks", "self-attested")


class ClosureTestCase(unittest.TestCase):
    maxDiff = None

    def test_production_mapping_covers_all_593_subtests(self):
        groups = evidence_index._subtest_groups(ROOT)
        closure = release_manifest.check_closure(evidence_index._mapping(ROOT), groups)
        self.assertEqual(closure["mapped"], 593)
        self.assertEqual(sum(len(group["subtests"]) for group in groups), 593)

    def test_builder_rejects_duplicate_production_mapping(self):
        mapping = copy.deepcopy(evidence_index._mapping(ROOT))
        groups = evidence_index._subtest_groups(ROOT)
        mapping["integration_tests"]["A01/duplicate-name"] = MODULE + "/kernel/module:TestDup"
        with mock.patch.object(evidence_index, "_mapping", lambda _root: mapping), \
             mock.patch.object(evidence_index, "_subtest_groups", lambda _root: groups):
            with self.assertRaises(ValueError):
                evidence_index.build_index({"commit": COMMIT, "source_sha256": SOURCE, "baseline": "v1.3"}, ROOT)


if __name__ == "__main__":
    unittest.main()
