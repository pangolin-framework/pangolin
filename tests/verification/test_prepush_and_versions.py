"""Fast pre-push release-safety guard, dynamic Go multi-module tag checks, and optional local_ci cache tests."""
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import check_release_versions
import contracts
import local_ci


class PrePushAndReleaseFlowTests(unittest.TestCase):
    def test_release_republish_removes_existing_release_before_create(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text(encoding="utf-8-sig")
        self.assertLess(workflow.index('gh release delete "${TAG_NAME}" --yes'), workflow.index('gh release create "${ARGS[@]}"'))

    def test_docs_watch_prefixes_exclude_evidence_and_release_notes(self):
        self.assertFalse(local_ci.docs_changed(["docs/evidence/v0.7.1.md", "docs/release-notes/0.7.1.md", "docs/guides/development.md"]))
        self.assertTrue(local_ci.docs_changed(["docs/site/docs/intro.md"]))
        self.assertTrue(local_ci.docs_changed(["examples/basics/main.go"]))
        self.assertTrue(check_release_versions.is_excluded("docs/evidence/review-8aa3c5b.md", ["0.7.1"]))
        self.assertTrue(check_release_versions.is_excluded("docs/evidence/nested-uow-dev.md", ["0.8.5"]))
        self.assertTrue(check_release_versions.is_excluded("docs/evidence/oidcserver-feasibility.md", ["0.8.5"]))
        self.assertTrue(check_release_versions.is_excluded("docs/evidence/oidcserver-implementation.md", ["0.8.5"]))
        self.assertFalse(check_release_versions.is_excluded("docs/evidence/v0.8.0.md", ["0.7.1"]))
        self.assertFalse(check_release_versions.is_excluded("docs/evidence/v0.9.0.md", ["0.8.5"]))

    def test_prepush_allows_branch_and_main_without_local_docker_stamp(self):
        """Non-protected branches pass immediately without a local Docker stamp; heavy CI runs in GitHub Actions."""
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            unstamped = "d" * 40
            for ref in ("refs/heads/develop", "refs/heads/feat/demo", "refs/heads/hotfix/v1.0.1"):
                with self.subTest(ref=ref), mock.patch("sys.stdin", io.StringIO(f"{ref} {unstamped} {ref} {'0' * 40}\n")):
                    self.assertEqual(local_ci._verify_prepush_stdin(root=root), 0)

    def test_optional_local_ci_stamp_and_atomic_gate_cache(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            commit = "c" * 40
            ok, _ = local_ci.check_stamp(commit, root=root)
            self.assertFalse(ok)
            local_ci.record_stamp(commit, "fast", docs_verified=False, linux_docker=False, root=root)
            ok, reason = local_ci.check_stamp(commit, root=root)
            self.assertFalse(ok)
            self.assertIn("Linux ext4 Docker", reason)
            local_ci.record_stamp(commit, "fast", docs_verified=False, linux_docker=True, root=root)
            ok, _ = local_ci.check_stamp(commit, require_release=False, require_docs=False, root=root)
            self.assertTrue(ok)
            ok, _ = local_ci.check_stamp(commit, require_release=False, require_docs=True, root=root)
            self.assertFalse(ok)
            local_ci.record_stamp(commit, "release", docs_verified=True, linux_docker=True, root=root)
            ok, _ = local_ci.check_stamp(commit, require_release=True, require_docs=True, root=root)
            self.assertTrue(ok)
            shared_tree = "e" * 40
            merge_commit = "f" * 40
            different_tree = "1" * 40
            local_ci.record_stamp(commit, "release", docs_verified=True, linux_docker=True, root=root, tree_sha=shared_tree)
            ok, reason = local_ci.check_stamp(merge_commit, require_release=True, require_docs=True, root=root, tree_sha=shared_tree)
            self.assertTrue(ok)
            self.assertIn("identical tree", reason)
            ok, _ = local_ci.check_stamp(merge_commit, require_release=True, require_docs=True, root=root, tree_sha=different_tree)
            self.assertFalse(ok)
            local_ci.record_gate_pass("fuzz", "abc123", linux_docker=False, root=root)
            self.assertTrue(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=False, root=root))
            self.assertFalse(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=True, root=root))
            local_ci.record_gate_pass("fuzz", "abc123", linux_docker=True, root=root)
            self.assertTrue(local_ci.is_gate_cached("fuzz", "abc123", require_linux_docker=True, root=root))
            # Pure evidence edits must NOT invalidate go_hash; Go edits MUST invalidate go_hash.
            (root / "pkg").mkdir()
            (root / "docs" / "evidence").mkdir(parents=True)
            (root / "pkg" / "a.go").write_text("package pkg\n", encoding="utf-8")
            (root / "docs" / "evidence" / "v0.7.1.md").write_text("v1\n", encoding="utf-8")
            h1 = local_ci.compute_scope_hashes(root)
            (root / "docs" / "evidence" / "v0.7.1.md").write_text("v2 measured results\n", encoding="utf-8")
            h2 = local_ci.compute_scope_hashes(root)
            self.assertEqual(h1["go_hash"], h2["go_hash"])
            self.assertNotEqual(h1["tree_sha"], h2["tree_sha"])
            self.assertEqual(h1["docs_hash"], h2["docs_hash"])
            (root / "pkg" / "a.go").write_text("package pkg\n// changed\n", encoding="utf-8")
            h3 = local_ci.compute_scope_hashes(root)
            self.assertNotEqual(h2["go_hash"], h3["go_hash"])
        self.assertTrue((ROOT / ".githooks/pre-push").is_file())
        self.assertTrue((ROOT / ".github/copilot-instructions.md").is_file())
        # --pkg with --only go-linux-ci or --mode ci forwards pkgs and skips full gate cache stamp.
        for argv in (
            ["--mode", "ci", "--only", "go-linux-ci", "--pkg", "./tests/portability"],
            ["--mode", "ci", "--pkg", "./tests/portability"],
        ):
            with mock.patch.object(local_ci, "compute_scope_hashes", return_value={"tree_sha": "a" * 40, "go_hash": "b" * 40, "docs_hash": "c" * 40}), \
                 mock.patch.object(local_ci, "run_docker_ci") as m_ci, \
                 mock.patch.object(local_ci, "record_gate_pass") as m_rec:
                self.assertEqual(local_ci.main(argv), 0)
                m_ci.assert_called_once()
                self.assertEqual(m_ci.call_args.kwargs.get("pkgs"), ["./tests/portability"])
                m_rec.assert_not_called()

    def test_dynamic_submodule_discovery_and_release_tag_hard_locks(self):
        real_submods = [s.rel_dir for s in check_release_versions.discover_publishable_submodules(ROOT)]
        self.assertEqual(
            real_submods,
            ["modules/ai/openai", "modules/identity/oidc", "modules/mcp", "modules/oidcserver", "persistence/bob", "persistence/ent", "platform/blob/s3", "platform/cache/redis", "platform/mail/gomail", "platform/tabular/excel"],
        )
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            base = Path(tmp)
            remote_dir = base / "remote.git"
            repo = base / "repo"
            repo.mkdir()
            subprocess.run(["git", "init", "--bare", str(remote_dir)], check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "init", "-b", "main"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "config", "user.email", "test@example.com"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "config", "user.name", "Test"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "remote", "add", "origin", str(remote_dir)], cwd=repo, check=True, capture_output=True, env=os.environ.copy())

            (repo / "VERSION").write_text("0.6.0\n", encoding="utf-8")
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
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "commit", "-m", "v0.6.0 base"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            c1 = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True, env=os.environ.copy()).strip()

            errs = check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo)
            self.assertTrue(any("modules/brandnew/go.mod" in e and "v0.6.0" in e for e in errs), errs)

            (repo / "VERSION").write_text("0.7.0\n", encoding="utf-8")
            (repo / "modules" / "brandnew" / "go.mod").write_text(
                "module example.org/fw/modules/brandnew\n\ngo 1.27.0\n\nrequire example.org/fw v0.7.0\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "commit", "-m", "release v0.7.0"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            c2 = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True, env=os.environ.copy()).strip()
            self.assertEqual(check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo), [])

            subprocess.run(["git", "tag", "-a", "v0.7.0", c2, "-m", "v0.7.0"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "tag", "-a", "modules/brandnew/v0.7.0", c2, "-m", "sub"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "tag", "-a", "modules/brandnew/v0.7.0-wrong", c1, "-m", "wrong"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            subprocess.run(["git", "tag", "-a", "v0.9.9", c2, "-m", "version mismatch"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            tag_root = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.7.0"], cwd=repo, text=True, env=os.environ.copy()).strip()
            tag_sub = subprocess.check_output(["git", "rev-parse", "refs/tags/modules/brandnew/v0.7.0"], cwd=repo, text=True, env=os.environ.copy()).strip()
            tag_wrong = subprocess.check_output(["git", "rev-parse", "refs/tags/modules/brandnew/v0.7.0-wrong"], cwd=repo, text=True, env=os.environ.copy()).strip()
            tag_mismatch = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.9.9"], cwd=repo, text=True, env=os.environ.copy()).strip()

            # Hard Lock 2: Mixing `main` and release tags in the same push MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/heads/main {c2} refs/heads/main {'0' * 40}\n"
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n"
                ),
            ):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 3: Pushing release tags BEFORE `main` is on remote origin MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n"
                ),
            ):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Stage 1: Push `main` alone passes WITHOUT any local Docker stamp!
            with mock.patch("sys.stdin", io.StringIO(f"refs/heads/main {c2} refs/heads/main {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "main"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())

            # Static VERSION check rejects a tag that contradicts VERSION at target_commit!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.9.9 {tag_mismatch} refs/tags/v0.9.9 {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Root v0.7.0 alone before sub-module tag exists on remote MUST be blocked!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Root v0.7.0 with sub-module tag on DIFFERENT commit c1 MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_wrong} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n"
                ),
            ):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Typo sub-module tag MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/typo/v0.7.0 {tag_sub} refs/tags/modules/typo/v0.7.0 {'0' * 40}\n"
                ),
            ):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 4: Pushing >3 tags together with a root release tag MUST be blocked!
            with mock.patch(
                "sys.stdin",
                io.StringIO(
                    f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n"
                    f"refs/tags/extra1 {tag_sub} refs/tags/extra1 {'0' * 40}\n"
                    f"refs/tags/extra2 {tag_sub} refs/tags/extra2 {'0' * 40}\n"
                ),
            ):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Stage 2a: Push sub-module tag(s) first (no local Docker stamp needed!) -> PASSES!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/modules/brandnew/v0.7.0 {tag_sub} refs/tags/modules/brandnew/v0.7.0 {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "modules/brandnew/v0.7.0"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())

            # Stage 2b: Push root v0.7.0 alone after all sub-module tags are on remote -> PASSES!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.7.0 {tag_root} refs/tags/v0.7.0 {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 0)
            subprocess.run(["git", "push", "origin", "v0.7.0"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())

            # Hard Lock 1a: Deleting an existing release tag MUST be blocked!
            for del_ref in ("refs/tags/v0.7.0", "refs/tags/modules/brandnew/v0.7.0"):
                with mock.patch("sys.stdin", io.StringIO(f"(delete) {'0' * 40} {del_ref} {tag_root}\n")):
                    self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Hard Lock 1b/1c: Moving/overwriting an existing remote release tag MUST be blocked!
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.7.0 {c1} refs/tags/v0.7.0 {tag_root}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)
            with mock.patch("sys.stdin", io.StringIO(f"refs/tags/v0.7.0 {c1} refs/tags/v0.7.0 {'0' * 40}\n")):
                self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)

            # Remote verification confirms root + all discovered sub-modules match c2.
            r_errs2, discovered = check_release_versions.check_release_tags("v0.7.0", root=repo, check_remote="origin")
            self.assertEqual(r_errs2, [])
            self.assertEqual([s.rel_dir for s in discovered], ["modules/brandnew"])

            # Verify retract directive in go.mod is handled cleanly.
            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n\nretract v0.7.0\n", encoding="utf-8")
            self.assertEqual(check_release_versions.check_submodule_go_mod_versions("0.7.0", root=repo), [])

            # Mismatched directory/module declaration under root module path MUST fail closed!
            (repo / "modules" / "wrongdir").mkdir(parents=True)
            (repo / "modules" / "wrongdir" / "go.mod").write_text("module example.org/fw/modules/otherdir\n\ngo 1.27.0\n", encoding="utf-8")
            subprocess.run(["git", "add", "modules/wrongdir/go.mod"], cwd=repo, check=True, capture_output=True, env=os.environ.copy())
            with self.assertRaises(ValueError):
                check_release_versions.discover_publishable_submodules(root=repo)

    def test_ci_workflow_runs_check_release_versions(self):
        ci_workflow = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8-sig")
        self.assertIn("python3 scripts/check_release_versions.py", ci_workflow)

    def test_untracked_file_and_prepush_commit_stale_dev_marker_blocked(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            base = Path(tmp)
            remote_dir = base / "remote.git"
            repo = base / "repo"
            repo.mkdir()
            env = os.environ.copy()
            subprocess.run(["git", "init", "--bare", str(remote_dir)], check=True, capture_output=True, env=env)
            subprocess.run(["git", "init", "-b", "main"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "config", "user.email", "test@example.com"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "config", "user.name", "Test"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "remote", "add", "origin", str(remote_dir)], cwd=repo, check=True, capture_output=True, env=env)

            (repo / "VERSION").write_text("0.7.0\n", encoding="utf-8")
            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n", encoding="utf-8")
            (repo / "modules" / "brandnew").mkdir(parents=True)
            (repo / "modules" / "brandnew" / "go.mod").write_text(
                "module example.org/fw/modules/brandnew\n\ngo 1.27.0\n\nrequire example.org/fw v0.7.0\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "commit", "-m", "clean base"], cwd=repo, check=True, capture_output=True, env=env)

            # Untracked evidence file containing stale prerelease marker MUST be caught before git add!
            evidence_file = repo / "docs" / "evidence" / "v0.7.0.md"
            evidence_file.parent.mkdir(parents=True)
            evidence_file.write_text("# v0.7.0\n\nchecked 0.7.0-dev leftovers\n", encoding="utf-8")
            violations, _, _, _, _ = check_release_versions.check_version_consistency(root=repo)
            self.assertTrue(
                any("docs/evidence/v0.7.0.md:3:" in v and "0.7.0-dev" in v for v in violations),
                violations,
            )

            # Commit the bad evidence file, push main, then clean the working tree.
            subprocess.run(["git", "add", "docs/evidence/v0.7.0.md"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "commit", "-m", "bad evidence"], cwd=repo, check=True, capture_output=True, env=env)
            bad_commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True, env=env).strip()
            subprocess.run(["git", "push", "origin", "main"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "tag", "-a", "v0.7.0", bad_commit, "-m", "v0.7.0"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "tag", "-a", "modules/brandnew/v0.7.0", bad_commit, "-m", "sub"], cwd=repo, check=True, capture_output=True, env=env)
            tag_root = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.7.0"], cwd=repo, text=True, env=env).strip()
            tag_sub = subprocess.check_output(["git", "rev-parse", "refs/tags/modules/brandnew/v0.7.0"], cwd=repo, text=True, env=env).strip()

            # Modify working tree to look clean; pre-push MUST still inspect target_commit and reject BOTH tags!
            evidence_file.write_text("# v0.7.0\n\nzero leftover dev markers\n", encoding="utf-8")
            for ref, sha in (
                (f"refs/tags/modules/brandnew/v0.7.0", tag_sub),
                (f"refs/tags/v0.7.0", tag_root),
            ):
                stderr = io.StringIO()
                with mock.patch("sys.stdin", io.StringIO(f"{ref} {sha} {ref} {'0' * 40}\n")), \
                     mock.patch("sys.stderr", stderr):
                    self.assertEqual(local_ci._verify_prepush_stdin(root=repo, remote="origin"), 1)
                self.assertIn("0.7.0-dev", stderr.getvalue())

    def test_workflows_and_rulesets_enforce_rc_and_pages_isolation(self):
        ci_wf = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8-sig")
        docs_wf = (ROOT / ".github/workflows/docs.yml").read_text(encoding="utf-8-sig")
        rel_wf = (ROOT / ".github/workflows/release.yml").read_text(encoding="utf-8-sig")

        self.assertIn("branches: [main, rc, develop, 'hotfix/**', 'candidate/**']", ci_wf)
        self.assertIn("branches: [main, rc, develop]", ci_wf)
        self.assertIn("branches: [main, rc, develop, 'hotfix/**', 'candidate/**']", docs_wf)
        self.assertIn("branches: [main, rc, develop]", docs_wf)
        docs_pages_guard = (
            "if: (github.event_name == 'release' && !github.event.release.prerelease) "
            "|| (github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main')"
        )
        self.assertEqual(docs_wf.count(docs_pages_guard), 2)

        self.assertIn("outputs:\n      is_prerelease: ${{ steps.verify.outputs.is_prerelease }}", rel_wf)
        self.assertIn("^v[0-9]+\\.[0-9]+\\.[0-9]+-rc\\.[1-9][0-9]*$", rel_wf)
        self.assertIn('TARGET_BRANCH="rc"', rel_wf)
        self.assertIn('[ "${TAG_NAME}" != "v${VERSION}" ]', rel_wf)
        self.assertEqual(rel_wf.count("if: needs.release.outputs.is_prerelease != 'true'"), 2)

        branch_ruleset = json.loads((ROOT / "deploy/rulesets/branches-protection.json").read_text(encoding="utf-8"))
        self.assertEqual(branch_ruleset["target"], "branch")
        self.assertEqual(branch_ruleset["enforcement"], "active")
        self.assertEqual(branch_ruleset["bypass_actors"], [])
        self.assertEqual(
            branch_ruleset["conditions"]["ref_name"]["include"],
            ["refs/heads/main", "refs/heads/rc", "refs/heads/develop"],
        )
        self.assertEqual([r["type"] for r in branch_ruleset["rules"]], ["deletion", "non_fast_forward"])

        tag_ruleset = json.loads((ROOT / "deploy/rulesets/tags-immutable.json").read_text(encoding="utf-8"))
        self.assertEqual(tag_ruleset["target"], "tag")
        self.assertEqual(tag_ruleset["enforcement"], "active")
        self.assertEqual(tag_ruleset["bypass_actors"], [])
        self.assertEqual(tag_ruleset["conditions"]["ref_name"]["include"], ["refs/tags/v*", "refs/tags/*/v*"])
        self.assertEqual([r["type"] for r in tag_ruleset["rules"]], ["deletion", "update", "non_fast_forward"])

    def test_rc_version_checks_enforce_submodules_and_reject_dev_leftovers(self):
        self.assertEqual(check_release_versions.classify_version("1.0.0"), "stable")
        self.assertEqual(check_release_versions.classify_version("v1.0.0-rc.1"), "rc")
        self.assertEqual(check_release_versions.classify_version("1.0.0-rc.0"), "prerelease-other")
        self.assertEqual(check_release_versions.classify_version("0.12.0-dev"), "dev")
        self.assertEqual(check_release_versions.classify_version("1.0.0-alpha.1"), "prerelease-other")
        self.assertEqual(check_release_versions.classify_version("not-semver"), "invalid")

        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            repo = Path(tmp) / "repo"
            repo.mkdir()
            env = os.environ.copy()
            subprocess.run(["git", "init", "-b", "main"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "config", "user.email", "test@example.com"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "config", "user.name", "Test"], cwd=repo, check=True, capture_output=True, env=env)

            (repo / "VERSION").write_text("1.0.0-rc.1\n", encoding="utf-8")
            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n", encoding="utf-8")
            (repo / "modules" / "sub").mkdir(parents=True)
            (repo / "modules" / "sub" / "go.mod").write_text(
                "module example.org/fw/modules/sub\n\ngo 1.27.0\n\nrequire example.org/fw v0.11.1\n",
                encoding="utf-8",
            )
            (repo / "docs" / "site").mkdir(parents=True)
            (repo / "docs" / "site" / "versions.json").write_text('["0.11.1", "0.10.0"]\n', encoding="utf-8")
            (repo / "README.md").write_text(
                "Install `github.com/pangolin-framework/pangolin@v0.11.1`\n"
                "Leftover 1.0.0-dev marker\n",
                encoding="utf-8",
            )
            (repo / "docs" / "guide.md").write_text(
                "Old `github.com/pangolin-framework/pangolin@v0.10.0`\n",
                encoding="utf-8",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, capture_output=True, env=env)
            subprocess.run(["git", "commit", "-m", "rc1"], cwd=repo, check=True, capture_output=True, env=env)

            violations, _, product_version, _, _ = check_release_versions.check_version_consistency(root=repo)
            self.assertEqual(product_version, "1.0.0-rc.1")
            self.assertTrue(
                any("modules/sub/go.mod" in v and "expected v1.0.0-rc.1 for RC release 1.0.0-rc.1" in v for v in violations),
                violations,
            )
            self.assertTrue(
                any("README.md:2:" in v and "1.0.0-dev" in v for v in violations),
                violations,
            )
            self.assertTrue(
                any("docs/guide.md:1:" in v and "0.10.0" in v for v in violations),
                violations,
            )
            self.assertFalse(any("README.md" in v and "0.11.1" in v for v in violations), violations)

            (repo / "modules" / "sub" / "go.mod").write_text(
                "module example.org/fw/modules/sub\n\ngo 1.27.0\n\nrequire example.org/fw v1.0.0-rc.1\n",
                encoding="utf-8",
            )
            (repo / "README.md").write_text(
                "Install `github.com/pangolin-framework/pangolin@v0.11.1`\n",
                encoding="utf-8",
            )
            (repo / "docs" / "guide.md").write_text(
                "Latest stable `github.com/pangolin-framework/pangolin@v0.11.1`\n",
                encoding="utf-8",
            )
            violations, _, _, _, _ = check_release_versions.check_version_consistency(root=repo)
            self.assertEqual(violations, [])

    def test_prepush_branch_flow_and_dual_track_rc_and_hotfix_locks(self):
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            base = Path(tmp)
            remote_dir = base / "remote.git"
            repo = base / "repo"
            repo.mkdir()
            env = check_release_versions._git_subprocess_env()

            def git(*args):
                return subprocess.run(
                    ["git", *args], cwd=repo, check=True, capture_output=True, text=True, encoding="utf-8", env=env
                ).stdout.strip()

            def set_version(ver: str):
                (repo / "VERSION").write_text(f"{ver}\n", encoding="utf-8")
                (repo / "modules" / "sub" / "go.mod").write_text(
                    f"module example.org/fw/modules/sub\n\ngo 1.27.0\n\nrequire example.org/fw v{ver}\n",
                    encoding="utf-8",
                )

            def prepush(stdin_text: str) -> tuple[int, str]:
                stderr = io.StringIO()
                with mock.patch("sys.stdin", io.StringIO(stdin_text)), mock.patch("sys.stderr", stderr):
                    code = local_ci._verify_prepush_stdin(root=repo, remote="origin")
                return code, stderr.getvalue()

            subprocess.run(["git", "init", "--bare", str(remote_dir)], check=True, capture_output=True, env=env)
            git("init", "-b", "main")
            git("config", "user.email", "test@example.com")
            git("config", "user.name", "Test")
            git("remote", "add", "origin", str(remote_dir))

            (repo / "go.mod").write_text("module example.org/fw\n\ngo 1.27.0\n", encoding="utf-8")
            (repo / "modules" / "sub").mkdir(parents=True)
            set_version("0.11.0")
            git("add", "-A")
            git("commit", "-m", "release v0.11.0")
            c_base = git("rev-parse", "HEAD")

            # Initial push of main, rc, and develop.
            code, _ = prepush(f"refs/heads/main {c_base} refs/heads/main {'0' * 40}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "main")
            git("branch", "rc", c_base)
            git("push", "origin", "rc")
            git("checkout", "-b", "develop", c_base)
            set_version("1.0.0-dev")
            (repo / "feature.txt").write_text("v1 feature\n", encoding="utf-8")
            git("add", "-A")
            git("commit", "-m", "feat: v1.0.0 work")
            c_dev = git("rev-parse", "HEAD")
            git("push", "origin", "develop")

            # 1. Pushing -dev to rc must be blocked.
            code, err = prepush(f"refs/heads/develop {c_dev} refs/heads/rc {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("1.0.0-dev", err)

            # 2. Cut 1.0.0-rc.1 on rc -> push rc passes; tags before rc push or mixed with rc blocked.
            git("checkout", "rc")
            git("merge", "--no-ff", "develop", "-m", "rc(v1.0.0-rc.1): open release candidate", "-m", "- Promote v1.0.0 features for release candidate verification.")
            set_version("1.0.0-rc.1")
            git("add", "-A")
            git("commit", "-m", "release(v1.0.0-rc.1): cut v1.0.0-rc.1")
            c_rc1 = git("rev-parse", "HEAD")

            git("tag", "-a", "v1.0.0-rc.1", c_rc1, "-m", "rc1")
            git("tag", "-a", "modules/sub/v1.0.0-rc.1", c_rc1, "-m", "rc1 sub")
            git("tag", "-a", "v1.0.0-dev", c_dev, "-m", "dev tag")
            git("tag", "-a", "v1.0.0-rc.2", c_rc1, "-m", "wrong rc tag")
            t_rc1 = git("rev-parse", "refs/tags/v1.0.0-rc.1")
            t_rc1_sub = git("rev-parse", "refs/tags/modules/sub/v1.0.0-rc.1")
            t_dev = git("rev-parse", "refs/tags/v1.0.0-dev")
            t_rc2_bad = git("rev-parse", "refs/tags/v1.0.0-rc.2")

            code, err = prepush(
                f"refs/heads/rc {c_rc1} refs/heads/rc {c_base}\n"
                f"refs/tags/v1.0.0-rc.1 {t_rc1} refs/tags/v1.0.0-rc.1 {'0' * 40}\n"
            )
            self.assertEqual(code, 1)
            self.assertIn("two-stage", err.lower())

            code, err = prepush(f"refs/tags/v1.0.0-rc.1 {t_rc1} refs/tags/v1.0.0-rc.1 {'0' * 40}\n")
            self.assertEqual(code, 1)
            self.assertIn("origin/rc", err)

            code, err = prepush(f"refs/tags/v1.0.0-dev {t_dev} refs/tags/v1.0.0-dev {'0' * 40}\n")
            self.assertEqual(code, 1)
            self.assertIn("not publishable", err)

            code, _ = prepush(f"refs/heads/rc {c_rc1} refs/heads/rc {c_base}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "rc")

            # Tag version mismatch (v1.0.0-rc.2 on VERSION=1.0.0-rc.1) must fail.
            code, err = prepush(f"refs/tags/v1.0.0-rc.2 {t_rc2_bad} refs/tags/v1.0.0-rc.2 {'0' * 40}\n")
            self.assertEqual(code, 1)
            self.assertIn("does not match VERSION", err)

            # RC Stage 2a & 2b pass; deleting/moving published -rc.1 tag blocked.
            code, _ = prepush(f"refs/tags/modules/sub/v1.0.0-rc.1 {t_rc1_sub} refs/tags/modules/sub/v1.0.0-rc.1 {'0' * 40}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "modules/sub/v1.0.0-rc.1")
            code, _ = prepush(f"refs/tags/v1.0.0-rc.1 {t_rc1} refs/tags/v1.0.0-rc.1 {'0' * 40}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "v1.0.0-rc.1")

            code, _ = prepush(f"(delete) {'0' * 40} refs/tags/v1.0.0-rc.1 {t_rc1}\n")
            self.assertEqual(code, 1)
            code, _ = prepush(f"refs/tags/v1.0.0-rc.1 {c_base} refs/tags/v1.0.0-rc.1 {t_rc1}\n")
            self.assertEqual(code, 1)

            # 3. Main branch-flow locks: reject -rc.1, single-parent direct, --ff-only, and direct develop merge.
            code, err = prepush(f"refs/heads/rc {c_rc1} refs/heads/main {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("only stable", err.lower())

            git("checkout", "main")
            set_version("1.0.0")
            git("add", "-A")
            git("commit", "-m", "direct commit on main")
            c_direct_main = git("rev-parse", "HEAD")
            code, err = prepush(f"refs/heads/main {c_direct_main} refs/heads/main {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("--no-ff", err)
            git("reset", "--hard", c_base)

            # Direct develop -> main merge (even with stable VERSION=1.0.0) must be blocked.
            git("checkout", "develop")
            set_version("1.0.0")
            git("add", "-A")
            git("commit", "-m", "develop pretend 1.0.0")
            c_dev_100 = git("rev-parse", "HEAD")
            git("push", "origin", "develop")
            git("checkout", "main")
            git("merge", "--no-ff", "develop", "-m", "bypass rc gate check", "-m", "- Negative test attempting to bypass rc promotion.")
            c_bypass_main = git("rev-parse", "HEAD")
            code, err = prepush(f"refs/heads/main {c_bypass_main} refs/heads/main {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("not on origin/rc", err)
            git("reset", "--hard", c_base)

            # 4. Promote 1.0.0 on rc -> ff-only blocked -> stable tag before main blocked -> sneak edit blocked -> clean --no-ff passes.
            git("checkout", "rc")
            set_version("1.0.0")
            git("add", "-A")
            git("commit", "-m", "release(v1.0.0): promote rc to 1.0.0")
            c_rc_final = git("rev-parse", "HEAD")
            git("push", "origin", "rc")

            git("tag", "-a", "v1.0.0", c_rc_final, "-m", "v1.0.0 on rc only")
            t_100_rc = git("rev-parse", "refs/tags/v1.0.0")
            code, err = prepush(f"refs/tags/v1.0.0 {t_100_rc} refs/tags/v1.0.0 {'0' * 40}\n")
            self.assertEqual(code, 1)
            self.assertIn("origin/main", err)
            git("tag", "-d", "v1.0.0")

            code, err = prepush(f"refs/heads/rc {c_rc_final} refs/heads/main {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("--no-ff", err)

            git("checkout", "main")
            git("merge", "--no-ff", "--no-commit", "rc")
            (repo / "sneaky.txt").write_text("unverified edit\n", encoding="utf-8")
            git("add", "sneaky.txt")
            git("commit", "-m", "release v1.0.0 with sneaky edit", "-m", "- Negative test with unverified edit on merge commit.")
            c_sneaky = git("rev-parse", "HEAD")
            code, err = prepush(f"refs/heads/main {c_sneaky} refs/heads/main {c_base}\n")
            self.assertEqual(code, 1)
            self.assertIn("tree", err.lower())
            git("reset", "--hard", c_base)

            git("merge", "--no-ff", "rc", "-m", "release v1.0.0", "-m", "- Deliver verified v1.0.0 release.")
            c_main_100 = git("rev-parse", "HEAD")
            code, _ = prepush(f"refs/heads/main {c_main_100} refs/heads/main {c_base}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "main")

            # 5. Hotfix v1.0.1: blocked before pushing origin/hotfix/v1.0.1, passes after pushing.
            git("checkout", "-b", "hotfix/v1.0.1", c_main_100)
            (repo / "fix.txt").write_text("bugfix\n", encoding="utf-8")
            set_version("1.0.1")
            git("add", "-A")
            git("commit", "-m", "release(v1.0.1): hotfix")
            c_hf1 = git("rev-parse", "HEAD")
            git("checkout", "main")
            git("merge", "--no-ff", "hotfix/v1.0.1", "-m", "release v1.0.1", "-m", "- Ship v1.0.1 hotfix.")
            c_main_101 = git("rev-parse", "HEAD")
            code, err = prepush(f"refs/heads/main {c_main_101} refs/heads/main {c_main_100}\n")
            self.assertEqual(code, 1)
            self.assertIn("hotfix/v1.0.1", err)

            git("push", "origin", "hotfix/v1.0.1")
            code, _ = prepush(f"refs/heads/main {c_main_101} refs/heads/main {c_main_100}\n")
            self.assertEqual(code, 0)
            git("push", "origin", "main")

            # 6. Anti-bypass: disguising ahead origin/develop inside hotfix/v1.0.2 must be blocked.
            git("checkout", "develop")
            git("merge", "--no-ff", "-X", "theirs", "main", "-m", "sync v1.0.1 into develop", "-m", "- Backport v1.0.1 hotfix release.")
            (repo / "ahead.txt").write_text("next gen\n", encoding="utf-8")
            git("add", "ahead.txt")
            git("commit", "-m", "feat: next gen")
            git("push", "origin", "develop")
            git("checkout", "-b", "hotfix/v1.0.2", "develop")
            set_version("1.0.2")
            git("add", "-A")
            git("commit", "-m", "disguised develop as hotfix")
            git("push", "origin", "hotfix/v1.0.2")
            git("checkout", "main")
            git("merge", "--no-ff", "hotfix/v1.0.2", "-m", "release v1.0.2", "-m", "- Negative test with disguised ahead develop commit.")
            c_main_102 = git("rev-parse", "HEAD")
            code, err = prepush(f"refs/heads/main {c_main_102} refs/heads/main {c_main_101}\n")
            self.assertEqual(code, 1)
            self.assertIn("origin/develop", err)

    def test_merge_commit_message_policy_and_baseline_exemption(self):
        # (a) Forbidden plumbing titles rejected even with a body.
        for bad_title in (
            "Merge branch 'feat/demo'",
            "Merge remote-tracking branch 'origin/main'",
            "Merge pull request #12 from org/feat",
            "Merge tag 'v1.0.0'",
            "Merge commit 'abc1234'",
            "Merge from feat/demo",
            "Merge feat/demo into develop",
        ):
            with self.subTest(bad_title=bad_title):
                errs = contracts.validate_merge_commit_message(f"{bad_title}\n\n- Some substantive detail.")
                self.assertTrue(errs, f"expected rejection for {bad_title!r}")

        # (b) Missing blank line, missing body, comment-only body, and short title rejected.
        for label, bad_msg in (
            ("empty", ""),
            ("single-line", "fix(v1.0.0): harden cache recovery"),
            ("no-blank-line", "fix(v1.0.0): harden cache recovery\n- details immediately on line 2"),
            ("comment-only-body", "fix(v1.0.0): harden cache recovery\n\n# only comment"),
            ("short-title", "fix bug\n\n- details"),
        ):
            with self.subTest(case=label):
                errs = contracts.validate_merge_commit_message(bad_msg)
                self.assertTrue(errs, f"expected rejection for {label!r}")

        # (c) Valid reason-title + blank line + details-body accepted (including release v1.0.0).
        for good_msg in (
            "release v1.0.0\n\n- Deliver verified v1.0.0 release.",
            "fix(v1.0.0): harden cache recovery and hooks\n\n- Self-healing BypassOrRecover.\n- Defer revocation hooks via AfterCommit.",
        ):
            with self.subTest(good_msg=good_msg.splitlines()[0]):
                self.assertEqual(contracts.validate_merge_commit_message(good_msg), [])

        # (d) Baseline SHA exemption in a disposable repo + bare origin.
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            remote_dir = root / "origin.git"
            repo.mkdir()
            env = check_release_versions._git_subprocess_env()

            def git(*args):
                return subprocess.run(
                    ["git", *args], cwd=repo, check=True, capture_output=True, text=True, encoding="utf-8", env=env
                ).stdout.strip()

            def prepush(stdin_text: str) -> tuple[int, str]:
                stderr = io.StringIO()
                with mock.patch("sys.stdin", io.StringIO(stdin_text)), mock.patch("sys.stderr", stderr):
                    code = local_ci._verify_prepush_stdin(root=repo, remote="origin")
                return code, stderr.getvalue()

            subprocess.run(["git", "init", "--bare", str(remote_dir)], check=True, capture_output=True, env=env)
            git("init", "-b", "develop")
            git("config", "user.email", "test@example.com")
            git("config", "user.name", "Test")
            git("remote", "add", "origin", str(remote_dir))

            (repo / "base.txt").write_text("base\n", encoding="utf-8")
            git("add", "-A")
            git("commit", "-m", "initial commit")
            c_base = git("rev-parse", "HEAD")

            # Legacy merge with default Git plumbing message before baseline.
            git("checkout", "-b", "legacy-feature", c_base)
            (repo / "legacy.txt").write_text("legacy\n", encoding="utf-8")
            git("add", "-A")
            git("commit", "-m", "feat: legacy")
            git("checkout", "develop")
            git("merge", "--no-ff", "legacy-feature", "-m", "Merge branch 'legacy-feature'")
            c_baseline = git("rev-parse", "HEAD")
            git("push", "origin", "develop")

            with mock.patch.object(contracts, "MERGE_POLICY_BASELINE", c_baseline):
                # Exempt baseline itself passes both contracts and pre-push checks.
                contracts.check_merge_commits(repo)
                self.assertFalse((repo / ".cache").exists(), "merge policy check must not create .cache in target repo")
                code, err = prepush(f"refs/heads/develop {c_baseline} refs/heads/develop {c_base}\n")
                self.assertEqual(code, 0, err)

                # New valid --no-ff merge on top of baseline passes both checks.
                git("checkout", "-b", "feat/good", c_baseline)
                (repo / "good.txt").write_text("good\n", encoding="utf-8")
                git("add", "-A")
                git("commit", "-m", "feat: good change")
                git("checkout", "develop")
                git("merge", "--no-ff", "feat/good", "-m", "feat: integrate good change", "-m", "- Add good.txt with policy-compliant merge message.")
                c_good = git("rev-parse", "HEAD")
                contracts.check_merge_commits(repo)
                code, err = prepush(f"refs/heads/develop {c_good} refs/heads/develop {c_baseline}\n")
                self.assertEqual(code, 0, err)

                # New default plumbing merge fails closed in both contracts and pre-push (update + new branch).
                git("checkout", "-b", "feat/bad", c_good)
                (repo / "bad.txt").write_text("bad\n", encoding="utf-8")
                git("add", "-A")
                git("commit", "-m", "feat: bad merge test")
                git("checkout", "develop")
                git("merge", "--no-ff", "feat/bad", "-m", "Merge branch 'feat/bad'")
                c_bad = git("rev-parse", "HEAD")
                with self.assertRaises(ValueError):
                    contracts.check_merge_commits(repo)
                code, err = prepush(f"refs/heads/develop {c_bad} refs/heads/develop {c_good}\n")
                self.assertEqual(code, 1)
                self.assertIn("BLOCKED", err)
                code, err = prepush(f"refs/heads/new-branch {c_bad} refs/heads/new-branch {'0' * 40}\n")
                self.assertEqual(code, 1)
                self.assertIn("BLOCKED", err)
                git("reset", "--hard", c_good)

                # New body-less merge also fails closed.
                git("checkout", "-b", "feat/no-body", c_good)
                (repo / "nobody.txt").write_text("no body\n", encoding="utf-8")
                git("add", "-A")
                git("commit", "-m", "feat: no body merge test")
                git("checkout", "develop")
                git("merge", "--no-ff", "feat/no-body", "-m", "fix(v1.0.0): valid title without body")
                c_nobody = git("rev-parse", "HEAD")
                with self.assertRaises(ValueError):
                    contracts.check_merge_commits(repo)
                code, err = prepush(f"refs/heads/develop {c_nobody} refs/heads/develop {c_good}\n")
                self.assertEqual(code, 1)
                self.assertIn("body", err.lower())
                git("reset", "--hard", c_good)


if __name__ == "__main__":
    unittest.main()
