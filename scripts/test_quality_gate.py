"""Multi-dimensional Testing & Acceptance Standard Quality Gate (T1-T7).

Enforces panGOlin's raised testing & acceptance standard beyond the baseline
v0.1.0 90% / 12-prefix check:
  - T1: Raw overall statement coverage >= 92.00% AND every handwritten
        framework production package >= 90.00% (unrounded integer counts).
  - T2: Go native Fuzz* & property/invariant targets exist and pass smoke fuzzing.
  - T3: Adversarial & security negative test suites exist across all subsystems.
  - T4: Barrier-synchronized concurrency, -race, and fault-injection suites exist.
  - T5: Real 3-database portability & hostile-boundary suites (PG/MySQL/SQLite).
  - T6: Contract, archguard, standalone docs-example compile, E2E & drills.
  - T7: Benchmark compilation/smoke suites preventing performance test bit-rot.

Usage:
  python scripts/test_quality_gate.py --check-static
  python scripts/test_quality_gate.py --check-coverage <path/to/coverage.json>
  python scripts/test_quality_gate.py --run-fuzz [--fuzztime 2s]
  python scripts/test_quality_gate.py --run-bench
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import re
import subprocess
import sys
import time

import check_release_versions
import contracts

ROOT = contracts.ROOT
STANDARD_PATH = ROOT / "tests" / "quality" / "standard.json"
REQUIRED_DIMENSIONS = (
    "T1_unit_and_coverage",
    "T2_fuzz_and_property",
    "T3_adversarial_security",
    "T4_concurrency_race_fault",
    "T5_real_3db_portability",
    "T6_contract_archguard_docs_e2e",
    "T7_benchmark_and_resource_leak",
)


def load_standard(root: Path = ROOT) -> dict:
    path = root / "tests" / "quality" / "standard.json"
    if not path.is_file():
        raise ValueError(f"quality standard manifest missing: {path}")
    return json.loads(path.read_text(encoding="utf-8-sig"))


def _func_exists_in_pkg(root: Path, rel_pkg: str, func_name: str) -> bool:
    pkg_dir = root / rel_pkg
    if not pkg_dir.is_dir():
        return False
    pattern = re.compile(r"^func\s+" + re.escape(func_name) + r"\s*\(", re.M)
    for go_file in sorted(pkg_dir.glob("*_test.go")):
        text = go_file.read_text(encoding="utf-8-sig", errors="replace")
        if pattern.search(text):
            return True
    return False


def _has_any_benchmark(root: Path, rel_pkg: str) -> bool:
    pkg_dir = root / rel_pkg
    if not pkg_dir.is_dir():
        return False
    pattern = re.compile(r"^func\s+Benchmark[A-Za-z0-9_]+\s*\(", re.M)
    for go_file in sorted(pkg_dir.glob("*_test.go")):
        text = go_file.read_text(encoding="utf-8-sig", errors="replace")
        if pattern.search(text):
            return True
    return False


def _parse_target(entry: str) -> tuple[str, str]:
    if ":" not in entry:
        raise ValueError(f"invalid target format (expected pkg:Func): {entry!r}")
    pkg, func = entry.split(":", 1)
    pkg = pkg.strip().strip("/")
    func = func.strip()
    if not pkg or not func:
        raise ValueError(f"empty package or function in target: {entry!r}")
    return pkg, func


def check_static(root: Path = ROOT) -> dict:
    std = load_standard(root)
    overall_min = int(std.get("overall_statement_coverage_min", 0))
    pkg_min = int(std.get("framework_package_coverage_min", 0))
    if overall_min < 92 or pkg_min < 90:
        raise ValueError(
            f"quality thresholds must be >= 92% overall and >= 90% per package (got {overall_min}% / {pkg_min}%)"
        )

    prefixes = std.get("framework_package_prefixes") or []
    if not prefixes:
        raise ValueError("framework_package_prefixes must be non-empty")

    if (root / "go.mod").is_file():
        discovered_submods = sorted(s.rel_dir for s in check_release_versions.discover_publishable_submodules(root))
        declared_submods = sorted(std.get("optional_submodules") or [])
        if declared_submods != discovered_submods:
            raise ValueError(
                f"tests/quality/standard.json optional_submodules {declared_submods} does not match "
                f"dynamically discovered publishable Go sub-modules {discovered_submods}"
            )

    dims = std.get("dimensions") or {}
    missing_dims = [d for d in REQUIRED_DIMENSIONS if d not in dims]
    if missing_dims:
        raise ValueError("missing required test-type dimensions: " + ", ".join(missing_dims))

    missing_targets: list[str] = []

    fuzz_targets = dims["T2_fuzz_and_property"].get("fuzz_targets") or []
    if len(fuzz_targets) < 10:
        raise ValueError(f"T2_fuzz_and_property requires at least 10 Fuzz* targets, got {len(fuzz_targets)}")
    for entry in fuzz_targets:
        pkg, fn = _parse_target(entry)
        if not fn.startswith("Fuzz"):
            raise ValueError(f"T2 fuzz target must start with Fuzz: {entry}")
        if not _func_exists_in_pkg(root, pkg, fn):
            missing_targets.append(f"T2 {entry}")

    for dim_name in ("T3_adversarial_security", "T4_concurrency_race_fault", "T5_real_3db_portability"):
        targets = dims[dim_name].get("required_tests") or []
        if not targets:
            raise ValueError(f"{dim_name}.required_tests must be non-empty")
        for entry in targets:
            pkg, fn = _parse_target(entry)
            if not fn.startswith("Test"):
                raise ValueError(f"{dim_name} target must start with Test: {entry}")
            if not _func_exists_in_pkg(root, pkg, fn):
                missing_targets.append(f"{dim_name} {entry}")

    t6_checks = dims["T6_contract_archguard_docs_e2e"].get("required_scripts_or_tests") or []
    if not t6_checks:
        raise ValueError("T6_contract_archguard_docs_e2e.required_scripts_or_tests must be non-empty")
    for item in t6_checks:
        if ":" in item:
            pkg, fn = _parse_target(item)
            if not _func_exists_in_pkg(root, pkg, fn):
                missing_targets.append(f"T6 {item}")
        else:
            if not (root / item).is_file():
                missing_targets.append(f"T6 script {item}")

    bench_pkgs = dims["T7_benchmark_and_resource_leak"].get("benchmark_packages") or []
    if not bench_pkgs:
        raise ValueError("T7_benchmark_and_resource_leak.benchmark_packages must be non-empty")
    for pkg in bench_pkgs:
        if not _has_any_benchmark(root, pkg):
            missing_targets.append(f"T7 Benchmark* in {pkg}")

    if missing_targets:
        raise ValueError("missing declared quality-gate targets:\n  - " + "\n  - ".join(missing_targets))

    return {
        "status": "passed",
        "overall_statement_coverage_min": overall_min,
        "framework_package_coverage_min": pkg_min,
        "dimensions": len(REQUIRED_DIMENSIONS),
        "fuzz_targets": len(fuzz_targets),
        "adversarial_tests": len(dims["T3_adversarial_security"]["required_tests"]),
        "concurrency_tests": len(dims["T4_concurrency_race_fault"]["required_tests"]),
        "portability_tests": len(dims["T5_real_3db_portability"]["required_tests"]),
        "benchmark_packages": len(bench_pkgs),
    }


def _matches_prefix(rel_pkg: str, prefixes: list[str]) -> bool:
    for prefix in prefixes:
        if rel_pkg == prefix or rel_pkg.startswith(prefix + "/"):
            return True
    return False


def check_coverage(coverage_path: Path, root: Path = ROOT) -> dict:
    std = load_standard(root)
    overall_min = int(std["overall_statement_coverage_min"])
    pkg_min = int(std["framework_package_coverage_min"])
    prefixes = list(std["framework_package_prefixes"])
    exempt = set(std.get("per_package_exempt_packages") or [])

    data = json.loads(coverage_path.read_text(encoding="utf-8-sig"))
    overall = data.get("overall") or {}
    ov_cov = int(overall.get("covered_statements", 0))
    ov_tot = int(overall.get("total_statements", 0))
    if ov_tot <= 0 or ov_cov * 100 < ov_tot * overall_min:
        pct = (ov_cov * 100.0 / ov_tot) if ov_tot > 0 else 0.0
        raise ValueError(
            f"overall raw statement coverage {pct:.2f}% ({ov_cov}/{ov_tot}) is below raised {overall_min}.00% threshold"
        )

    module_prefix = contracts.MODULE + "/"
    packages = data.get("packages") or {}
    below: list[str] = []
    checked = 0
    for full_pkg, counts in sorted(packages.items()):
        if not full_pkg.startswith(module_prefix):
            continue
        rel = full_pkg[len(module_prefix):]
        if rel in exempt or not _matches_prefix(rel, prefixes):
            continue
        tot = int(counts.get("total_statements", 0))
        cov = int(counts.get("covered_statements", 0))
        if tot <= 0:
            continue
        checked += 1
        if cov * 100 < tot * pkg_min:
            pct = cov * 100.0 / tot
            below.append(f"{rel}: {pct:.2f}% ({cov}/{tot}) < {pkg_min}.00%")

    if below:
        raise ValueError(
            f"{len(below)} framework package(s) below {pkg_min}.00% raw statement coverage:\n  - "
            + "\n  - ".join(below)
        )

    return {
        "status": "passed",
        "overall_covered": ov_cov,
        "overall_total": ov_tot,
        "overall_percent": round(ov_cov * 100.0 / ov_tot, 2),
        "overall_min": overall_min,
        "checked_framework_packages": checked,
        "package_min": pkg_min,
    }


def run_fuzz(fuzztime: str = "2s", root: Path = ROOT) -> dict:
    std = load_standard(root)
    targets = std["dimensions"]["T2_fuzz_and_property"]["fuzz_targets"]
    env = contracts.go_environment(root)
    started = time.monotonic()
    for entry in targets:
        pkg, fn = _parse_target(entry)
        argv = ["go", "test", "-run=^$", f"-fuzz=^{fn}$", f"-fuzztime={fuzztime}", f"./{pkg}"]
        res = subprocess.run(argv, cwd=root, env=env, capture_output=True, text=True, encoding="utf-8", errors="replace")
        if res.returncode != 0:
            sys.stderr.write(res.stdout + res.stderr)
            raise RuntimeError(f"fuzz target failed: {entry}")
        print(f"[FUZZ PASS] {entry} ({fuzztime})", flush=True)
    return {"status": "passed", "targets": len(targets), "fuzztime": fuzztime, "seconds": round(time.monotonic() - started, 2)}


def run_bench(root: Path = ROOT) -> dict:
    std = load_standard(root)
    pkgs = std["dimensions"]["T7_benchmark_and_resource_leak"]["benchmark_packages"]
    env = contracts.go_environment(root)
    started = time.monotonic()
    for pkg in pkgs:
        argv = ["go", "test", "-run=^$", "-bench=.", "-benchtime=1x", f"./{pkg}"]
        res = subprocess.run(argv, cwd=root, env=env, capture_output=True, text=True, encoding="utf-8", errors="replace")
        if res.returncode != 0:
            sys.stderr.write(res.stdout + res.stderr)
            raise RuntimeError(f"benchmark smoke failed: {pkg}")
        print(f"[BENCH PASS] {pkg}", flush=True)
    return {"status": "passed", "packages": len(pkgs), "seconds": round(time.monotonic() - started, 2)}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="panGOlin 7-dimension testing & acceptance quality gate")
    parser.add_argument("--check-static", action="store_true", help="Verify standard.json and all declared targets exist")
    parser.add_argument("--check-coverage", type=Path, help="Enforce raised raw statement coverage on coverage.json")
    parser.add_argument("--run-fuzz", action="store_true", help="Run smoke fuzz campaign on all registered Fuzz* targets")
    parser.add_argument("--fuzztime", default="2s", help="Duration per fuzz target (default: 2s)")
    parser.add_argument("--run-bench", action="store_true", help="Smoke-run all registered Benchmark* packages (-benchtime=1x)")
    args = parser.parse_args(argv)

    if not any((args.check_static, args.check_coverage, args.run_fuzz, args.run_bench)):
        args.check_static = True

    results: dict[str, object] = {}
    if args.check_static:
        results["static"] = check_static(ROOT)
    if args.check_coverage:
        results["coverage"] = check_coverage(args.check_coverage, ROOT)
    if args.run_fuzz:
        results["fuzz"] = run_fuzz(args.fuzztime, ROOT)
    if args.run_bench:
        results["bench"] = run_bench(ROOT)
    print(json.dumps(results, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        raise SystemExit(1)
