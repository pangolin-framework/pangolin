#!/usr/bin/env python3
"""Fail-closed repository-wide release version, sub-module, and tag audit.

Instead of relying on a fragile positive allowlist of files or sub-modules when
cutting a release, this script dynamically scans EVERY tracked file and EVERY
nested `go.mod` in the repository (`git ls-files` / `git ls-tree`) and fails
closed if any invariant is violated:
  1. `<base>-dev` markers on a publishable (`stable` or `-rc.N`) release.
  2. Stale install / CLI / clone / badge / GitHub Release / runtime output
     references pointing to an older released version from `docs/site/versions.json`.
  3. Inconsistent `v`-prefix version labels in `docs/site/docusaurus.config.js`.
  4. Any nested `go.mod` under the root module path whose `module` declaration
     does not match its repository directory, or (on stable and `-rc.N` releases)
     whose `require` on the root module / sibling sub-modules does not match `v<VERSION>`.
  5. (`--verify-tags <vX.Y.Z>`) Missing or commit-mismatched Go multi-module tags
     (`<rel_dir>/<tag>`) for ANY dynamically discovered publishable sub-module.

Usage:
  python scripts/check_release_versions.py                                # fail-closed version & go.mod gate
  python scripts/check_release_versions.py --audit                        # also list every remaining old-version hit
  python scripts/check_release_versions.py --list-submodules [--rev REV]  # dynamically list publishable Go sub-modules
  python scripts/check_release_versions.py --verify-tags v0.7.0 --remote origin
  python scripts/check_release_versions.py --verify-tags v0.7.0 --local
"""
from __future__ import annotations

import argparse
import io
import os
from dataclasses import dataclass
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]

SEMVER_TAG_RE = re.compile(r"^v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$")
SUBMODULE_TAG_RE = re.compile(r"^(.+)/(v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)$")
MAJOR_SUFFIX_RE = re.compile(r"^v([2-9]|[1-9][0-9]+)$")
STABLE_VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+$")
RC_VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+-rc\.[1-9][0-9]*$")
DEV_VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+-dev$")


def classify_version(version: str) -> str:
    """Classify a version or v-prefixed tag as stable, rc, dev, prerelease-other, or invalid."""
    raw = version[1:] if version.startswith("v") else version
    if STABLE_VERSION_RE.fullmatch(raw):
        return "stable"
    if RC_VERSION_RE.fullmatch(raw):
        return "rc"
    if DEV_VERSION_RE.fullmatch(raw):
        return "dev"
    if SEMVER_TAG_RE.fullmatch(f"v{raw}"):
        return "prerelease-other"
    return "invalid"


def base_version(version: str) -> str:
    """Strip an optional leading `v` and any prerelease suffix."""
    raw = version[1:] if version.startswith("v") else version
    return raw.split("-", 1)[0]


def is_publishable_version(version: str) -> bool:
    return classify_version(version) in ("stable", "rc")


def is_rc_version(version: str) -> bool:
    return classify_version(version) == "rc"


def is_dev_version(version: str) -> bool:
    return classify_version(version) == "dev"

# Strictly immutable historical archives, lockfiles, and non-user-facing
# internal test/policy files excluded from active version-drift checks.
EXCLUDED_PREFIXES = (
    "docs/site/versioned_docs/",
    "docs/site/versioned_sidebars/",
    "docs/site/i18n/en/docusaurus-plugin-content-docs/version-",
    "docs/site/i18n/ja-JP/docusaurus-plugin-content-docs/version-",
    ".workflow/",
    "docs/adr/",
    "tests/",
    "scripts/",
    "design/",
)

EXCLUDED_EXACT = {
    "CHANGELOG.md",
    "deploy/dependencies.json",
    "deploy/release/client-dependencies.json",
    "docs/site/package-lock.json",
    ".agents/skills/release-workflow/SKILL.md",
    ".agents/skills/docs-versioning-and-i18n/SKILL.md",
    "docs/runbooks/release.md",
    "AGENTS.md",
    "ROADMAP.md",
}

HISTORICAL_DEV_EVIDENCE = {
    "docs/evidence/nested-uow-dev.md",
    "docs/evidence/oidcserver-feasibility.md",
    "docs/evidence/oidcserver-implementation.md",
}

