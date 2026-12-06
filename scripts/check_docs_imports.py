"""Verify that all Go import paths referencing github.com/pangolin-framework/pangolin
inside Markdown documentation blocks exist in `go list ./...` (or sub-modules),
AND compile-check standalone `package example` Go snippets in active docs."""
from __future__ import annotations

import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/pangolin-framework/pangolin"
SKIP_DIRS = {"node_modules", "build", ".docusaurus", ".cache", ".git", "vendor", "artifacts"}
IMPORT_RE = re.compile(r'"(github\.com/pangolin-framework/pangolin(?:/[A-Za-z0-9_./-]+)?)"')
FENCE_RE = re.compile(r"```go\s*\n(.*?)```", re.DOTALL)
EXAMPLE_PKG_RE = re.compile(r"^\s*package\s+example\b", re.MULTILINE)
ACTIVE_DOCS_PREFIXES = (
    "docs/site/content/",
    "docs/site/i18n/en/docusaurus-plugin-content-docs/current/",
    "docs/site/i18n/ja-JP/docusaurus-plugin-content-docs/current/",
)


def collect_valid_packages() -> tuple[set[str], set[str]]:
    root_pkgs: set[str] = set()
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
            root_pkgs.add(pkg)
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
    return root_pkgs, valid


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


def compile_check_examples(snippets: list[tuple[str, int, str]]) -> list[str]:
    if not snippets:
        return []
    stage = ROOT / ".cache" / "docs-example-compile"
    if stage.exists():
        shutil.rmtree(stage)
    errors: list[str] = []
    try:
        pkg_dirs: list[tuple[str, str, int]] = []
        for idx, (rel_path, line_no, block) in enumerate(snippets):
            sub = stage / f"s{idx}"
            sub.mkdir(parents=True, exist_ok=True)
            (sub / "example.go").write_text(block, encoding="utf-8")
            pkg_dirs.append((f"./.cache/docs-example-compile/s{idx}", rel_path, line_no))
        # Fast-path: build all snippets in a single `go build` invocation!
        res = subprocess.run(
            ["go", "build", *[d for d, _, _ in pkg_dirs]],
            cwd=ROOT,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
        )
        if res.returncode != 0:
            # Isolate exact failing snippet(s) for actionable diagnostics.
            for pkg_dir, rel_path, line_no in pkg_dirs:
                one = subprocess.run(
                    ["go", "build", pkg_dir],
                    cwd=ROOT,
                    text=True,
                    encoding="utf-8",
                    errors="replace",
                    capture_output=True,
                )
                if one.returncode != 0:
                    detail = (one.stderr or one.stdout).strip().splitlines()
                    summary = "; ".join(line.strip() for line in detail[:4])
                    errors.append(f"{rel_path}:{line_no}: Go example failed to compile: {summary}")
    finally:
        shutil.rmtree(stage, ignore_errors=True)
    return errors


def main() -> int:
    root_pkgs, valid_pkgs = collect_valid_packages()
    errors: list[str] = []
    checked_imports = 0
    compile_targets: list[tuple[str, int, str]] = []

    for md in scan_markdown_files():
        rel_path = md.relative_to(ROOT).as_posix()
        text = md.read_text(encoding="utf-8", errors="replace")
        for match in FENCE_RE.finditer(text):
            block = match.group(1)
            block_start_line = text[: match.start()].count("\n") + 1
            block_imports: list[str] = []
            for imp_match in IMPORT_RE.finditer(block):
                pkg = imp_match.group(1)
                block_imports.append(pkg)
                checked_imports += 1
                if pkg not in valid_pkgs:
                    rel_line = block[: imp_match.start()].count("\n")
                    line_no = block_start_line + rel_line
                    errors.append(f"{rel_path}:{line_no}: unknown Go import path {pkg!r}")
            if (
                rel_path.startswith(ACTIVE_DOCS_PREFIXES)
                and EXAMPLE_PKG_RE.search(block)
                and "// docs:no-compile" not in block
                and block_imports
                and all(p in root_pkgs for p in block_imports)
            ):
                compile_targets.append((rel_path, block_start_line, block))

    if not errors:
        errors.extend(compile_check_examples(compile_targets))

    if errors:
        print("FAIL: documentation Go import/compile check failed:", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    print(
        f"PASS: verified {checked_imports} Go import path(s) across Markdown docs against "
        f"{len(valid_pkgs)} real packages and compiled {len(compile_targets)} standalone Go example(s)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
