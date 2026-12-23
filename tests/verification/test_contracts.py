"""Baseline contract, architecture, inventory, template, and namespace guard regressions."""
import copy
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import e2e
import product_version
import template_bundle
import template_openapi
import templates_verify
import test_runner
import verify


class ContractChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.groups = contracts.load(ROOT / "tests/contract/subtests.json")["groups"]
        cls.profiles = [
            contracts.load(ROOT / f"tests/contract/profiles/{p}.json")
            for p in ("tenant-only", "organization-enabled", "replacement-contract")
        ]

    def test_all_named_plans_and_fixture_references(self):
        self.assertEqual(
            contracts.check_data(ROOT),
            {"groups": 104, "named_subtests": 602, "profiles": 3, "fixture_files": 4},
        )

    def test_tools_check_verifies_coverpkg_exclusions(self):
        output = contracts.command(["go", "run", "./tools/check"], ROOT)
        self.assertIn("Contract inventory valid", output)

    def test_product_version_rejects_version_drift(self):
        expected = product_version.read(ROOT)
        self.assertEqual(product_version.check(ROOT), expected)
        paths = (
            "VERSION",
            "examples/bookstore/bootstrap/run.go",
            "tests/fixtures/modules.json",
            "docs/site/package.json",
            "docs/site/package-lock.json",
            "internal/scaffold/cli.go",
        )
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            for name in paths:
                target = root / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes((ROOT / name).read_bytes())
            self.assertEqual(product_version.check(root), expected)
            for name in paths:
                with self.subTest(path=name):
                    target = root / name
                    original = target.read_text(encoding="utf-8-sig")
                    target.write_text(original.replace(expected, "9.9.9", 1), encoding="utf-8")
                    with self.assertRaises(ValueError):
                        product_version.check(root)
                    target.write_text(original, encoding="utf-8")

    def test_missing_duplicate_false_pass_and_na_are_rejected(self):
        mutations = {
            "missing": lambda p: p[0]["subtests"].pop(),
            "duplicate": lambda p: p[0]["subtests"].append(copy.deepcopy(p[0]["subtests"][0])),
            "fake-pass": lambda p: p[0]["subtests"][0].update(status="verified"),
            "wrong-requirement": lambda p: p[0]["subtests"][0].update(requirement="MOD-999"),
            "no-reason": lambda p: p[0]["subtests"][0].update(reason=""),
            "no-evidence": lambda p: p[0]["subtests"][0].update(evidence=""),
            "bad-applicability": lambda p: p[0]["subtests"][0].update(applicability="optional"),
            "wrong-baseline": lambda p: p[0].update(baseline="v0"),
            "profile-fake-pass": lambda p: p[0].update(status="verified"),
        }
        for name, mutate in mutations.items():
            with self.subTest(name=name):
                profiles = copy.deepcopy(self.profiles)
                mutate(profiles)
                with self.assertRaises(ValueError):
                    contracts.check_profiles(self.groups, profiles)
        for profile_index, ident in [
            (0, "A92/catalog-removal-blocked"),
            (0, "A74/unsupported-kind-no-fallback"),
            (0, "A77/missing-scope"),
            (0, "A75/direct-application-entry"),
            (0, "A95/tenant-only-build-independent"),
            (1, "A01/cycle"),
            (2, "A88/stale-jwt-cache"),
        ]:
            with self.subTest(profile=profile_index, subtest=ident):
                profiles = copy.deepcopy(self.profiles)
                entry = next(e for e in profiles[profile_index]["subtests"] if e["id"] == ident)
                entry.update(applicability="not-applicable", status="not-applicable")
                with self.assertRaises(ValueError):
                    contracts.check_profiles(self.groups, profiles)

    def test_api_signature_drift_is_detected(self):
        expected = contracts.load(ROOT / "tests/contract/api.json")
        contracts.check_api(expected, copy.deepcopy(expected))
        changed = copy.deepcopy(expected)
        changed["packages"].pop(next(iter(changed["packages"])))
        with self.assertRaises(ValueError):
            contracts.check_api(expected, changed)

    def test_architecture_protects_domain_application_and_core(self):
        module = contracts.MODULE
        contracts.check_imports([
            {"ImportPath": module + "/kernel/module", "Imports": [module + "/kernel/di"]},
            {"ImportPath": module + "/examples/bookstore/application", "Imports": [module + "/persistence/uow", module + "/persistence/database"]},
        ])
        for path, imported in [
            ("examples/bookstore/domain", "net/http"),
            ("examples/bookstore/domain", "github.com/jackc/pgx/v5"),
            ("examples/bookstore/application", module + "/persistence/postgres"),
            ("examples/bookstore/application", module + "/persistence/mysql"),
            ("examples/bookstore/application", module + "/persistence/sqlite"),
            ("examples/bookstore/application", "github.com/go-sql-driver/mysql"),
            ("examples/bookstore/application", "modernc.org/sqlite"),
            ("kernel/di", module + "/modules/organization/contracts"),
        ]:
            with self.subTest(path=path, imported=imported):
                with self.assertRaises(ValueError):
                    contracts.check_imports([{"ImportPath": module + "/" + path, "Imports": [imported]}])

    def test_configuration_retention_and_positive_limits(self):
        profile = contracts.load(ROOT / "deploy/profiles/local.json")
        contracts.check_config(profile)
        for section, key, value in [
            ("uow", "default_timeout", "0s"),
            ("uow", "cleanup_timeout", "unbounded"),
            ("worker", "lease", "-1s"),
            ("worker", "concurrency", 0),
            ("worker", "jitter_fraction", float("nan")),
            ("events", "inbox_retention", "1h"),
            ("idempotency", "result_retention", "1h"),
        ]:
            with self.subTest(section=section, key=key):
                changed = copy.deepcopy(profile)
                changed[section][key] = value
                with self.assertRaises(ValueError):
                    contracts.check_config(changed)

    def test_concatenated_go_inventory(self):
        self.assertEqual(contracts.json_stream(' {"a":1}\n {"b":2}\n'), [{"a": 1}, {"b": 2}])
        with self.assertRaises(ValueError):
            contracts.json_stream('{"a":')

    def test_coverage_fails_before_expensive_non_profile_checks(self):
        source = (ROOT / "scripts/test_runner.py").read_text(encoding="utf-8-sig")
        coverage = source.index('counts = execute(["go", "run", "./tools/check", "-coverage"')
        expensive = (
            'execute(["go", "mod", "verify"], "go-module-verify")',
            'execute([sys.executable, "scripts/templates_verify.py", "compose"',
            'for name, argv in integration_race_commands(race_dirs):',
            'validate_tests(execute(argv, name))',
        )
        for command in expensive:
            with self.subTest(command=command):
                self.assertGreater(source.index(command), coverage)
        verify_source = (ROOT / "scripts/verify.py").read_text(encoding="utf-8-sig")
        rt_fn = verify_source.split("def realtime_e2e_step", 1)[1].split("def drills_project", 1)[0]
        self.assertIn("finally:", rt_fn)
        self.assertIn('"drop"', rt_fn)

    def test_openapi_contract(self):
        for org in (False, True):
            document = template_openapi.document(org)
            templates_verify.validate_openapi(document, org)
            del document["paths"]["/books"]["post"]["requestBody"]
            with self.assertRaises(ValueError):
                templates_verify.validate_openapi(document, org)

    def test_runtime_bundle_same_source(self):
        for path, expected in template_bundle.bundle().items():
            self.assertEqual((template_bundle.DEST / path).read_bytes(), expected, path)

    def test_runtime_bundle_is_identical_for_lf_and_crlf_checkouts(self):
        fixtures = {
            "go.mod": "module github.com/pangolin-framework/pangolin\n\ngo 1.27.4\n",
            "go.sum": "fixture checksum\n", "VERSION": "0.8.0-dev\n",
            "LICENSE": "license line one\nlicense line two\n", "NOTICE": "notice\n",
            "internal/testkit/idp/idp.go": "package devidp\n",
            "deploy/compose/postgres-init/001-roles.sql": "SELECT 1;\n",
        }
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as temporary:
            directory = Path(temporary)
            bundles = []
            for ending in (b"\n", b"\r\n"):
                for name, text in fixtures.items():
                    path = directory / name
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_bytes(text.encode().replace(b"\n", ending))
                with mock.patch.object(template_bundle, "ROOT", directory):
                    bundles.append(template_bundle.bundle())
            self.assertEqual(bundles[0], bundles[1])
            self.assertTrue(all(b"\r\n" not in raw for raw in bundles[1].values()))

    def test_e2e_and_compose_namespace_guards(self):
        class Accepted(Exception):
            pass

        def stop(*args):
            raise Accepted()

        for project in ("pangolin-verify-guard", "pangolin-ci-guard", "pangolin-release-guard"):
            with self.subTest(e2e_project=project), self.assertRaises(Accepted):
                e2e.run(ROOT / "artifacts", project, "", stop)
        for project in ("pangolin-docs", "pangolin-m8-dev"):
            with self.subTest(rejected_e2e=project), self.assertRaises(ValueError):
                e2e.run(ROOT / "artifacts", project, "", stop)
        for project in ("pangolin-verify-compose", "pangolin-ci-compose", "pangolin-release-compose"):
            with self.subTest(compose_project=project):
                with self.assertRaises(NotADirectoryError if sys.platform.startswith("win") else FileNotFoundError):
                    templates_verify.run_compose(ROOT / ".cache" / "compose-guard", project)
        for project in ("pangolin-docs", "pangolin-m8-dev"):
            with self.subTest(rejected_compose=project), self.assertRaises(ValueError):
                templates_verify.run_compose(ROOT / ".cache" / "compose-guard", project)