HISTORICAL_CONTEXT_HINTS = (
    "不包含於",
    "歷史快照",
    "相容矩陣保留於",
    "基座功能",
    "前版",
    "not available in",
    "preserved separately",
    "baseline",
    "含まれません",
    "凍結保存",
    "基盤機能",
    "current version:",
    "retract ",
)


@dataclass(frozen=True)
class SubModule:
    rel_dir: str
    module_path: str
    requires: dict[str, str]

    def expected_tag(self, root_tag: str) -> str:
        return f"{self.rel_dir}/{root_tag}"


_GIT_REPO_BINDING_ENV_VARS = (
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_COMMON_DIR",
    "GIT_DIR",
    "GIT_GRAFT_FILE",
    "GIT_IMPLICIT_WORK_TREE",
    "GIT_INDEX_FILE",
    "GIT_NO_REPLACE_OBJECTS",
    "GIT_OBJECT_DIRECTORY",
    "GIT_PREFIX",
    "GIT_QUARANTINE_PATH",
    "GIT_REPLACE_REF_BASE",
    "GIT_SHALLOW_FILE",
    "GIT_WORK_TREE",
)


def _git_subprocess_env() -> dict[str, str]:
    env = os.environ.copy()
    for key in _GIT_REPO_BINDING_ENV_VARS:
        env.pop(key, None)
    return env


