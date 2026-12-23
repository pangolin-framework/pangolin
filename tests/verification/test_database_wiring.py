"""Unified CI compose contract, multi-database DSN wiring, and integration package enforcement."""
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import release_manifest
import test_runner
import verify

COMPOSE_CI = ROOT / "deploy/compose/ci.yaml"
MYSQL_DIGEST = "a81d043930e51745522bd5c430961cf8286f0a23f0a9a2a6e0108f7ea71b0902"


class ComposeCIContract(unittest.TestCase):
    def setUp(self):
        self.text = COMPOSE_CI.read_text(encoding="utf-8-sig")

    def test_unified_ci_services_and_pinned_digests(self):
        for service in ("postgres", "mysql", "nats", "test-idp"):
            self.assertRegex(self.text, rf"(?m)^  {service}:$")
        self.assertIn("postgres:18.7-bookworm@sha256:", self.text)
        self.assertIn("mysql:8.4@sha256:" + MYSQL_DIGEST, self.text)
        self.assertIn("nats:2.15.3-alpine@sha256:", self.text)
        self.assertIn('- "127.0.0.1:${PANGOLIN_M5_MYSQL_PORT:-15543}:3306"', self.text)

    def test_fixture_database_and_app_user(self):
        self.assertIn("MYSQL_DATABASE: pangolin_db_contracts", self.text)
        self.assertIn("MYSQL_USER: pangolin_database", self.text)
        self.assertIn("MYSQL_PASSWORD: local-database-only", self.text)
        self.assertIn("mysql-data:/var/lib/mysql", self.text)

    def test_healthcheck_named_volume_and_bounds(self):
        self.assertIn("mysqladmin ping", self.text)
        self.assertIn("pg_isready", self.text)
        self.assertIn("dev.pangolin.owner: pangolin-framework", self.text)
        for limit in ('restart: "no"', "cpus: 0.5", "pids_limit: 128", "mem_limit: 512m"):
            self.assertIn(limit, self.text)


class DatabaseDsnWiring(unittest.TestCase):
    def test_host_fixture_defaults(self):
        env = verify.database_env({})
        self.assertEqual(env["PANGOLIN_DATABASE_POSTGRES_DSN"], "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable")
        self.assertEqual(env["PANGOLIN_DATABASE_MYSQL_DSN"], "pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts")

    def test_app_dsn_fallback(self):
        env = verify.database_env({"PANGOLIN_M1_APP_DSN": "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"})
        self.assertEqual(env["PANGOLIN_DATABASE_POSTGRES_DSN"], "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable")

    def test_explicit_values_and_port_override_win(self):
        env = verify.database_env({"PANGOLIN_DATABASE_POSTGRES_DSN": "postgres://app@127.0.0.1:1/x?sslmode=disable", "PANGOLIN_M5_MYSQL_PORT": "15599"})
        self.assertEqual(env["PANGOLIN_DATABASE_POSTGRES_DSN"], "postgres://app@127.0.0.1:1/x?sslmode=disable")
        self.assertEqual(env["PANGOLIN_DATABASE_MYSQL_DSN"], "pangolin_database:local-database-only@tcp(127.0.0.1:15599)/pangolin_db_contracts")

    def test_blank_dsn_falls_back_to_fixture(self):
        env = verify.database_env({"PANGOLIN_DATABASE_POSTGRES_DSN": "  ", "PANGOLIN_DATABASE_MYSQL_DSN": ""})
        self.assertEqual(env["PANGOLIN_DATABASE_MYSQL_DSN"], "pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts")

    def test_unresolved_dsn_or_bad_port_fails_the_gate(self):
        with self.assertRaises(ValueError):
            verify.database_env({"PANGOLIN_M1_APP_DSN": "   "})
        with self.assertRaises(ValueError):
            verify.database_env({"PANGOLIN_M5_MYSQL_PORT": "not-a-port"})

    def test_no_root_credentials(self):
        for dsn in verify.database_env({}).values():
            self.assertNotIn("root", dsn.lower())


