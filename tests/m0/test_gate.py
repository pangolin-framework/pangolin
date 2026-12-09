"""Baseline contract and engineering guard regressions; these are not A01-A95 runtime tests."""
import copy
from pathlib import Path
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import product_version
import test_runner


class BaselineChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.groups = contracts.load(ROOT / "tests/contract/subtests.json")["groups"]
        cls.profiles = [contracts.load(ROOT / f"tests/contract/profiles/{p}.json") for p in ("tenant-only", "organization-enabled", "replacement-contract")]

    def test_all_named_plans_and_fixture_references(self):
        # The live tree carries the 9-requirement RT appendix (RT-001..RT-009);
        # the exact historical 95/532 plan stays enforced for M6-or-earlier scopes.
        self.assertEqual(contracts.check_data(ROOT), {"groups": 104, "named_subtests": 593, "profiles": 3, "fixture_files": 4})

    def test_release_republish_removes_existing_release_before_create(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text(encoding="utf-8-sig")
        self.assertLess(workflow.index('gh release delete "${TAG_NAME}" --yes'), workflow.index('gh release create "${ARGS[@]}"'))

    def test_product_version_rejects_milestone_and_module_drift(self):
        expected = product_version.read(ROOT)
        self.assertEqual(product_version.check(ROOT), expected)
        paths = ("VERSION", "examples/bookstore/bootstrap/run.go", "tests/fixtures/modules.json", "docs/site/package.json", "docs/site/package-lock.json", "internal/scaffold/cli.go")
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
        for profile_index, ident in [(0, "A92/catalog-removal-blocked"), (0, "A74/unsupported-kind-no-fallback"), (0, "A77/missing-scope"), (0, "A75/direct-application-entry"), (0, "A95/tenant-only-build-independent"), (1, "A01/cycle"), (2, "A88/stale-jwt-cache")]:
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
        contracts.check_imports([{"ImportPath": module + "/kernel/module", "Imports": [module + "/kernel/di"]}, {"ImportPath": module + "/examples/bookstore/application", "Imports": [module + "/persistence/uow", module + "/persistence/database"]}])
        for path, imported in [("examples/bookstore/domain", "net/http"), ("examples/bookstore/domain", "github.com/jackc/pgx/v5"), ("examples/bookstore/application", module + "/persistence/postgres"), ("examples/bookstore/application", module + "/persistence/mysql"), ("examples/bookstore/application", module + "/persistence/sqlite"), ("examples/bookstore/application", "github.com/go-sql-driver/mysql"), ("examples/bookstore/application", "modernc.org/sqlite"), ("kernel/di", module + "/modules/organization/contracts")]:
            with self.subTest(path=path, imported=imported):
                with self.assertRaises(ValueError):
                    contracts.check_imports([{"ImportPath": module + "/" + path, "Imports": [imported]}])

    def test_configuration_retention_and_positive_limits(self):
        profile = contracts.load(ROOT / "deploy/profiles/local.json")
        contracts.check_config(profile)
        for section, key, value in [("uow", "default_timeout", "0s"), ("uow", "cleanup_timeout", "unbounded"), ("worker", "lease", "-1s"), ("worker", "concurrency", 0), ("worker", "jitter_fraction", float("nan")), ("events", "inbox_retention", "1h"), ("idempotency", "result_retention", "1h")]:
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
            'race = execute(["go", "test"',
        )
        for command in expensive:
            with self.subTest(command=command):
                self.assertGreater(source.index(command), coverage)
        verify_source = (ROOT / "scripts/verify.py").read_text(encoding="utf-8-sig")
        cov_fn = verify_source.split("def realtime_coverage_steps", 1)[1].split("def validate_realtime_manifest", 1)[0]
        rel_fn = verify_source.split("def realtime_release_steps", 1)[1].split("def validate_realtime_prepared", 1)[0]
        self.assertNotIn("realtime-db-drop", cov_fn)
        self.assertIn("realtime-db-drop", rel_fn)

    def test_local_ci_stamp_and_prepush_contract(self):
        import local_ci
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            commit = "c" * 40
            ok, _ = local_ci.check_stamp(commit, root=root)
            self.assertFalse(ok)
            # Host-only (--no-docker) stamp must NOT satisfy Linux ext4 pre-push gate.
            local_ci.record_stamp(commit, "fast", docs_verified=False, linux_docker=False, root=root)
            ok, reason = local_ci.check_stamp(commit, root=root)
            self.assertFalse(ok)
            self.assertIn("Linux ext4 Docker", reason)
            # Recording fast with linux_docker=True passes branch push without docs changes,
            # but still blocks docs push and release tag push until those modes pass.
            local_ci.record_stamp(commit, "fast", docs_verified=False, linux_docker=True, root=root)
            ok, _ = local_ci.check_stamp(commit, require_release=False, require_docs=False, root=root)
            self.assertTrue(ok)
            ok, _ = local_ci.check_stamp(commit, require_release=False, require_docs=True, root=root)
            self.assertFalse(ok)
            ok, _ = local_ci.check_stamp(commit, require_release=True, require_docs=True, root=root)
            self.assertFalse(ok)
            # Recording release with docs+linux_docker satisfies all checks.
            local_ci.record_stamp(commit, "release", docs_verified=True, linux_docker=True, root=root)
            ok, _ = local_ci.check_stamp(commit, require_release=True, require_docs=True, root=root)
            self.assertTrue(ok)
            # Identical tree_sha (--no-ff merge commit to main) inherits verified stamp with zero re-runs.
            shared_tree = "e" * 40
            merge_commit = "f" * 40
            different_tree = "1" * 40
            local_ci.record_stamp(commit, "release", docs_verified=True, linux_docker=True, root=root, tree_sha=shared_tree)
            ok, reason = local_ci.check_stamp(merge_commit, require_release=True, require_docs=True, root=root, tree_sha=shared_tree)
            self.assertTrue(ok)
            self.assertIn("identical tree", reason)
            ok, _ = local_ci.check_stamp(merge_commit, require_release=True, require_docs=True, root=root, tree_sha=different_tree)
            self.assertFalse(ok)
            # Atomic gate cache hit/miss and linux_docker enforcement.
            local_ci.record_gate_pass("fuzz", "abc123", linux_docker=False, root=root)
            self.assertTrue(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=False, root=root))
            self.assertFalse(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=True, root=root))
            local_ci.record_gate_pass("fuzz", "abc123", linux_docker=True, root=root)
            self.assertTrue(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=True, root=root))
            # Pure narrative/evidence edits must NOT invalidate go_hash; Go edits MUST invalidate go_hash.
            (root / "pkg").mkdir()
            (root / "docs" / "evidence").mkdir(parents=True)
            (root / "pkg" / "a.go").write_text("package pkg\n", encoding="utf-8")
            (root / "docs" / "evidence" / "v0.5.1.md").write_text("v1\n", encoding="utf-8")
            h1 = local_ci.compute_scope_hashes(root)
            (root / "docs" / "evidence" / "v0.5.1.md").write_text("v2 measured results\n", encoding="utf-8")
            h2 = local_ci.compute_scope_hashes(root)
            self.assertEqual(h1["go_hash"], h2["go_hash"])
            self.assertNotEqual(h1["tree_sha"], h2["tree_sha"])
            self.assertNotEqual(h1["docs_hash"], h2["docs_hash"])
            (root / "pkg" / "a.go").write_text("package pkg\n// changed\n", encoding="utf-8")
            h3 = local_ci.compute_scope_hashes(root)
            self.assertNotEqual(h2["go_hash"], h3["go_hash"])
            # Non-main branch push is allowed without a stamp; main branch push without a stamp is blocked.
            import io
            from unittest import mock
            unstamped = "d" * 40
            with mock.patch("sys.stdin", io.StringIO(f"refs/heads/develop {unstamped} refs/heads/develop {'0'*40}\n")), \
                 mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=root), 0)
            with mock.patch("sys.stdin", io.StringIO(f"refs/heads/main {unstamped} refs/heads/main {'0'*40}\n")), \
                 mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]), \
                 mock.patch.object(local_ci, "_git", return_value=unstamped), \
                 mock.patch.object(local_ci, "_git_tree_sha", return_value=None):
                self.assertEqual(local_ci._verify_prepush_stdin(root=root), 1)
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.5.1 {merge_commit} refs/tags/v0.5.1 {'0'*40}\n")), \
                 mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]), \
                 mock.patch.object(local_ci, "_git", return_value=merge_commit), \
                 mock.patch.object(local_ci, "_git_tree_sha", return_value=shared_tree), \
                 mock.patch.object(local_ci.check_release_versions, "get_remote_branch_commit", return_value=merge_commit), \
                 mock.patch.object(local_ci.check_release_versions, "list_remote_tag_commits", return_value={}), \
                 mock.patch.object(local_ci.check_release_versions, "is_ancestor", return_value=True), \
                 mock.patch.object(local_ci.check_release_versions, "check_release_tags", return_value=([], [])):
                self.assertEqual(local_ci._verify_prepush_stdin(root=root), 0)
        # Single-pass -race + atomic coverage: integration_tagged_packages returns only extra tagged dirs.
        extra = test_runner.integration_tagged_packages(ROOT, exclude={"./tests/m1", "./tests/m2", "./tests/m3", "./tests/m4", "./tests/m5", "./tests/m6", "./tests/m7", "./tests/database", "./tests/portability"})
        self.assertIn("./persistence/seed", extra)
        self.assertNotIn("./tests/m1", extra)
        self.assertTrue((ROOT / ".githooks/pre-push").is_file())
        self.assertTrue((ROOT / ".github/copilot-instructions.md").is_file())
        # --pkg with --only go-linux-ci (and --mode ci --pkg without --only) MUST forward pkgs to run_docker_ci
        # and MUST NOT record a full go-linux-ci gate cache stamp.
        from unittest import mock as _mock
        for argv in (
            ["--mode", "ci", "--only", "go-linux-ci", "--pkg", "./tests/portability"],
            ["--mode", "ci", "--pkg", "./tests/portability"],
        ):
            with _mock.patch.object(local_ci, "compute_scope_hashes", return_value={"tree_sha": "a" * 40, "go_hash": "b" * 40, "docs_hash": "c" * 40}), \
                 _mock.patch.object(local_ci, "run_docker_ci") as m_ci, \
                 _mock.patch.object(local_ci, "record_gate_pass") as m_rec:
                self.assertEqual(local_ci.main(argv), 0)
                m_ci.assert_called_once()
                self.assertEqual(m_ci.call_args.kwargs.get("pkgs"), ["./tests/portability"])
                m_rec.assert_not_called()

    def test_same_commit_logs_and_required_commands_are_enforced(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            path = Path(directory)
            self.assertTrue(path.resolve().is_relative_to((ROOT / ".cache").resolve()))
            names = ["unit.out", "integration.out", "e2e.out", "merged.out", "coverage.json", "coverage.html", "go-list.json", "exclusions.json", "dependencies.json", "00.log"]
            for name in names:
                (path / name).write_text("fixture execution log\n", encoding="utf-8")
            artifacts = {name: contracts.digest(path / name) for name in names}
            hashed = artifacts["00.log"]
            cmd_names = ("inventory", "build", "vet", "go-module-verify", "unit", "m0-regression", "m1-regression", "integration", "e2e", "coverage", "generation", "race")
            commands = [{"name": name, "exit_code": 0, "log": "00.log", "sha256": hashed} for name in cmd_names]
            e2e = {k: True for k in ("producer_consumer_processes", "signed_jwt", "commit_before_2xx", "cross_tenant_rejected", "crash_after_broker_ack")}
            e2e.update(outbox_attempts=2, inbox_processed=1)
            report = {
                "commit": "a" * 40,
                "baseline": "v1.3",
                "platform": {"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "1"},
                "working_tree_dirty": False,
                "status": "passed",
                "commands": commands,
                "e2e": e2e,
                "artifacts": artifacts,
                "tests": list(contracts.load(ROOT / "tests/contract/m1.json")["go_tests"].values()),
            }
            test_runner.validate_report(report, "a" * 40, path)
            changes = {
                "wrong-commit": lambda r: r.update(commit="b" * 40),
                "dirty": lambda r: r.update(working_tree_dirty=True),
                "no-artifacts": lambda r: r.update(artifacts={}),
                "missing-cgo-on-linux": lambda r: r["platform"].update(CGO_ENABLED="0"),
                "missing-race-command": lambda r: r["commands"].pop(),
                "missing-build": lambda r: r["commands"].pop(1),
                "failed-command": lambda r: r["commands"][0].update(exit_code=1),
                "log-tamper": lambda r: r["artifacts"].update({"00.log": "0" * 64}),
                "command-hash-tamper": lambda r: r["commands"][0].update(sha256="0" * 64),
                "path-traversal": lambda r: r["artifacts"].update({"../00.log": hashed}),
            }
            for name, change in changes.items():
                with self.subTest(name=name):
                    edited = copy.deepcopy(report)
                    change(edited)
                    with self.assertRaises(ValueError):
                        test_runner.validate_report(edited, "a" * 40, path)

    def test_dynamic_submodule_discovery_and_release_tag_gate(self):
        import io
        import subprocess
        from unittest import mock
        import check_release_versions
        import local_ci

        # 1. Real repo dynamic discovery finds every publishable nested Go sub-module and excludes example.com demos.
        real_submods = [s.rel_dir for s in check_release_versions.discover_publishable_submodules(ROOT)]
        self.assertEqual(
            real_submods,
            ["modules/identity/oidc", "persistence/bob", "platform/blob/s3", "platform/cache/redis"],
        )

        # 2. Isolated real git repo + bare remote proves ZERO hardcoding: brand-new sub-modules are auto-enforced.
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            base = Path(tmp)
            remote_dir = base / "remote.git"
            repo = base / "repo"
            repo.mkdir()
            subprocess.run(["git", "init", "--bare", str(remote_dir)], check=True, capture_output=True)
            subprocess.run(["git", "init", "-b", "main"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "config", "user.email", "test@example.com"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "config", "user.name", "Test"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "remote", "add", "origin", str(remote_dir)], cwd=repo, check=True, capture_output=True)

            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n", encoding="utf-8")
            (repo / "modules" / "brandnew").mkdir(parents=True)
            (repo / "modules" / "brandnew" / "go.mod").write_text(
                "module example.org/fw/modules/brandnew\n\ngo 1.27.0\n\nrequire example.org/fw v0.6.0\n",
                encoding="utf-8",
            )
            (repo / "examples" / "demo").mkdir(parents=True)
            (repo / "examples" / "demo" / "go.mod").write_text(
                "module example.com/demo\n\ngo 1.27.0\n\nrequire example.org/fw v0.6.0\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "commit", "-m", "v0.6.0 base"], cwd=repo, check=True, capture_output=True)
            c1 = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()

            # Stale sub-module require on stable 0.7.0 MUST fail closed.
            errs = check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo)
            self.assertTrue(any("modules/brandnew/go.mod" in e and "v0.6.0" in e for e in errs), errs)

            # Fix require to v0.7.0 and commit c2.
            (repo / "modules" / "brandnew" / "go.mod").write_text(
                "module example.org/fw/modules/brandnew\n\ngo 1.27.0\n\nrequire example.org/fw v0.7.0\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "commit", "-m", "release v0.7.0"], cwd=repo, check=True, capture_output=True)
            c2 = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()
            t2 = subprocess.check_output(["git", "rev-parse", "HEAD^{tree}"], cwd=repo, text=True).strip()
            self.assertEqual(check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo), [])

            # Record valid release stamp on c2.
            local_ci.record_stamp(c2, "release", docs_verified=True, linux_docker=True, root=repo, tree_sha=t2)
            subprocess.run(["git", "tag", "-a", "v0.7.0", c2, "-m", "v0.7.0"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "tag", "-a", "modules/brandnew/v0.7.0", c2, "-m", "sub"], cwd=repo, check=True, capture_output=True)
            subprocess.run(["git", "tag", "-a", "modules/brandnew/v0.7.0-wrong", c1, "-m", "wrong"], cwd=repo, check=True, capture_output=True)
            tag_root = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.7.0"], cwd=repo, text=True).strip()
            tag_sub = subprocess.check_output(["git", "rev-parse", "refs/tags/modules/brandnew/v0.7.0"], cwd=repo, text=True).strip()
            tag_wrong = subprocess.check_output(["git", "rev-parse", "refs/tags/modules/brandnew/v0.7.0-wrong"], cwd=repo, text=True).strip()

            # Hard Lock 2: Pushing `main` AND any release tag in the SAME push MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/heads/main {c2} refs/heads/main {'0'*40}\n"
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"
                ),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 3: Pushing release tags BEFORE `main` is on remote origin MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"
                ),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Stage 1: Push `main` alone first (passes pre-push, lands c2 on origin/main).
            with mock.patch(
                "sys.stdin",
                io.StringIO(f"refs/heads/main {c2} refs/heads/main {'0'*40}\n"),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "main"], cwd=repo, check=True, capture_output=True)

            # Pre-push root v0.7.0 ALONE before sub-module tag exists on remote MUST be blocked!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n")), \
                 mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Pre-push root v0.7.0 with sub-module tag pointing to DIFFERENT commit c1 MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_wrong} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"
                ),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Pre-push typo sub-module tag MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/typo/v0.7.0 {tag_sub} refs/tags/modules/typo/v0.7.0 {'0'*40}\n"
                ),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 4: Pushing >3 tags together with a root release tag MUST be blocked (GitHub 3-tag trigger limit)!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"
                    f"refs/tags/extra1 {tag_sub} refs/tags/extra1 {'0'*40}\n"
                    f"refs/tags/extra2 {tag_sub} refs/tags/extra2 {'0'*40}\n"
                ),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Stage 2a: Push sub-module tag(s) first (local v0.7.0 matches c2, c2 is on origin/main) -> PASSES!
            with mock.patch(
                "sys.stdin",
                io.StringIO(f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0'*40}\n"),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "modules/brandnew/v0.7.0"], cwd=repo, check=True, capture_output=True)

            # Stage 2b: Push root v0.7.0 alone after all sub-module tags are already on remote -> PASSES!
            with mock.patch(
                "sys.stdin",
                io.StringIO(f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0'*40}\n"),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "v0.7.0"], cwd=repo, check=True, capture_output=True)

            # Hard Lock 1a: Deleting an existing release tag (root or sub-module) MUST be blocked!
            for del_ref in ("refs/tags/v0.7.0", "refs/tags/modules/brandnew/v0.7.0"):
                with mock.patch(
                    "sys.stdin",
                    io.StringIO(f"(delete) {'0'*40} {del_ref} {tag_root}\n"),
                ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                    self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 1b/1c: Moving/overwriting an existing remote release tag MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(f"refs/tags/v0.7.0 {c1} refs/tags/v0.7.0 {tag_root}\n"),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)
            with mock.patch(
                "sys.stdin",
                io.StringIO(f"refs/tags/v0.7.0 {c1} refs/tags/v0.7.0 {'0'*40}\n"),
            ), mock.patch.object(local_ci, "_changed_files_since_upstream", return_value=[]):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Remote verification against bare origin confirms root + all discovered sub-modules match c2.
            r_errs2, discovered = check_release_versions.check_release_tags("v0.7.0", root=repo, check_remote="origin")
            self.assertEqual(r_errs2, [])
            self.assertEqual([s.rel_dir for s in discovered], ["modules/brandnew"])

            # Verify retract directive in go.mod is handled cleanly without tripping version checks.
            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n\nretract v0.7.0\n", encoding="utf-8")
            self.assertEqual(check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo), [])

            # Mismatched directory/module declaration under root module path MUST fail closed!
            (repo / "modules" / "wrongdir").mkdir(parents=True)
            (repo / "modules" / "wrongdir" / "go.mod").write_text(
                "module example.org/fw/modules/otherdir\n\ngo 1.27.0\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "modules/wrongdir/go.mod"], cwd=repo, check=True, capture_output=True)
            with self.assertRaises(ValueError):
                check_release_versions.discover_publishable_submodules(root=repo)


if __name__ == "__main__":
    unittest.main()
