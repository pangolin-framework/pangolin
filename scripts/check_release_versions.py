#!/usr/bin/env python3
"""Fail-closed repository-wide release version consistency & label audit.

Instead of relying on a fragile positive allowlist of files to edit when
cutting a release, this script scans EVERY tracked file in the repository
(`git ls-files`), excluding only immutable historical archives, and fails closed
if any active documentation, README, manifest, or site config retains:
  1. `<VERSION>-dev` markers on a stable (non-prerelease) release.
  2. Stale install / CLI / clone / badge / GitHub Release / runtime output
     references pointing to an older released version from `docs/site/versions.json`.
  3. Inconsistent `v`-prefix version labels in `docs/site/docusaurus.config.js`.

Usage:
  python scripts/check_release_versions.py           # fail-closed CI gate
  python scripts/check_release_versions.py --audit   # also list every remaining old-version hit
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]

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
    "deploy/release/m7-client-dependencies.json",
    "docs/site/package-lock.json",
    "go.sum",
    "persistence/bob/go.sum",
    ".agents/skills/release-workflow/SKILL.md",
    ".agents/skills/docs-versioning-and-i18n/SKILL.md",
    "docs/runbooks/release.md",
    "AGENTS.md",
    "ROADMAP.md",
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
)


def tracked_files() -> list[str]:
    out = subprocess.check_output(
        ["git", "-c", "core.quotepath=false", "ls-files"],
        cwd=ROOT,
        text=True,
        encoding="utf-8",
    )
    return [line.strip() for line in out.splitlines() if line.strip()]


def is_excluded(rel: str, older_versions: list[str]) -> bool:
    if rel in EXCLUDED_EXACT or rel.startswith(EXCLUDED_PREFIXES):
        return True
    for old in older_versions:
        if rel in (f"docs/release-notes/{old}.md", f"docs/evidence/v{old}.md"):
            return True
    return False


def check_docusaurus_labels() -> list[str]:
    cfg_path = ROOT / "docs" / "site" / "docusaurus.config.js"
    text = cfg_path.read_text(encoding="utf-8")
    errors: list[str] = []
    if re.search(r"version\.released\.map\(\s*name\s*=>\s*\[\s*name\s*,\s*\{\s*label:\s*name\b", text):
        errors.append(
            "docs/site/docusaurus.config.js: released version labels omit the 'v' prefix "
            "(use `label: \\`v${name}\\`` to stay consistent with currentLabel)"
        )
    return errors


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--audit", action="store_true", help="print all non-archived occurrences of older versions")
    args = parser.parse_args(argv)

    product_version = (ROOT / "VERSION").read_text(encoding="utf-8-sig").strip()
    is_prerelease = "-" in product_version
    versions_file = ROOT / "docs" / "site" / "versions.json"
    released = json.loads(versions_file.read_text(encoding="utf-8")) if versions_file.is_file() else []
    older_versions = [v for v in released if v != product_version]

    violations: list[str] = []
    violations.extend(check_docusaurus_labels())

    dev_marker = f"{product_version}-dev"
    stale_patterns: dict[str, list[re.Pattern[str]]] = {}
    for old in older_versions:
        esc = re.escape(old)
        stale_patterns[old] = [
            re.compile(rf"github\.com/pangolin-framework/pangolin(?:/cmd/pangolin)?@v{esc}\b"),
            re.compile(rf"github\.com/pangolin-framework/pangolin\s+v{esc}\b"),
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

    audit_hits: list[str] = []
    for rel in tracked_files():
        if is_excluded(rel, older_versions):
            continue
        path = ROOT / rel
        if not path.is_file():
            continue
        try:
            text = path.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            continue
        for lineno, line in enumerate(text.splitlines(), 1):
            if not is_prerelease and dev_marker in line:
                violations.append(f"{rel}:{lineno}: stale prerelease marker {dev_marker!r} in stable release {product_version}")
            for old, patterns in stale_patterns.items():
                if old not in line:
                    continue
                if args.audit:
                    audit_hits.append(f"  [AUDIT] {rel}:{lineno}: {line.strip()}")
                if is_prerelease:
                    # During -dev cycles, active docs still track the latest stable install tag
                    # until the next release is cut; only enforce stale-old-version checks on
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

    if args.audit and audit_hits:
        print(f"Non-archived references to older versions {older_versions} ({len(audit_hits)} lines):")
        for hit in audit_hits:
            print(hit)

    if violations:
        print(f"FAIL: found {len(violations)} release version consistency violation(s):", file=sys.stderr)
        for v in violations:
            print(f"  - {v}", file=sys.stderr)
        return 1

    print(f"PASS: release version consistency verified for {product_version} (older released: {older_versions}).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
