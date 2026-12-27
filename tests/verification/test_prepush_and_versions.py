"""Fast pre-push release-safety guard, dynamic Go multi-module tag checks, and optional local_ci cache tests."""
import io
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
        """Branch and Stage 1 `main` pushes pass immediately; heavy CI runs in GitHub Actions."""
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as directory:
            root = Path(directory)
            unstamped = "d" * 40
            for ref in ("refs/heads/develop", "refs/heads/main"):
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
            ["modules/ai/openai", "modules/identity/oidc", "modules/mcp", "modules/oidcserver", "persistence/bob", "persistence/ent", "platform/blob/s3", "platform/cache/redis", "platform/tabular/excel"],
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


if __name__ == "__main__":
    unittest.main()
