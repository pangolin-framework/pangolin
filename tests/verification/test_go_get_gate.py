"""End-to-end tests for the real `go get` CI & pre-push installability gate."""
from __future__ import annotations

import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import check_go_get


class GoGetInstallabilityGateTests(unittest.TestCase):
    def test_real_go_get_rejects_invalid_module_zip_paths_and_broken_submodule_requires(self) -> None:
        with tempfile.TemporaryDirectory(prefix="pg-goget-unit-") as tmp:
            repo = Path(tmp) / "repo"
            repo.mkdir()
            git_env = os.environ.copy()
            git_env.update({
                "GIT_AUTHOR_NAME": "Test",
                "GIT_AUTHOR_EMAIL": "test@example.com",
                "GIT_COMMITTER_NAME": "Test",
                "GIT_COMMITTER_EMAIL": "test@example.com",
            })
            subprocess.run(["git", "init", "-b", "main", "--quiet"], cwd=repo, check=True, env=git_env)

            (repo / "VERSION").write_text("0.1.0\n", encoding="utf-8", newline="\n")
            (repo / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/fw\n\ngo 1.27.0\n",
                encoding="utf-8",
                newline="\n",
            )
            (repo / "core").mkdir()
            (repo / "core" / "core.go").write_text(
                "package core\n\nfunc Name() string { return \"fw\" }\n",
                encoding="utf-8",
                newline="\n",
            )
            (repo / "sub" / "ext").mkdir(parents=True)
            (repo / "sub" / "ext" / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/fw/sub/ext\n\ngo 1.27.0\n\n"
                "replace github.com/pangolin-test-fixture/fw => ../..\n\n"
                "require github.com/pangolin-test-fixture/fw v0.1.0\n",
                encoding="utf-8",
                newline="\n",
            )
            (repo / "sub" / "ext" / "ext.go").write_text(
                'package ext\n\nimport "github.com/pangolin-test-fixture/fw/core"\n\n'
                "func Label() string { return core.Name() }\n",
                encoding="utf-8",
                newline="\n",
            )

            # Case 1: Tracked file containing ideographic comma `、` (U+3001) breaks module zip creation.
            (repo / "design").mkdir()
            bad_doc = repo / "design" / "plan_A、B.md"
            bad_doc.write_text("# Plan\n", encoding="utf-8", newline="\n")
            subprocess.run(["git", "-c", "core.quotepath=false", "add", "-A"], cwd=repo, check=True, env=git_env)
            subprocess.run(["git", "commit", "--quiet", "-m", "bad filename"], cwd=repo, check=True, env=git_env)

            with self.assertRaisesRegex(RuntimeError, "malformed file path|invalid char"):
                check_go_get.verify_go_get(repo)

            # Case 2: Rename to valid Unicode letter (`及`), but introduce a broken `require`
            # in sub-module masked locally by `replace => ../..`.
            bad_doc.unlink()
            (repo / "design" / "plan_A 及 B.md").write_text("# Plan\n", encoding="utf-8", newline="\n")
            (repo / "sub" / "ext" / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/fw/sub/ext\n\ngo 1.27.0\n\n"
                "replace github.com/pangolin-test-fixture/fw => ../..\n\n"
                "require github.com/pangolin-test-fixture/fw v0.9.9\n",
                encoding="utf-8",
                newline="\n",
            )
            with self.assertRaisesRegex(RuntimeError, "v0\\.9\\.9|unknown revision|invalid version"):
                check_go_get.verify_go_get(repo)

            # Case 3: Fix sub-module `require` to match v0.1.0 -> real `go get` succeeds end-to-end!
            (repo / "sub" / "ext" / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/fw/sub/ext\n\ngo 1.27.0\n\n"
                "replace github.com/pangolin-test-fixture/fw => ../..\n\n"
                "require github.com/pangolin-test-fixture/fw v0.1.0\n",
                encoding="utf-8",
                newline="\n",
            )
            result = check_go_get.verify_go_get(repo)
            self.assertEqual(result["status"], "passed")
            self.assertEqual(
                result["modules_verified"],
                [
                    "github.com/pangolin-test-fixture/fw",
                    "github.com/pangolin-test-fixture/fw/sub/ext",
                ],
            )

    def test_verify_go_get_inside_git_hook_worktree_env_preserves_annotated_tags(self) -> None:
        with tempfile.TemporaryDirectory(prefix="pg-goget-hookenv-") as tmp:
            repo = Path(tmp) / "repo"
            repo.mkdir()
            git_env = check_go_get._sanitized_env()
            git_env.update({
                "GIT_AUTHOR_NAME": "Test",
                "GIT_AUTHOR_EMAIL": "test@example.com",
                "GIT_COMMITTER_NAME": "Test",
                "GIT_COMMITTER_EMAIL": "test@example.com",
            })
            subprocess.run(["git", "init", "-b", "main", "--quiet"], cwd=repo, check=True, env=git_env)
            (repo / "VERSION").write_text("0.1.0\n", encoding="utf-8", newline="\n")
            (repo / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/hookfw\n\ngo 1.27.0\n",
                encoding="utf-8",
                newline="\n",
            )
            (repo / "pkg.go").write_text("package hookfw\n\nconst V = 1\n", encoding="utf-8", newline="\n")
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, env=git_env)
            subprocess.run(["git", "commit", "--quiet", "-m", "release v0.1.0"], cwd=repo, check=True, env=git_env)
            subprocess.run(["git", "tag", "-a", "v0.1.0", "-m", "annotated v0.1.0"], cwd=repo, check=True, env=git_env)
            tag_obj_before = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.1.0"], cwd=repo, text=True, env=git_env).strip()
            tag_type_before = subprocess.check_output(["git", "cat-file", "-t", "refs/tags/v0.1.0"], cwd=repo, text=True, env=git_env).strip()
            self.assertEqual(tag_type_before, "tag")

            # Simulate environment exported by `git -c ... -C <worktree> push origin v0.1.0` inside `.githooks/pre-push`.
            polluted = {
                "GIT_DIR": str((repo / ".git").resolve()),
                "GIT_COMMON_DIR": str((repo / ".git").resolve()),
                "GIT_WORK_TREE": str(repo.resolve()),
                "GIT_INDEX_FILE": str((repo / ".git" / "index").resolve()),
                "GIT_PREFIX": "",
                "GIT_CONFIG_PARAMETERS": "'credential.helper='",
            }
            with mock.patch.dict(os.environ, polluted, clear=False):
                result = check_go_get.verify_go_get(repo, rev="HEAD", version="v0.1.0")

            self.assertEqual(result["status"], "passed")
            tag_obj_after = subprocess.check_output(["git", "rev-parse", "refs/tags/v0.1.0"], cwd=repo, text=True, env=git_env).strip()
            tag_type_after = subprocess.check_output(["git", "cat-file", "-t", "refs/tags/v0.1.0"], cwd=repo, text=True, env=git_env).strip()
            self.assertEqual(tag_type_after, "tag")
            self.assertEqual(tag_obj_after, tag_obj_before)

    def test_real_go_get_uses_isolated_per_module_mode_for_rc_releases(self) -> None:
        with tempfile.TemporaryDirectory(prefix="pg-goget-rc-") as tmp:
            repo = Path(tmp) / "repo"
            repo.mkdir()
            git_env = check_go_get._sanitized_env()
            git_env.update({
                "GIT_AUTHOR_NAME": "Test",
                "GIT_AUTHOR_EMAIL": "test@example.com",
                "GIT_COMMITTER_NAME": "Test",
                "GIT_COMMITTER_EMAIL": "test@example.com",
            })
            subprocess.run(["git", "init", "-b", "rc", "--quiet"], cwd=repo, check=True, env=git_env)
            (repo / "VERSION").write_text("1.0.0-rc.1\n", encoding="utf-8", newline="\n")
            (repo / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/rcfw\n\ngo 1.27.0\n",
                encoding="utf-8",
                newline="\n",
            )
            (repo / "core").mkdir()
            (repo / "core" / "core.go").write_text("package core\n\nfunc Name() string { return \"rcfw\" }\n", encoding="utf-8", newline="\n")
            (repo / "sub" / "ext").mkdir(parents=True)
            (repo / "sub" / "ext" / "ext.go").write_text(
                'package ext\n\nimport "github.com/pangolin-test-fixture/rcfw/core"\n\nfunc Label() string { return core.Name() }\n',
                encoding="utf-8",
                newline="\n",
            )
            (repo / "sub" / "ext" / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/rcfw/sub/ext\n\ngo 1.27.0\n\n"
                "replace github.com/pangolin-test-fixture/rcfw => ../..\n\n"
                "require github.com/pangolin-test-fixture/rcfw v0.9.9\n",
                encoding="utf-8",
                newline="\n",
            )
            subprocess.run(["git", "add", "-A"], cwd=repo, check=True, env=git_env)
            subprocess.run(["git", "commit", "--quiet", "-m", "rc1"], cwd=repo, check=True, env=git_env)

            with self.assertRaisesRegex(RuntimeError, "v0\\.9\\.9|unknown revision|invalid version"):
                check_go_get.verify_go_get(repo)

            (repo / "sub" / "ext" / "go.mod").write_text(
                "module github.com/pangolin-test-fixture/rcfw/sub/ext\n\ngo 1.27.0\n\n"
                "replace github.com/pangolin-test-fixture/rcfw => ../..\n\n"
                "require github.com/pangolin-test-fixture/rcfw v1.0.0-rc.1\n",
                encoding="utf-8",
                newline="\n",
            )
            result = check_go_get.verify_go_get(repo)
            self.assertEqual(result["status"], "passed")
            self.assertEqual(result["mode"], "per-module-isolated")
            self.assertEqual(
                result["modules_verified"],
                [
                    "github.com/pangolin-test-fixture/rcfw",
                    "github.com/pangolin-test-fixture/rcfw/sub/ext",
                ],
            )

    def test_repository_root_and_all_submodules_pass_real_go_get(self) -> None:
        result = check_go_get.verify_go_get(ROOT, verify_packages=False)
        self.assertEqual(result["status"], "passed")
        self.assertIn("github.com/pangolin-framework/pangolin", result["modules_verified"])


if __name__ == "__main__":
    unittest.main()