class GateInventoryTestCase(unittest.TestCase):
    def test_full_inventory_tracks_every_present_hand_written_package(self):
        full = contracts.go_packages(tags=True)
        names = [
            name
            for name in contracts.command(["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard", "--", "*.go"]).splitlines()
            if name.strip()
        ]
        names = [
            name
            for name in names
            if (ROOT / name).is_file() and ".." not in Path(name).parts and not name.startswith(("..", "/", "\\"))
        ]

        def ignored_dir(name):
            parts = [part for part in name.split("/") if part]
            return (
                any((ROOT / Path(*parts[:index + 1]) / "go.mod").is_file() for index in range(len(parts) - 1))
                or any(part.startswith(("_", ".")) or part == "testdata" for part in parts[:-1])
            )

        expected = sorted({"./" + name.rsplit("/", 1)[0] if "/" in name else "./" for name in names if not ignored_dir(name)})
        self.assertEqual(expected, full)
        self.assertIn("./", full)
        self.assertFalse(any(x in {"./examples/basics", "./examples/moduleapp"} or x.startswith(("./examples/basics/", "./examples/moduleapp/")) for x in full))
        for expected_dir in (
            "./modules/realtime",
            "./modules/realtime/signalr",
            "./modules/realtime/jetstream",
            "./events/nats",
            "./tests/integration/flow",
            "./tests/integration/drills",
            "./tests/integration/realtime",
            "./examples/realtime",
            "./cmd/pangolin",
        ):
            self.assertIn(expected_dir, full)

    def test_default_inventory_matches_tagged_selection(self):
        default, full = contracts.go_packages(), contracts.go_packages(tags=True)
        self.assertFalse(any("/artifacts" in d or d == "./artifacts" for d in full))
        for tagged in ("./tests/integration/flow", "./tests/integration/realtime", "./tests/database", "./tests/designcorrections"):
            self.assertNotIn(tagged, default)
            self.assertIn(tagged, full)
        self.assertIn("./tests/rootmodules", default)
        self.assertNotIn("./tests/rootmodules", contracts.go_build_packages())
        self.assertLessEqual(set(contracts.go_build_packages()), set(default))

    def test_ignored_gate_tempdir_module_keeps_legacy_go_list_semantics(self):
        (ROOT / ".cache" / "go-tmp").mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache" / "go-tmp") as temporary:
            Path(temporary, "kernel", "check").mkdir(parents=True, exist_ok=True)
            Path(temporary, "go.mod").write_text("module github.com/pangolin-framework/pangolin\n\ngo 1.27.0\n", encoding="utf-8")
            Path(temporary, "kernel", "check", "f.go").write_text("package check\nfunc F() int { return 1 }\n", encoding="utf-8")
            self.assertEqual(contracts._go_git_scope(temporary), False)
            self.assertEqual(contracts.go_packages(root=temporary), ["./kernel/check"])


if __name__ == "__main__":
    unittest.main()
