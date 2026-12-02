"""Verify that all Go import paths referencing github.com/pangolin-framework/pangolin
inside Markdown documentation blocks exist in `go list ./...` (or sub-modules)."""
from __future__ import annotations

import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/pangolin-framework/pangolin"
SKIP_DIRS = {"node_modules", "build", ".docusaurus", ".cache", ".git", "vendor", "artifacts"}
IMPORT_RE = re.compile(r'"(github\.com/pangolin-framework/pangolin(?:/[A-Za-z0-9_./-]+)?)"')
FENCE_RE = re.compile(r"```go\s*\n(.*?)```", re.DOTALL)


def collect_valid_packages() -> set[str]:
    valid: set[str] = set()
    # Main module
    res = subprocess.run(
        ["go", "list", "./..."],
        cwd=ROOT,
        text=True,
        encoding="utf-8",
        capture_output=True,
        check=True,
    )
    for line in res.stdout.splitlines():
        pkg = line.strip()
        if pkg:
            valid.add(pkg)

    # Discover nested sub-modules (e.g. persistence/bob, examples/*)
    for gomod in ROOT.rglob("go.mod"):
        if gomod.parent == ROOT:
            continue
        if any(part in SKIP_DIRS for part in gomod.parts):
            continue
        sub = subprocess.run(
            ["go", "list", "./..."],
            cwd=gomod.parent,
            text=True,
            encoding="utf-8",
            capture_output=True,
        )
        if sub.returncode == 0:
            for line in sub.stdout.splitlines():
                pkg = line.strip()
                if pkg:
                    valid.add(pkg)
    return valid


def scan_markdown_files() -> list[Path]:
    targets: list[Path] = []
    for root_md in [ROOT / "README.md", ROOT / "AGENTS.md"]:
        if root_md.exists():
            targets.append(root_md)
    docs_dir = ROOT / "docs"
    if docs_dir.exists():
        for dirpath, dirnames, filenames in os.walk(docs_dir):
            dirnames[:] = [d for d in dirnames if d not in SKIP_DIRS]
            for fn in filenames:
                if fn.endswith(".md") or fn.endswith(".mdx"):
                    targets.append(Path(dirpath) / fn)
    return sorted(targets)


def main() -> int:
    valid_pkgs = collect_valid_packages()
    errors: list[str] = []
    checked_imports = 0

    for md in scan_markdown_files():
        text = md.read_text(encoding="utf-8", errors="replace")
        for match in FENCE_RE.finditer(text):
            block = match.group(1)
            block_start_line = text[: match.start()].count("\n") + 1
            for imp_match in IMPORT_RE.finditer(block):
                pkg = imp_match.group(1)
                checked_imports += 1
                if pkg not in valid_pkgs:
                    rel_line = block[: imp_match.start()].count("\n")
                    line_no = block_start_line + rel_line
                    rel_path = md.relative_to(ROOT).as_posix()
                    errors.append(f"{rel_path}:{line_no}: unknown Go import path {pkg!r}")

    if errors:
        print("FAIL: stale or invalid Go import paths in documentation:", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    print(f"PASS: verified {checked_imports} Go import path(s) across Markdown docs against {len(valid_pkgs)} real packages.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