class IntegrationSeamAndEnforcement(unittest.TestCase):
    def test_unified_integration_packages_and_extra_race_discovery(self):
        for pkg in (
            "./tests/integration/flow",
            "./tests/integration/uow",
            "./tests/integration/isolation",
            "./tests/integration/resilience",
            "./tests/integration/cli",
            "./tests/integration/drills",
            "./tests/integration/realtime",
            "./tests/database",
            "./tests/portability",
        ):
            self.assertIn(pkg, test_runner.INTEGRATION_PACKAGES)
            self.assertTrue((ROOT / pkg.removeprefix("./")).is_dir(), pkg)
        extra = test_runner.integration_tagged_packages(ROOT, exclude=test_runner.INTEGRATION_PACKAGES)
        self.assertIn("./persistence/seed", extra)
        self.assertNotIn("./tests/integration/flow", extra)

    def test_extra_race_discovery_does_not_hide_git_failure(self):
        with mock.patch.object(test_runner.subprocess, "run", return_value=mock.Mock(returncode=1, stderr="git failure")):
            with self.assertRaisesRegex(ValueError, "git failure"):
                test_runner.integration_tagged_packages(ROOT)

    def test_extra_race_runs_ent_from_its_own_module(self):
        packages = test_runner.integration_tagged_packages(ROOT, exclude=test_runner.INTEGRATION_PACKAGES)
        self.assertIn("./persistence/ent", packages)
        commands = dict(test_runner.integration_race_commands(packages, ROOT))
        flags = ["test", "-p=1", "-count=1", "-json", "-race", "-tags=integration"]
        self.assertEqual(commands["race-persistence-ent"], ["go", "-C", "persistence/ent", *flags, "."])
        self.assertNotIn("./persistence/ent", commands["race"])
        self.assertIn("./persistence/seed", commands["race"])
        self.assertIn("./tests/designcorrections", commands["race"])

    def test_extra_race_uses_closest_go_mod_and_keeps_relative_package_paths(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for name in (".", "optional", "optional/nested"):
                module = root / name
                module.mkdir(exist_ok=True)
                (module / "go.mod").touch()
            packages = ["./kernel", "./optional/a", "./optional/b", "./optional/nested/query"]
            commands = dict(test_runner.integration_race_commands(packages, root))
            self.assertEqual(set(commands), {"race", "race-optional", "race-optional-nested"})
            self.assertEqual(commands["race"][-1], "./kernel")
            self.assertEqual(commands["race-optional"][-2:], ["./a", "./b"])
            self.assertEqual(commands["race-optional-nested"][:3], ["go", "-C", "optional/nested"])
            self.assertEqual(commands["race-optional-nested"][-1], "./query")

    def test_required_integration_tests_composition(self):
        self.assertEqual(
            test_runner.required_integration_tests({}),
            [contracts.MODULE + "/tests/integration/flow:TestM1Flow"],
        )
        mapping = {
            "integration_tests": {"case": "pkg:TestCase"},
            "regression_integration_tests": {"db/y": "pkg:TestDbY"},
        }
        self.assertEqual(
            test_runner.required_integration_tests(mapping),
            [contracts.MODULE + "/tests/integration/flow:TestM1Flow", "pkg:TestCase", "pkg:TestDbY"],
        )
        listed = dict(mapping, regression_integration_tests=["pkg:TestDbList"])
        self.assertIn("pkg:TestDbList", test_runner.required_integration_tests(listed))

    def test_integration_collection_requires_exact_passed_cases(self):
        mapping = release_manifest.load_mapping(ROOT)
        required = test_runner.required_integration_tests(mapping)
        target = required[-1]
        package, test = target.rsplit(":", 1)
        events = lambda rows: "\n".join(json.dumps(event) for event in rows)
        missing = [{"Action": "pass", "Package": value.rsplit(":", 1)[0], "Test": value.rsplit(":", 1)[1]} for value in required if value != target]
        self.assertLess(len(missing), len(required))
        with self.assertRaises(ValueError):
            test_runner.validate_tests(events(missing), required)
        skipped = [*missing, {"Action": "skip", "Test": test}]
        with self.assertRaises(ValueError):
            test_runner.validate_tests(events(skipped), required)
        self.assertEqual(
            test_runner.validate_tests(events([*missing, {"Action": "pass", "Package": package, "Test": test}]), required),
            sorted(set(required)),
        )


if __name__ == "__main__":
    unittest.main()