def _run_git(args: list[str], root: Path = ROOT) -> str:
    proc = subprocess.run(
        ["git", "-c", "core.quotepath=false", *args],
        cwd=root,
        env=_git_subprocess_env(),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise RuntimeError(f"git {' '.join(args)} failed (exit {proc.returncode}): {detail}")
    return proc.stdout


def tracked_files(root: Path = ROOT, rev: str | None = None) -> list[str]:
    if rev:
        out = _run_git(["ls-tree", "-r", "--name-only", rev], root=root)
    else:
        out = _run_git(["ls-files"], root=root)
    return [line.strip() for line in out.splitlines() if line.strip()]


def untracked_files(root: Path = ROOT) -> list[str]:
    out = _run_git(["ls-files", "--others", "--exclude-standard"], root=root)
    return [line.strip() for line in out.splitlines() if line.strip()]


def _read_repo_files_at_rev(rels: list[str], rev: str, root: Path = ROOT) -> dict[str, bytes]:
    """Batch-read tracked blobs at `rev` using a single binary `git cat-file --batch` call."""
    if not rels:
        return {}
    payload = "".join(f"{rev}:{rel}\n" for rel in rels).encode("utf-8")
    proc = subprocess.Popen(
        ["git", "-c", "core.quotepath=false", "cat-file", "--batch"],
        cwd=root,
        env=_git_subprocess_env(),
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    stdout, stderr = proc.communicate(input=payload)
    if proc.returncode != 0:
        detail = stderr.decode("utf-8", errors="replace").strip()
        raise RuntimeError(f"git cat-file --batch failed (exit {proc.returncode}): {detail}")
    buf = io.BytesIO(stdout)
    contents: dict[str, bytes] = {}
    for rel in rels:
        header = buf.readline()
        if not header:
            break
        trimmed = header.rstrip(b"\r\n")
        if trimmed.endswith(b" missing"):
            continue
        parts = trimmed.split()
        if len(parts) < 3:
            continue
        obj_type = parts[1]
        size = int(parts[2])
        data = buf.read(size)
        buf.read(1)  # consume trailing '\n' delimiter
        if obj_type == b"blob":
            contents[rel] = data
    return contents


def _read_repo_file(rel: str, root: Path = ROOT, rev: str | None = None) -> str:
    if rev:
        return _run_git(["show", f"{rev}:{rel}"], root=root)
    return (root / rel).read_text(encoding="utf-8-sig")


def parse_go_mod(text: str, source: str = "go.mod") -> tuple[str, dict[str, str]]:
    """Parse `module` path and `require` map from a go.mod file."""
    module_path = ""
    requires: dict[str, str] = {}
    in_require_block = False
    for raw in text.splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if in_require_block:
            if line == ")":
                in_require_block = False
                continue
            parts = line.split()
            if len(parts) >= 2:
                requires[parts[0].strip('"')] = parts[1].strip('"')
            continue
        if line.startswith("module "):
            parts = line.split()
            if len(parts) >= 2:
                module_path = parts[1].strip('"')
            continue
        if line.startswith("require"):
            rest = line[len("require"):].strip()
            if rest == "(":
                in_require_block = True
                continue
            if rest.startswith("(") and rest.endswith(")"):
                inner = rest[1:-1].strip()
                parts = inner.split()
                if len(parts) >= 2:
                    requires[parts[0].strip('"')] = parts[1].strip('"')
                continue
            parts = rest.split()
            if len(parts) >= 2:
                requires[parts[0].strip('"')] = parts[1].strip('"')
    if not module_path:
        raise ValueError(f"{source}: missing `module` directive")
    return module_path, requires


def parse_retracted_versions(text: str) -> list[str]:
    """Extract canonical SemVer strings (without leading `v`) from `retract` directives in go.mod."""
    retracted: list[str] = []
    in_retract_block = False
    for raw in text.splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if in_retract_block:
            if line == ")":
                in_retract_block = False
                continue
            for tok in re.findall(r"v([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)", line):
                if tok not in retracted:
                    retracted.append(tok)
            continue
        if line.startswith("retract"):
            rest = line[len("retract"):].strip()
            if rest == "(":
                in_retract_block = True
                continue
            for tok in re.findall(r"v([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)", rest):
                if tok not in retracted:
                    retracted.append(tok)
    return retracted


def _validate_submodule_path(root_module: str, rel_dir: str, sub_module: str) -> None:
    """Verify a nested go.mod under root_module matches its directory path."""
    expected_prefix = f"{root_module}/"
    suffix = sub_module[len(expected_prefix):]
    if suffix == rel_dir:
        return
    # Also permit Go v2+ semantic import versioning where directory is <rel_dir>
    # and module path is <root_module>/<rel_dir>/vN (N >= 2).
    if suffix.startswith(f"{rel_dir}/"):
        tail = suffix[len(rel_dir) + 1:]
        if MAJOR_SUFFIX_RE.fullmatch(tail):
            return
    raise ValueError(
        f"{rel_dir}/go.mod declares module {sub_module!r}, which does not match "
        f"expected directory path {root_module}/{rel_dir!r}"
    )


def discover_publishable_submodules(root: Path = ROOT, rev: str | None = None) -> list[SubModule]:
    """Dynamically discover EVERY publishable nested Go sub-module in the repo.

    Zero hardcoded module lists: every tracked nested `go.mod` whose `module`
    path falls under the root `go.mod`'s module path is automatically included
    (while non-publishable standalone demo modules such as `example.com/...`
    are excluded). Fails closed if any nested `go.mod` under the root module
    path disagrees with its directory location.
    """
    root_mod_text = _read_repo_file("go.mod", root=root, rev=rev)
    root_module, _ = parse_go_mod(root_mod_text, source="go.mod")
    prefix = f"{root_module}/"

    submodules: list[SubModule] = []
    for rel in sorted(tracked_files(root=root, rev=rev)):
        if rel == "go.mod" or not rel.endswith("/go.mod"):
            continue
        rel_dir = rel[:-len("/go.mod")]
        text = _read_repo_file(rel, root=root, rev=rev)
        sub_module, requires = parse_go_mod(text, source=rel)
        if not sub_module.startswith(prefix):
            continue
        _validate_submodule_path(root_module, rel_dir, sub_module)
        submodules.append(SubModule(rel_dir=rel_dir, module_path=sub_module, requires=requires))
    return submodules


def check_submodule_go_mod_versions(
    product_version: str,
    root: Path = ROOT,
    rev: str | None = None,
) -> list[str]:
    """Verify every dynamically discovered sub-module's go.mod is consistent."""
    errors: list[str] = []
    try:
        root_module, _ = parse_go_mod(_read_repo_file("go.mod", root=root, rev=rev), source="go.mod")
        submodules = discover_publishable_submodules(root=root, rev=rev)
    except (ValueError, RuntimeError, OSError) as exc:
        return [str(exc)]

    ver_kind = classify_version(product_version)
    if ver_kind not in ("stable", "rc"):
        return errors

    expected_ver = f"v{product_version}"
    label = "RC" if ver_kind == "rc" else "stable"
    sibling_paths = {s.module_path for s in submodules}
    for sub in submodules:
        req_root = sub.requires.get(root_module)
        if req_root is not None and req_root != expected_ver:
            errors.append(
                f"{sub.rel_dir}/go.mod requires {root_module} {req_root}, "
                f"expected {expected_ver} for {label} release {product_version}"
            )
        for dep_path, dep_ver in sorted(sub.requires.items()):
            if dep_path in sibling_paths and dep_ver != expected_ver:
                errors.append(
                    f"{sub.rel_dir}/go.mod requires sibling sub-module {dep_path} {dep_ver}, "
                    f"expected {expected_ver} for {label} release {product_version}"
                )
    return errors


def parse_remote_tag_commits(ls_remote_output: str) -> dict[str, str]:
    """Parse `git ls-remote --tags` into {tag_name: commit_sha}.

    Annotated tags emit both `<tag_obj> refs/tags/<name>` and
    `<commit_sha> refs/tags/<name>^{}`; dereferenced commit SHAs always win.
    """
    direct: dict[str, str] = {}
    peeled: dict[str, str] = {}
    for line in ls_remote_output.splitlines():
        line = line.strip()
        if not line:
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        sha, ref = parts[0], parts[1]
        if not ref.startswith("refs/tags/"):
            continue
        name = ref[len("refs/tags/"):]
        if name.endswith("^{}"):
            peeled[name[:-3]] = sha
        else:
            direct[name] = sha
    merged = dict(direct)
    merged.update(peeled)
    return merged


def list_remote_tag_commits(remote: str = "origin", root: Path = ROOT) -> dict[str, str]:
    out = _run_git(["ls-remote", "--tags", remote], root=root)
    return parse_remote_tag_commits(out)


def list_remote_head_commits(remote: str = "origin", root: Path = ROOT) -> dict[str, str]:
    """Return {branch_name: commit_sha} for all refs/heads/* on <remote>."""
    out = _run_git(["ls-remote", "--heads", remote], root=root)
    heads: dict[str, str] = {}
    for line in out.splitlines():
        parts = line.strip().split()
        if len(parts) >= 2 and parts[1].startswith("refs/heads/"):
            heads[parts[1][len("refs/heads/"):]] = parts[0]
    return heads


def commit_parents(rev: str, root: Path = ROOT) -> list[str]:
    """Return parent commit SHAs for `rev` in git order."""
    out = _run_git(["rev-list", "--parents", "-n", "1", rev], root=root).strip()
    parts = out.split()
    return parts[1:] if len(parts) > 1 else []


def get_remote_branch_commit(remote: str = "origin", branch: str = "main", root: Path = ROOT) -> str | None:
    """Return the commit SHA of refs/heads/<branch> on <remote>, or None if absent."""
    out = _run_git(["ls-remote", "--heads", remote, f"refs/heads/{branch}"], root=root)
    for line in out.splitlines():
        parts = line.strip().split()
        if len(parts) >= 2 and parts[1] == f"refs/heads/{branch}":
            return parts[0]
    return None


def is_ancestor(ancestor: str, descendant: str, root: Path = ROOT) -> bool:
    """Return True iff `ancestor` is an ancestor of (or equal to) `descendant`."""
    if ancestor == descendant:
        return True
    proc = subprocess.run(
        ["git", "-c", "core.quotepath=false", "merge-base", "--is-ancestor", ancestor, descendant],
        env=_git_subprocess_env(),
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    return proc.returncode == 0


def list_local_tag_commits(root: Path = ROOT) -> dict[str, str]:
    out = _run_git(
        ["for-each-ref", "--format=%(refname:short) %(*objectname) %(objectname)", "refs/tags"],
        root=root,
    )
    tags: dict[str, str] = {}
    for line in out.splitlines():
        parts = line.strip().split()
        if len(parts) == 2:
            tags[parts[0]] = parts[1]
        elif len(parts) >= 3:
            tags[parts[0]] = parts[1] or parts[2]
    return tags


def deref_commit(rev: str, root: Path = ROOT) -> str:
    return _run_git(["rev-parse", "--verify", f"{rev}^{{commit}}"], root=root).strip()


def check_release_tags(
    tag_name: str,
    root: Path = ROOT,
    commit: str | None = None,
    staged_refs: dict[str, str] | None = None,
    check_remote: str | None = None,
    remote_tags: dict[str, str] | None = None,
    check_local: bool = False,
) -> tuple[list[str], list[SubModule]]:
    """Fail-closed verification that root tag and EVERY sub-module tag match commit.

    Returns `(errors, discovered_submodules)`.
    """
    if not SEMVER_TAG_RE.fullmatch(tag_name):
        return [f"invalid root release SemVer tag: {tag_name!r}"], []

    errors: list[str] = []
    cached_remote_tags: dict[str, str] | None = remote_tags
    local_tags: dict[str, str] | None = None

    def get_remote_tags() -> dict[str, str]:
        nonlocal cached_remote_tags
        if cached_remote_tags is None:
            if not check_remote:
                return {}
            cached_remote_tags = list_remote_tag_commits(check_remote, root=root)
        return cached_remote_tags

    def get_local_tags() -> dict[str, str]:
        nonlocal local_tags
        if local_tags is None:
            local_tags = list_local_tag_commits(root=root)
        return local_tags

    # Resolve target commit for the root release tag.
    target_commit = ""
    if commit:
        try:
            target_commit = deref_commit(commit, root=root)
        except RuntimeError as exc:
            return [f"cannot resolve commit {commit!r} for tag {tag_name}: {exc}"], []
    elif staged_refs and tag_name in staged_refs:
        target_commit = staged_refs[tag_name]
    elif check_local:
        ltags = get_local_tags()
        if tag_name not in ltags:
            return [f"local root release tag {tag_name!r} does not exist"], []
        target_commit = ltags[tag_name]
    elif check_remote or remote_tags is not None:
        try:
            rtags = get_remote_tags()
        except RuntimeError as exc:
            return [f"cannot query remote tags from {check_remote!r}: {exc}"], []
        if tag_name not in rtags:
            return [f"remote root release tag {tag_name!r} does not exist on {check_remote or 'remote'}"], []
        target_commit = rtags[tag_name]
    else:
        try:
            target_commit = deref_commit(tag_name, root=root)
        except RuntimeError as exc:
            return [f"cannot resolve tag {tag_name!r}: {exc}"], []

    # When verifying remote explicitly (e.g. GitHub Actions release.yml), also verify
    # the root tag on remote itself matches target_commit.
    if (check_remote or remote_tags is not None) and staged_refs is None:
        try:
            rtags = get_remote_tags()
        except RuntimeError as exc:
            return [f"cannot query remote tags from {check_remote!r}: {exc}"], []
        remote_root = rtags.get(tag_name)
        if not remote_root:
            errors.append(f"root release tag {tag_name} is missing on remote {check_remote or 'origin'}")
        elif remote_root != target_commit:
            errors.append(
                f"root release tag {tag_name} on remote points to {remote_root[:7]}, "
                f"expected {target_commit[:7]}"
            )

    try:
        submodules = discover_publishable_submodules(root=root, rev=target_commit)
    except (ValueError, RuntimeError, OSError) as exc:
        return [f"failed to discover publishable Go sub-modules at {target_commit[:7]}: {exc}"], []

    missing_tags: list[str] = []
    for sub in submodules:
        expected_tag = sub.expected_tag(tag_name)
        resolved_commit: str | None = None
        source = ""

        if staged_refs is not None:
            if expected_tag in staged_refs:
                resolved_commit = staged_refs[expected_tag]
                source = "current push"
            elif check_remote or remote_tags is not None:
                try:
                    rtags = get_remote_tags()
                except RuntimeError as exc:
                    return [
                        f"cannot verify remote sub-module tag {expected_tag} on {check_remote!r}: {exc}"
                    ], submodules
                if expected_tag in rtags:
                    resolved_commit = rtags[expected_tag]
                    source = f"remote {check_remote or 'origin'}"
        elif check_local:
            ltags = get_local_tags()
            if expected_tag in ltags:
                resolved_commit = ltags[expected_tag]
                source = "local tags"
        elif check_remote or remote_tags is not None:
            try:
                rtags = get_remote_tags()
            except RuntimeError as exc:
                return [
                    f"cannot query remote tags from {check_remote!r}: {exc}"
                ], submodules
            if expected_tag in rtags:
                resolved_commit = rtags[expected_tag]
                source = f"remote {check_remote or 'origin'}"

        if resolved_commit is None:
            missing_tags.append(expected_tag)
            errors.append(
                f"missing Go sub-module tag {expected_tag!r} for publishable module "
                f"{sub.module_path} at commit {target_commit[:7]}"
            )
        elif resolved_commit != target_commit:
            errors.append(
                f"Go sub-module tag {expected_tag!r} ({source}) points to {resolved_commit[:7]}, "
                f"expected {target_commit[:7]} (same commit as {tag_name})"
            )

    if missing_tags:
        tag_cmds = " ; ".join(
            f'git tag -a {t} {target_commit[:7]} -m "panGOlin Framework {t.rsplit("/", 1)[0]} {tag_name}"'
            for t in missing_tags
        )
        remote_name = check_remote or "origin"
        errors.append(
            f"remediation: create missing sub-module tags ({tag_cmds}), then push in two steps to stay under "
            f"GitHub Actions' 3-tag trigger limit: "
            f"(1) git push {remote_name} {' '.join(missing_tags)} "
            f"(2) git push {remote_name} {tag_name}"
        )

    return errors, submodules


def check_submodule_tag_push(
    full_tag: str,
    target_commit: str,
    root: Path = ROOT,
    staged_refs: dict[str, str] | None = None,
    check_remote: str | None = None,
    remote_tags: dict[str, str] | None = None,
) -> list[str]:
    """Validate a single sub-module release tag `<rel_dir>/<vX.Y.Z>` being pushed."""
    match = SUBMODULE_TAG_RE.fullmatch(full_tag)
    if not match:
        return [f"invalid sub-module release tag format: {full_tag!r}"]
    rel_dir, root_tag = match.group(1), match.group(2)
    try:
        commit_sha = deref_commit(target_commit, root=root)
        submodules = discover_publishable_submodules(root=root, rev=commit_sha)
    except (ValueError, RuntimeError, OSError) as exc:
        return [f"cannot validate sub-module tag {full_tag!r}: {exc}"]

    valid_dirs = {sub.rel_dir for sub in submodules}
    if rel_dir not in valid_dirs:
        return [
            f"sub-module tag {full_tag!r} does not match any publishable Go sub-module at "
            f"{commit_sha[:7]} (discovered: {sorted(valid_dirs)})"
        ]

    errors: list[str] = []
    root_commit: str | None = None
    root_source = ""
    if staged_refs and root_tag in staged_refs:
        root_commit = staged_refs[root_tag]
        root_source = "current push"
    elif remote_tags is not None and root_tag in remote_tags:
        root_commit = remote_tags[root_tag]
        root_source = f"remote {check_remote or 'origin'}"
    elif check_remote and remote_tags is None:
        try:
            fetched = list_remote_tag_commits(check_remote, root=root)
        except RuntimeError as exc:
            return [f"cannot verify root tag {root_tag!r} on {check_remote!r}: {exc}"]
        if root_tag in fetched:
            root_commit = fetched[root_tag]
            root_source = f"remote {check_remote}"

    if root_commit is None:
        # Support Stage 2a of the two-step tag push (push all sub-module tags first,
        # then push root vX.Y.Z alone so GitHub Actions' 3-tag trigger limit is never
        # exceeded): allow when the local root release tag already exists on commit_sha.
        try:
            local_tags = list_local_tag_commits(root=root)
        except RuntimeError as exc:
            return [f"cannot verify local root tag {root_tag!r}: {exc}"]
        if root_tag in local_tags:
            root_commit = local_tags[root_tag]
            root_source = "local tags"

    if root_commit is None:
        errors.append(
            f"sub-module tag {full_tag!r} requires matching root release tag {root_tag!r} "
            f"at commit {commit_sha[:7]} (neither in current push, on {check_remote or 'origin'}, nor in local tags)"
        )
    elif root_commit != commit_sha:
        errors.append(
            f"sub-module tag {full_tag!r} points to {commit_sha[:7]}, "
            f"but root release tag {root_tag!r} ({root_source}) points to {root_commit[:7]}"
        )
    return errors


def is_excluded(rel: str, older_versions: list[str]) -> bool:
    if rel == "go.sum" or rel.endswith(("/go.sum", "_test.go")):
        return True
    if rel in EXCLUDED_EXACT or rel in HISTORICAL_DEV_EVIDENCE or rel.startswith(EXCLUDED_PREFIXES):
        return True
    if rel.startswith("docs/evidence/review-") and rel.endswith(".md"):
        return True
    for old in older_versions:
        if rel in (f"docs/release-notes/{old}.md", f"docs/evidence/v{old}.md"):
            return True
    return False


def check_docusaurus_labels(root: Path = ROOT, rev: str | None = None) -> list[str]:
    rel = "docs/site/docusaurus.config.js"
    if rev:
        if rel not in set(tracked_files(root=root, rev=rev)):
            return []
        text = _read_repo_file(rel, root=root, rev=rev)
    else:
        cfg_path = root / rel
        if not cfg_path.is_file():
            return []
        text = cfg_path.read_text(encoding="utf-8")
    errors: list[str] = []
    if re.search(r"version\.released\.map\(\s*name\s*=>\s*\[\s*name\s*,\s*\{\s*label:\s*name\b", text):
        errors.append(
            "docs/site/docusaurus.config.js: released version labels omit the 'v' prefix "
            "(use `label: \\`v${name}\\`` to stay consistent with currentLabel)"
        )
    return errors


def check_version_consistency(
    root: Path = ROOT,
    rev: str | None = None,
    include_untracked: bool = True,
    audit: bool = False,
) -> tuple[list[str], list[str], str, list[str], list[SubModule]]:
    """Run full release version, Docusaurus label, and sub-module go.mod consistency checks."""
    if rev:
        files = tracked_files(root=root, rev=rev)
        file_set = set(files)
        product_version = _read_repo_file("VERSION", root=root, rev=rev).strip()
        released = (
            json.loads(_read_repo_file("docs/site/versions.json", root=root, rev=rev))
            if "docs/site/versions.json" in file_set
            else []
        )
        retracted_in_gomod = (
            parse_retracted_versions(_read_repo_file("go.mod", root=root, rev=rev))
            if "go.mod" in file_set
            else []
        )
        submodules = (
            discover_publishable_submodules(root=root, rev=rev)
            if "go.mod" in file_set
            else []
        )
    else:
        tracked = tracked_files(root=root)
        files = sorted(set(tracked) | (set(untracked_files(root=root)) if include_untracked else set()))
        product_version = (root / "VERSION").read_text(encoding="utf-8-sig").strip()
        versions_file = root / "docs" / "site" / "versions.json"
        released = json.loads(versions_file.read_text(encoding="utf-8")) if versions_file.is_file() else []
        retracted_in_gomod = (
            parse_retracted_versions((root / "go.mod").read_text(encoding="utf-8-sig"))
            if (root / "go.mod").is_file()
            else []
        )
        submodules = (
            discover_publishable_submodules(root=root)
            if (root / "go.mod").is_file()
            else []
        )

    ver_kind = classify_version(product_version)
    is_publishable = ver_kind in ("stable", "rc")
    older_versions: list[str] = []
    for v in [*released, *retracted_in_gomod]:
        if v != product_version and v not in older_versions:
            older_versions.append(v)

    violations: list[str] = []
    violations.extend(check_docusaurus_labels(root=root, rev=rev))
    if rev:
        if "go.mod" in file_set:
            violations.extend(check_submodule_go_mod_versions(product_version, root=root, rev=rev))
    elif (root / "go.mod").is_file():
        violations.extend(check_submodule_go_mod_versions(product_version, root=root))

    dev_marker = f"{base_version(product_version)}-dev"
    stale_patterns: dict[str, list[re.Pattern[str]]] = {}
    for old in older_versions:
        esc = re.escape(old)
        stale_patterns[old] = [
            re.compile(rf"github\.com/pangolin-framework/pangolin(?:/[A-Za-z0-9_./-]+)?@v{esc}\b"),
            re.compile(rf"github\.com/pangolin-framework/pangolin(?:/[A-Za-z0-9_./-]+)?\s+v{esc}\b"),
            re.compile(rf"git clone\s+--branch\s+v{esc}\b"),
            re.compile(rf"releases/tag/v{esc}\b"),
            re.compile(rf"badge/version-v{esc}\b"),
            re.compile(rf"Version v{esc}\b"),
            re.compile(rf"panGOlin v{esc}\b"),
            re.compile(rf"\bruntime {esc}\b"),
            re.compile(rf"\btarget version:\s*{esc}\b"),
            re.compile(rf"\bupgraded runtime to {esc}\b"),
            re.compile(rf"產品版本(?:固定|為)?\s*`?v?{esc}`?"),
            re.compile(rf"^#\s+pangolin\s+v?{esc}\b"),
        ]

    candidates = [rel for rel in files if not is_excluded(rel, older_versions)]
    rev_contents = _read_repo_files_at_rev(candidates, rev=rev, root=root) if rev else None

    audit_hits: list[str] = []
    for rel in candidates:
        if rev_contents is not None:
            raw = rev_contents.get(rel)
            if raw is None:
                continue
            try:
                text = raw.decode("utf-8-sig")
            except UnicodeDecodeError:
                continue
        else:
            path = root / rel
            if not path.is_file():
                continue
            try:
                text = path.read_text(encoding="utf-8-sig")
            except UnicodeDecodeError:
                continue
        for lineno, line in enumerate(text.splitlines(), 1):
            if is_publishable and dev_marker in line:
                violations.append(f"{rel}:{lineno}: stale dev marker {dev_marker!r} in {ver_kind} release {product_version}")
            for old, patterns in stale_patterns.items():
                if old not in line:
                    continue
                if audit:
                    audit_hits.append(f"  [AUDIT] {rel}:{lineno}: {line.strip()}")
                if ver_kind != "stable":
                    # During -dev / -rc.N cycles, active docs still track the latest stable install tag
                    # until the final stable release is cut; only enforce stale-old-version checks on
                    # stable releases (or when older than the latest released version).
                    if released and old == released[0]:
                        continue
                if any(hint in line for hint in HISTORICAL_CONTEXT_HINTS):
                    continue
                for pat in patterns:
                    if pat.search(line):
                        violations.append(
                            f"{rel}:{lineno}: stale reference to old version {old} (current VERSION={product_version}): {line.strip()}"
                        )
                        break

    return violations, audit_hits, product_version, older_versions, submodules


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--audit", action="store_true", help="print all non-archived occurrences of older versions")
    parser.add_argument("--list-submodules", action="store_true", help="dynamically list publishable Go sub-modules")
    parser.add_argument("--plain", action="store_true", help="with --list-submodules, print one relative directory per line")
    parser.add_argument("--rev", default=None, help="git revision for --list-submodules or --verify-tags")
    parser.add_argument("--verify-tags", metavar="TAG", help="verify root tag and all dynamically discovered sub-module tags exist on the same commit")
    parser.add_argument("--remote", default=None, help="git remote name for --verify-tags (e.g. origin)")
    parser.add_argument("--local", action="store_true", help="verify local git tags instead of remote tags")
    args = parser.parse_args(argv)

    if args.list_submodules:
        submodules = discover_publishable_submodules(root=ROOT, rev=args.rev)
        if args.plain:
            for sub in submodules:
                print(sub.rel_dir)
        else:
            print(json.dumps(
                [{"rel_dir": s.rel_dir, "module_path": s.module_path, "requires": s.requires} for s in submodules],
                indent=2,
            ))
        return 0

    if args.verify_tags:
        if args.remote and args.local:
            parser.error("--remote and --local are mutually exclusive")
        remote = args.remote if args.remote else (None if args.local else "origin")
        errors, submodules = check_release_tags(
            args.verify_tags,
            root=ROOT,
            commit=args.rev,
            check_remote=remote,
            check_local=args.local,
        )
        if errors:
            print(f"FAIL: Go multi-module release tag check failed for {args.verify_tags}:", file=sys.stderr)
            for err in errors:
                print(f"  - {err}", file=sys.stderr)
            return 1
        expected = [s.expected_tag(args.verify_tags) for s in submodules]
        scope = "local tags" if args.local else f"remote {remote}"
        print(
            f"PASS: verified {args.verify_tags} and {len(expected)} dynamically discovered Go sub-module tag(s) "
            f"on {scope}: {expected}."
        )
        return 0

    violations, audit_hits, product_version, older_versions, submodules = check_version_consistency(
        root=ROOT,
        rev=args.rev,
        include_untracked=(args.rev is None),
        audit=args.audit,
    )

    if args.audit and audit_hits:
        print(f"Non-archived references to older versions {older_versions} ({len(audit_hits)} lines):")
        for hit in audit_hits:
            print(hit)

    if violations:
        print(f"FAIL: found {len(violations)} release version consistency violation(s):", file=sys.stderr)
        for v in violations:
            print(f"  - {v}", file=sys.stderr)
        return 1

    scope = f" at {args.rev}" if args.rev else ""
    print(
        f"PASS: release version consistency verified for {product_version}{scope} "
        f"(older released: {older_versions}; publishable sub-modules: {[s.rel_dir for s in submodules]})."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
