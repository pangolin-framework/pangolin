"""Optional on-demand local CI verifier + fast pre-push release-safety guard.

Pre-push hook (.githooks/pre-push -> --check-prepush) runs in < 2 seconds and
enforces release safety WITHOUT requiring slow local Docker/CI runs:
  1. Never delete or move/overwrite any existing remote release tag (sum.golang.org immutability).
  2. Never push `main`/`rc` and release tags in the same push (strict two-stage release).
  3. Enforce `develop -> rc -> main` branch flow and dual-track tag ancestry
     (stable `vX.Y.Z` on `origin/main`, RC `vX.Y.Z-rc.N` on `origin/rc`; block `-dev` tags).
  4. Never push >3 tags together with a root release tag (GitHub Actions 3-tag trigger limit).
  5. Verify dynamic Go multi-module tag completeness and exact static version/go.mod consistency.

Heavy Linux -race / 3-DB / E2E / SignalR / Drills / Docs verification runs in
GitHub Actions Stage 1 (`ci.yml` + `docs.yml`). Developers may still invoke this
script on demand when debugging locally (`--mode fast|docs|release|ci`, `--only`,
`--pkg`, `--keep-compose`, `--down-compose`).
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import time

import check_go_get
import check_release_versions
import contracts
import test_runner

ROOT = contracts.ROOT
STAMP_DIR = ROOT / ".cache" / "local-ci"
TREE_STAMP_DIR = STAMP_DIR / "trees"
GATE_CACHE_DIR = STAMP_DIR / "gates"
LINUX_IMAGE = "pangolin-local-ci-runner:0.1.0"
LINUX_DOCKERFILE = "deploy/docker/Dockerfile.ci-runner"
LINUX_GOMOD_VOLUME = "pangolin-local-ci-gomod"
LINUX_GOCACHE_VOLUME = "pangolin-local-ci-gocache"
LINUX_NPM_VOLUME = "pangolin-local-ci-npm"
LIVE_SKIP_PATTERN = (
    "^(TestDurableDeliveryAcknowledge|"
    "TestLiveFanOutAckRejectAndClose|"
    "TestLiveAckWaitRedeliverySameConsumer|"
    "TestReceiverFanOutLifecycle|"
    "TestReceiverDrainDeadline|"
    "TestReceiverNoClientAckAndRedelivery|"
    "TestRealtimePublish|"
    "TestRealPostgresAdvisoryLock|"
    "TestCleanupStreamLive)"
)
DOCS_WATCH_PREFIXES = (
    "docs/site/",
    "examples/basics/",
    "examples/moduleapp/",
    "scripts/docs_examples.py",
    "scripts/check_docs_imports.py",
    "VERSION",
    ".github/workflows/docs.yml",
)
# Pure narrative/site files that cannot affect Go compilation, Go tests, Fuzz, or CLI builds.
# Updating release notes, evidence summaries, CHANGELOG, or docs/site never invalidates go_hash.
GO_HASH_EXCLUDED_PREFIXES = (
    "docs/evidence/",
    "docs/release-notes/",
    "docs/site/",
    "docs/guides/",
    "docs/runbooks/",
    "docs/reviews/",
    "docs/adr/",
    "docs/assets/",
    ".agents/",
)
GO_HASH_EXCLUDED_FILES = frozenset({
    "docs/README.md",
    "CHANGELOG.md",
    "README.md",
    "AGENTS.md",
    ".github/copilot-instructions.md",
    "tests/usecases/defects.md",
    "tests/usecases/README.md",
})
ATOMIC_GATES = (
    "contracts",
    "python",
    "go-host",
    "go-linux-fast",
    "go-linux-ci",
    "fuzz",
    "cli-fast",
    "cli-release",
    "docs",
)
GATE_SCOPE_KEY = {
    "contracts": "tree_sha",
    "python": "tree_sha",
    "go-host": "go_hash",
    "go-linux-fast": "go_hash",
    "go-linux-ci": "go_hash",
    "fuzz": "go_hash",
    "cli-fast": "go_hash",
    "cli-release": "go_hash",
    "docs": "docs_hash",
}
RELEASE_TARGETS = (
    ("linux", "amd64", ""),
    ("linux", "arm64", ""),
    ("darwin", "amd64", ""),
    ("darwin", "arm64", ""),
    ("windows", "amd64", ".exe"),
)
FAST_TARGETS = (
    ("linux", "amd64", ""),
    ("windows", "amd64", ".exe"),
)


def _git(*args: str, root: Path = ROOT) -> str:
    result = subprocess.run(
        ["git", "-c", "core.quotepath=false", *args],
        env=os.environ.copy(),
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=True,
    )
    return result.stdout.strip()


def _working_tree_clean(root: Path = ROOT) -> bool:
    return not _git("status", "--porcelain", root=root)


def _git_tree_sha(rev: str = "HEAD", root: Path = ROOT) -> str | None:
    probe = subprocess.run(
        ["git", "-c", "core.quotepath=false", "rev-parse", "--verify", "--quiet", f"{rev}^{{tree}}"],
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=check_release_versions._git_subprocess_env(),
    )
    if probe.returncode == 0:
        out = probe.stdout.strip()
        if re.fullmatch(r"[0-9a-f]{40}", out):
            return out
    return None


def _is_go_hash_excluded(rel: str) -> bool:
    if rel in GO_HASH_EXCLUDED_FILES:
        return True
    return any(rel.startswith(prefix) for prefix in GO_HASH_EXCLUDED_PREFIXES)


def _is_docs_hash_included(rel: str) -> bool:
    if rel == "README.md":
        return True
    return any(rel == prefix or rel.startswith(prefix) for prefix in DOCS_WATCH_PREFIXES)


def compute_scope_hashes(root: Path = ROOT) -> dict[str, str]:
    """Compute deterministic content hashes for full tree, Go/code scope, and docs scope.

    Pure documentation/evidence edits change tree_sha and docs_hash without invalidating
    go_hash, and identical-tree merges (--no-ff to main) share the exact same tree_sha.
    """
    top = subprocess.run(
        ["git", "-c", "core.quotepath=false", "rev-parse", "--show-toplevel"],
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=os.environ.copy(),
    )
    in_own_repo = top.returncode == 0 and Path(top.stdout.strip()).resolve() == root.resolve()
    files: list[str] = []
    if in_own_repo:
        listed = subprocess.run(
            ["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard"],
            cwd=root,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            env=os.environ.copy(),
        )
        if listed.returncode == 0:
            files = sorted({line.strip().replace("\\", "/") for line in listed.stdout.splitlines() if line.strip()})
    if not files:
        files = sorted(
            p.relative_to(root).as_posix()
            for p in root.rglob("*")
            if p.is_file() and not (set(p.relative_to(root).parts) & {".git", ".cache", "artifacts", "node_modules"})
        )
    full_h = hashlib.sha256()
    go_h = hashlib.sha256()
    docs_h = hashlib.sha256()
    for rel in files:
        if rel.startswith((".cache/", "artifacts/")):
            continue
        path = root / rel
        if not path.is_file():
            continue
        blob = hashlib.sha256(path.read_bytes()).hexdigest()
        entry = f"{rel}\0{blob}\n".encode("utf-8")
        full_h.update(entry)
        if not _is_go_hash_excluded(rel):
            go_h.update(entry)
        if _is_docs_hash_included(rel):
            docs_h.update(entry)
    clean = False
    if in_own_repo:
        try:
            clean = _working_tree_clean(root)
        except (OSError, subprocess.SubprocessError):
            clean = False
    git_tree = _git_tree_sha("HEAD", root) if (in_own_repo and clean) else None
    return {
        "tree_sha": git_tree or full_h.hexdigest(),
        "go_hash": go_h.hexdigest(),
        "docs_hash": docs_h.hexdigest(),
    }


def _gate_cache_dir(root: Path = ROOT) -> Path:
    override = os.getenv("PANGOLIN_LOCAL_CI_GATE_CACHE")
    if override:
        return Path(override)
    return root / ".cache" / "local-ci" / "gates"


def gate_cache_path(gate: str, scope_hash: str, root: Path = ROOT) -> Path:
    return _gate_cache_dir(root) / f"{gate}-{scope_hash}.json"


def is_gate_cached(gate: str, scope_hash: str, require_linux_docker: bool = False, root: Path = ROOT) -> bool:
    path = gate_cache_path(gate, scope_hash, root)
    if not path.is_file():
        return False
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (ValueError, OSError):
        return False
    if data.get("gate") != gate or data.get("scope_hash") != scope_hash:
        return False
    if require_linux_docker and not data.get("linux_docker"):
        return False
    return True


def record_gate_pass(gate: str, scope_hash: str, linux_docker: bool, root: Path = ROOT) -> Path:
    path = gate_cache_path(gate, scope_hash, root)
    path.parent.mkdir(parents=True, exist_ok=True)
    data = {
        "gate": gate,
        "scope_hash": scope_hash,
        "linux_docker": bool(linux_docker),
        "verified_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    }
    path.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    return path


def _changed_files_since_upstream(root: Path = ROOT) -> list[str]:
    for base in ("@{u}", "origin/main", "main"):
        probe = subprocess.run(
            ["git", "rev-parse", "--verify", "--quiet", base],
            cwd=root,
            capture_output=True,
            text=True, env=os.environ.copy())
        if probe.returncode == 0:
            diff = subprocess.run(
                ["git", "-c", "core.quotepath=false", "diff", "--name-only", f"{base}...HEAD"],
                cwd=root,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                env=os.environ.copy(),
            )
            status = subprocess.run(
                ["git", "-c", "core.quotepath=false", "status", "--porcelain"],
                cwd=root,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                env=os.environ.copy(),
            )
            files = [line.strip() for line in diff.stdout.splitlines() if line.strip()]
            for line in status.stdout.splitlines():
                if len(line) > 3:
                    files.append(line[3:].strip().split(" -> ")[-1])
            return sorted(set(files))
    return []


def docs_changed(changed_files: list[str]) -> bool:
    return any(
        path == prefix or path.startswith(prefix)
        for path in changed_files
        for prefix in DOCS_WATCH_PREFIXES
    )


def _npm_executable() -> str:
    candidates = ("npm.cmd", "npm") if os.name == "nt" else ("npm",)
    for name in candidates:
        found = shutil.which(name)
        if found:
            return found
    raise RuntimeError("npm not found in PATH; install Node.js 22.x to verify docs/site")


def _node_executable() -> str:
    found = shutil.which("node")
    if not found:
        raise RuntimeError("node not found in PATH; install Node.js 22.x to verify docs/site")
    return found


def _run_step(name: str, argv: list[str], cwd: Path = ROOT, env: dict[str, str] | None = None, capture: bool = False) -> str:
    started = time.monotonic()
    print(f"[RUN ] {name}", flush=True)
    merged_env = contracts.go_environment(ROOT)
    if env:
        merged_env.update(env)
    result = subprocess.run(
        argv,
        cwd=cwd,
        env=merged_env,
        capture_output=capture,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    elapsed = time.monotonic() - started
    if result.returncode != 0:
        if capture:
            if result.stdout:
                print(result.stdout, file=sys.stderr)
            if result.stderr:
                print(result.stderr, file=sys.stderr)
        raise RuntimeError(f"Step '{name}' failed with exit code {result.returncode} ({elapsed:.1f}s)")
    print(f"[PASS] {name} ({elapsed:.1f}s)", flush=True)
    return result.stdout if capture else ""


def run_static_contracts() -> None:
    _run_step("go mod download all", ["go", "mod", "download", "all"])
    _run_step("tools/check", ["go", "run", "./tools/check"])
    _run_step("contracts.py check", [sys.executable, "scripts/contracts.py", "check"])
    _run_step("release_manifest.py --check", [sys.executable, "scripts/release_manifest.py", "--check"])
    _run_step("template_bundle.py --check", [sys.executable, "scripts/template_bundle.py", "--check"])
    _run_step("check_release_versions.py", [sys.executable, "scripts/check_release_versions.py"])
    _run_step("check_go_get.py", [sys.executable, "scripts/check_go_get.py"])
    _run_step("test_quality_gate.py --check-static", [sys.executable, "scripts/test_quality_gate.py", "--check-static"])


def run_python_gate_tests() -> None:
    client_dir = ROOT / "examples" / "realtime" / "client"
    if not (client_dir / "node_modules").is_dir():
        _run_step(
            "examples/realtime/client npm ci --ignore-scripts",
            [_npm_executable(), "ci", "--ignore-scripts", "--no-audit", "--no-fund"],
            cwd=client_dir,
        )
    _run_step(
        "python tests/verification",
        [sys.executable, "-m", "unittest", "discover", "-s", "tests/verification", "-p", "test_*.py"],
    )


def run_go_portability_checks(pkgs: list[str] | None = None) -> None:
    if pkgs:
        _run_step(f"go test targeted ({' '.join(pkgs)})", ["go", "test", "-count=1", "-v", *pkgs])
        return
    go_dirs = contracts.go_packages(ROOT)
    unit_dirs = [p for p in go_dirs if not test_runner.is_usecase_package(p)]
    build_dirs = contracts.go_build_packages(ROOT)
    _run_step("go build (tracked packages)", ["go", "build", *build_dirs])
    _run_step("go vet (tracked packages)", ["go", "vet", *go_dirs])
    json_out = _run_step(
        "go test -json (service-free unit suite)",
        ["go", "test", "-count=1", "-json", "-skip", LIVE_SKIP_PATTERN, *unit_dirs],
        capture=True,
    )
    passed = test_runner.validate_tests(json_out)
    print(f"[PASS] validate_tests: {len(passed)} passed, 0 failed, 0 skipped", flush=True)
    if (ROOT / "tests" / "usecases").is_dir():
        uc_out = _run_step(
            "go test -json (392 black-box use-case suite)",
            ["go", "test", "-count=1", "-json", "./tests/usecases/..."],
            capture=True,
        )
        uc_passed = test_runner.validate_usecase_tests(uc_out)
        print(f"[PASS] validate_usecase_tests: {len(uc_passed)} passed, 0 failed, 0 unmarked skips", flush=True)
    for sub in check_release_versions.discover_publishable_submodules(ROOT):
        sub_dir = ROOT / sub.rel_dir
        _run_step(f"go test {sub.rel_dir} (optional sub-module)", ["go", "test", "-count=1", "./..."], cwd=sub_dir)
    _run_step("test_quality_gate.py --run-bench", [sys.executable, "scripts/test_quality_gate.py", "--run-bench"])


def run_fuzz_smoke() -> None:
    _run_step(
        "test_quality_gate.py --run-fuzz (1s smoke)",
        [sys.executable, "scripts/test_quality_gate.py", "--run-fuzz", "--fuzztime", "1s"],
    )


def run_cli_cross_builds(targets: tuple[tuple[str, str, str], ...]) -> None:
    with tempfile.TemporaryDirectory(prefix="pangolin-cli-check-", dir=ROOT / ".cache") as tmp:
        stage = Path(tmp)
        for goos, goarch, ext in targets:
            out = stage / f"pangolin_{goos}_{goarch}{ext}"
            _run_step(
                f"build cmd/pangolin ({goos}/{goarch})",
                ["go", "build", "-trimpath", "-o", str(out), "./cmd/pangolin"],
                env={"CGO_ENABLED": "0", "GOOS": goos, "GOARCH": goarch},
            )


def run_docs_checks(include_versioning: bool = True, include_examples: bool = True) -> None:
    _run_step("docs Go import path check", [sys.executable, "scripts/check_docs_imports.py"])
    site = ROOT / "docs" / "site"
    npm = _npm_executable()
    node = _node_executable()
    if not (site / "node_modules").is_dir():
        _run_step("docs/site npm ci", [npm, "ci", "--no-audit", "--no-fund"], cwd=site)
    _run_step("docs/site npm test", [npm, "test"], cwd=site)
    _run_step(
        "docs/site GitHub Pages subpath build (/pangolin/)",
        [npm, "run", "build"],
        cwd=site,
        env={"DOCS_URL": "https://pangolin-framework.github.io", "DOCS_BASE_URL": "/pangolin/"},
    )
    _run_step("docs/site root build (/)", [npm, "run", "build"], cwd=site)
    if include_versioning:
        _run_step("docs/site versioning proof", [node, "scripts/check-versioning.mjs"], cwd=site)
    if include_examples:
        _run_step("docs consumer examples", [sys.executable, "scripts/docs_examples.py"])


def _ensure_linux_runner_image() -> None:
    if not shutil.which("docker"):
        raise RuntimeError("docker CLI not found; Docker Desktop is required for Linux ext4 local CI")
    _run_step(
        f"ensure pinned Linux CI image ({LINUX_IMAGE})",
        [
            "docker", "build",
            "-f", str(ROOT / LINUX_DOCKERFILE),
            "--label", "dev.pangolin.owner=pangolin-framework",
            "--label", "dev.pangolin.purpose=local-ci-runner",
            "-t", LINUX_IMAGE,
            str(ROOT),
        ],
    )
    for volume in (LINUX_GOMOD_VOLUME, LINUX_GOCACHE_VOLUME, LINUX_NPM_VOLUME):
        subprocess.run(
            ["docker", "volume", "create", "--label", "dev.pangolin.owner=pangolin-framework", "--label", "dev.pangolin.purpose=local-ci-cache", volume],
            cwd=ROOT,
            capture_output=True,
            check=True,
        )


def run_in_linux_docker(
    mode: str,
    run_docs: bool,
    gates: list[str] | None = None,
    pkgs: list[str] | None = None,
    hashes: dict[str, str] | None = None,
) -> None:
    """Copy tracked+untracked repo files onto container-local Linux ext4 /work and run local_ci.py inside."""
    _ensure_linux_runner_image()
    gate_cache_host = _gate_cache_dir(ROOT)
    gate_cache_host.mkdir(parents=True, exist_ok=True)
    inner_flags = ["--in-container", "--no-stamp", "--mode", mode]
    if gates:
        inner_flags.extend(["--gates", ",".join(gates)])
    elif run_docs and mode == "fast":
        inner_flags.append("--docs")
    elif not run_docs and mode == "fast":
        inner_flags.append("--skip-docs")
    for pkg in (pkgs or []):
        inner_flags.extend(["--pkg", pkg])
    inner_cmd = " ".join(inner_flags)
    # Copy repo into native Linux ext4 /work (excluding host caches/artifacts/node_modules)
    # and mount a Linux ext4 named volume at /work/.cache/go-mod so BOTH source files and
    # downloaded Go module files are tested on a true case-sensitive Linux filesystem.
    script = (
        "set -eu\n"
        "mkdir -p /work/.cache/go-tmp\n"
        "tar -C /source "
        "--exclude='./.cache' --exclude='./artifacts' --exclude='./%TEMP%' "
        "--exclude='./docs/site/node_modules' --exclude='./docs/site/build' --exclude='./docs/site/.docusaurus' --exclude='./docs/site/.cache' "
        "--exclude='./examples/realtime/client/node_modules' "
        "-cf - . | tar -C /work -xf -\n"
        "cd /work\n"
        "git config --global --add safe.directory /work\n"
        "mkdir -p /work/.cache/go-mod /work/.cache/go-tmp /cache/go-build /cache/npm\n"
        "export GOCACHE=/cache/go-build\n"
        "export npm_config_cache=/cache/npm\n"
        "export PANGOLIN_LOCAL_CI_GATE_CACHE=/gate-cache\n"
        f"python3 scripts/local_ci.py {inner_cmd}\n"
    )
    docker_argv = [
        "docker", "run", "--rm",
        "--label", "dev.pangolin.owner=pangolin-framework",
        "--label", "dev.pangolin.purpose=local-ci-run",
        "-v", f"{ROOT}:/source:ro",
        "-v", f"{gate_cache_host}:/gate-cache",
        "-v", f"{LINUX_GOMOD_VOLUME}:/work/.cache/go-mod",
        "-v", f"{LINUX_GOCACHE_VOLUME}:/cache/go-build",
        "-v", f"{LINUX_NPM_VOLUME}:/cache/npm",
    ]
    if hashes:
        for key in ("tree_sha", "go_hash", "docs_hash"):
            if hashes.get(key):
                docker_argv.extend(["-e", f"PANGOLIN_LOCAL_CI_{key.upper()}={hashes[key]}"])
    docker_argv.extend([LINUX_IMAGE, "sh", "-c", script])
    label = ",".join(gates) if gates else mode
    _run_step(f"Linux ext4 Docker CI ({label})", docker_argv)


def _compose_cmd(project: str) -> list[str]:
    return [
        "docker", "compose", "-p", project,
        "-f", "deploy/compose/ci.yaml",
    ]


def down_docker_ci(project: str) -> None:
    if not re.fullmatch(r"pangolin-(?:verify|ci|release|realtime|dev|m[67])-[a-z0-9-]+", project):
        raise ValueError("Docker CI project must match pangolin-(verify|ci|release|dev)-*")
    _run_step(f"docker compose down ({project})", [*_compose_cmd(project), "down", "--volumes", "--rmi", "local"])


def run_docker_ci(
    project: str,
    race: bool,
    linux_container: bool = True,
    keep_compose: bool = False,
    pkgs: list[str] | None = None,
) -> None:
    if not re.fullmatch(r"pangolin-(?:verify|ci|release|realtime|dev|m[67])-[a-z0-9-]+", project):
        raise ValueError("Docker CI project must match pangolin-(verify|ci|release|dev)-*")
    compose = _compose_cmd(project)
    linux_sqlc = ROOT / ".cache" / "linux-bin" / "sqlc"
    if linux_container and not pkgs and not linux_sqlc.is_file():
        _ensure_linux_runner_image()
        linux_sqlc.parent.mkdir(parents=True, exist_ok=True)
        _run_step(
            "install Linux sqlc v1.31.1 inside Linux container",
            [
                "docker", "run", "--rm",
                "-v", f"{linux_sqlc.parent}:/out",
                "-v", f"{LINUX_GOMOD_VOLUME}:/gomod",
                "-v", f"{LINUX_GOCACHE_VOLUME}:/gocache",
                "-e", "GOBIN=/out",
                "-e", "GOMODCACHE=/gomod",
                "-e", "GOCACHE=/gocache",
                LINUX_IMAGE,
                "go", "install", "github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1",
            ],
        )
    _run_step(
        "build Linux test-idp fixture",
        ["go", "build", "-o", "artifacts/test-idp", "./internal/testkit/cmd/idp"],
        env={"CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "amd64"},
    )
    _run_step("docker compose up (isolated fixture)", [*compose, "up", "-d", "--build", "--wait", "--wait-timeout", "120"])
    fixture_env = {
        "PANGOLIN_PROJECT": project,
        "PANGOLIN_TEMPLATES_COMPOSE": "1",
        "PANGOLIN_REALTIME_DEMO_KEY": "local-ci-realtime-demo-key",
        "PANGOLIN_M1_ADMIN_DSN": "postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable",
        "PANGOLIN_M1_APP_DSN": "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable",
        "PANGOLIN_M1_WORKER_DSN": "postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable",
        "PANGOLIN_M1_NATS_URL": "nats://127.0.0.1:14322",
        "PANGOLIN_M1_ISSUER": "http://127.0.0.1:18180",
        "PANGOLIN_DATABASE_POSTGRES_DSN": "postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable",
        "PANGOLIN_DATABASE_MYSQL_DSN": "pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts",
        "PANGOLIN_TEST_MYSQL_DSN": "root:local-root-only@tcp(127.0.0.1:15543)/pangolin_db_contracts?parseTime=true&multiStatements=true",
        "PANGOLIN_REDIS_ADDR": "127.0.0.1:26379",
        "PANGOLIN_S3_ENDPOINT": "http://127.0.0.1:29000",
        "PANGOLIN_S3_BUCKET": "pangolin-uc-ci",
        "PANGOLIN_S3_ACCESS_KEY": "pangolin",
        "PANGOLIN_S3_SECRET_KEY": "pangolin-local-secret",
    }
    try:
        if pkgs:
            # Targeted package debugging against live Compose DBs/Broker: run ONLY the
            # requested Go package(s) — never the full 15-minute release gate or drills.
            if linux_container:
                _ensure_linux_runner_image()
                pkg_args = " ".join(shlex.quote(p) for p in pkgs)
                script = (
                    "set -eu\n"
                    "mkdir -p /work/.cache/go-tmp\n"
                    "tar -C /source "
                    "--exclude='./.cache' --exclude='./artifacts' --exclude='./%TEMP%' "
                    "--exclude='./docs/site/node_modules' --exclude='./docs/site/build' --exclude='./docs/site/.docusaurus' --exclude='./docs/site/.cache' "
                    "--exclude='./examples/realtime/client/node_modules' "
                    "-cf - . | tar -C /work -xf -\n"
                    "cd /work\n"
                    "mkdir -p /work/.cache/go-mod /work/.cache/go-tmp /cache/go-build\n"
                    "export GOMODCACHE=/work/.cache/go-mod GOCACHE=/cache/go-build GOTMPDIR=/work/.cache/go-tmp\n"
                    f"go test -v -count=1 -race -tags=integration {pkg_args}\n"
                )
                container_env = {
                    "PANGOLIN_M1_ADMIN_DSN": "postgres://pangolin_bootstrap:local-bootstrap-only@postgres:5432/pangolin_m0?sslmode=disable",
                    "PANGOLIN_M1_APP_DSN": "postgres://pangolin_app:local-app-only@postgres:5432/pangolin_m0?sslmode=disable",
                    "PANGOLIN_M1_WORKER_DSN": "postgres://pangolin_worker:local-worker-only@postgres:5432/pangolin_m0?sslmode=disable",
                    "PANGOLIN_M1_NATS_URL": "nats://nats:4222",
                    "PANGOLIN_M1_ISSUER": "http://127.0.0.1:18180",
                    "PANGOLIN_M1_TOKEN_URL": "http://test-idp:8080/token",
                    "PANGOLIN_JWKS_URL": "http://test-idp:8080/jwks.json",
                    "PANGOLIN_DATABASE_POSTGRES_DSN": "postgres://pangolin_app:local-app-only@postgres:5432/pangolin_m0?sslmode=disable",
                    "PANGOLIN_DATABASE_MYSQL_DSN": "pangolin_database:local-database-only@tcp(mysql:3306)/pangolin_db_contracts",
                    "PANGOLIN_TEST_MYSQL_DSN": "root:local-root-only@tcp(mysql:3306)/pangolin_db_contracts?parseTime=true&multiStatements=true",
                    "PANGOLIN_REDIS_ADDR": "redis:6379",
                    "PANGOLIN_S3_ENDPOINT": "http://s3:9000",
                    "PANGOLIN_S3_BUCKET": "pangolin-uc-ci",
                    "PANGOLIN_S3_ACCESS_KEY": "pangolin",
                    "PANGOLIN_S3_SECRET_KEY": "pangolin-local-secret",
                    "PANGOLIN_UC_DISPOSABLE_SERVICES": "1",
                    "CGO_ENABLED": "1",
                    "GOTOOLCHAIN": "local",
                }
                docker_argv = [
                    "docker", "run", "--rm", "--network", f"{project}_default",
                    "--label", "dev.pangolin.owner=pangolin-framework",
                    "--label", "dev.pangolin.purpose=local-ci-targeted",
                    "-v", f"{ROOT}:/source:ro",
                    "-v", f"{LINUX_GOMOD_VOLUME}:/work/.cache/go-mod",
                    "-v", f"{LINUX_GOCACHE_VOLUME}:/cache/go-build",
                ]
                for key, value in container_env.items():
                    docker_argv.extend(["-e", f"{key}={value}"])
                docker_argv.extend([LINUX_IMAGE, "sh", "-c", script])
                _run_step(f"targeted Linux integration go test ({', '.join(pkgs)})", docker_argv)
            else:
                go_argv = ["go", "test", "-v", "-count=1", "-tags=integration"]
                if race:
                    go_argv.append("-race")
                go_argv.extend(pkgs)
                _run_step(f"targeted host integration go test ({', '.join(pkgs)})", go_argv, env=fixture_env)
        elif linux_container:
            drills_dir = ROOT / "artifacts" / f"local-ci-drills-{project}"
            if drills_dir.exists():
                shutil.rmtree(drills_dir)
            _run_step(
                "host release drills (for Linux container adoption)",
                [sys.executable, "scripts/release_drills.py", "--output", str(drills_dir), "--project", project],
                env=fixture_env,
            )
            _run_step(
                "pinned Linux/amd64 OCI -race gate",
                [sys.executable, "scripts/linux_runner.py", "--project", project],
                env={**fixture_env, "PANGOLIN_DRILLS_DIR": str(drills_dir)},
            )
        else:
            verify_argv = [sys.executable, "scripts/verify.py", "verify", "--project", project]
            if race:
                verify_argv.append("--race")
            _run_step("verify.py", verify_argv, env=fixture_env)
    finally:
        if not keep_compose:
            subprocess.run([*compose, "down", "--volumes", "--rmi", "local"], cwd=ROOT, check=False)
        else:
            print(f"[KEEP] Keeping compose project '{project}' alive (tear down later with --down-compose).", flush=True)


def stamp_path(commit: str, root: Path = ROOT) -> Path:
    return root / ".cache" / "local-ci" / f"{commit}.json"


def tree_stamp_path(tree_sha: str, root: Path = ROOT) -> Path:
    return root / ".cache" / "local-ci" / "trees" / f"{tree_sha}.json"


def _merge_stamp_file(path: Path, key_field: str, key_value: str, commit: str, tree_sha: str | None, mode: str, docs_verified: bool, linux_docker: bool) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    data = {key_field: key_value, "commit": commit, "tree_sha": tree_sha, "modes": [], "docs_verified": False, "linux_docker": False}
    if path.is_file():
        try:
            existing = json.loads(path.read_text(encoding="utf-8"))
            if existing.get(key_field) == key_value:
                data = existing
        except (ValueError, OSError):
            pass
    modes = sorted(set(data.get("modes", [])) | {mode})
    data.update(
        commit=commit,
        tree_sha=tree_sha or data.get("tree_sha"),
        modes=modes,
        docs_verified=bool(data.get("docs_verified")) or docs_verified,
        linux_docker=bool(data.get("linux_docker")) or linux_docker,
        verified_at=datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    )
    data[key_field] = key_value
    path.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")
    return path


def record_stamp(
    commit: str,
    mode: str,
    docs_verified: bool,
    linux_docker: bool,
    root: Path = ROOT,
    tree_sha: str | None = None,
) -> Path:
    if tree_sha is None:
        tree_sha = _git_tree_sha(commit, root)
    path = _merge_stamp_file(stamp_path(commit, root), "commit", commit, commit, tree_sha, mode, docs_verified, linux_docker)
    if tree_sha:
        _merge_stamp_file(tree_stamp_path(tree_sha, root), "tree_sha", tree_sha, commit, tree_sha, mode, docs_verified, linux_docker)
    return path


def _validate_stamp_payload(
    data: dict,
    label: str,
    require_release: bool,
    require_docs: bool,
    require_linux_docker: bool,
) -> tuple[bool, str]:
    modes = set(data.get("modes") or [])
    if require_linux_docker and not data.get("linux_docker"):
        return False, f"Linux ext4 Docker verification required on {label} (do not pass --no-docker before pushing)"
    if require_release and "release" not in modes:
        return False, f"tag push requires 'python scripts/local_ci.py --mode release' on {label} (recorded modes: {sorted(modes)})"
    if require_docs and not data.get("docs_verified"):
        return False, f"docs changes require docs verification on {label} (run 'python scripts/local_ci.py --mode docs' or '--docs')"
    if not modes:
        return False, f"stamp for {label} records no completed modes"
    return True, f"verified modes={sorted(modes)} docs={bool(data.get('docs_verified'))} linux_docker={bool(data.get('linux_docker'))}"


def check_stamp(
    commit: str,
    require_release: bool = False,
    require_docs: bool = False,
    require_linux_docker: bool = True,
    root: Path = ROOT,
    tree_sha: str | None = None,
) -> tuple[bool, str]:
    candidates: list[tuple[Path, str, str]] = [(stamp_path(commit, root), "commit", commit)]
    if tree_sha:
        candidates.append((tree_stamp_path(tree_sha, root), "tree_sha", tree_sha))
    last_reason = f"no local CI pass stamp for commit {commit[:7]}"
    for path, field, expected in candidates:
        if not path.is_file():
            continue
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (ValueError, OSError) as error:
            last_reason = f"unreadable local CI stamp: {error}"
            continue
        if data.get(field) != expected:
            last_reason = f"stamp {field} mismatch for {commit[:7]}"
            continue
        ok, reason = _validate_stamp_payload(data, commit[:7], require_release, require_docs, require_linux_docker)
        if ok:
            via = f" via identical tree {tree_sha[:7]}" if field == "tree_sha" else ""
            return True, reason + via
        last_reason = reason
    return False, last_reason


GITHUB_MAX_TAGS_PER_PUSH = 3


def _classify_release_tag(remote_ref: str) -> tuple[str, bool, bool]:
    """Return `(tag_name, is_root_release_tag, is_submod_release_tag)`."""
    if not remote_ref.startswith("refs/tags/"):
        return "", False, False
    tag_name = remote_ref[len("refs/tags/"):]
    is_root = bool(check_release_versions.SEMVER_TAG_RE.fullmatch(tag_name))
    is_sub = bool(check_release_versions.SUBMODULE_TAG_RE.fullmatch(tag_name))
    return tag_name, is_root, is_sub


def _release_tag_kind(tag_name: str) -> tuple[str, str]:
    ver_tag = tag_name.rsplit("/", 1)[-1]
    return ver_tag, check_release_versions.classify_version(ver_tag)


def _check_tag_static_version(tag_name: str, target_commit: str, root: Path) -> list[str]:
    """Fast (< 1s) static version check at target_commit before publishing a release tag."""
    ver_tag, tag_kind = _release_tag_kind(tag_name)
    if tag_kind not in ("stable", "rc"):
        return [
            f"release tag {tag_name!r} uses unsupported version {ver_tag!r} ({tag_kind}); "
            "only stable (vX.Y.Z) and RC (vX.Y.Z-rc.N) tags may be pushed."
        ]
    tracked = set(check_release_versions.tracked_files(root=root, rev=target_commit))
    errors: list[str] = []
    if "VERSION" in tracked:
        version_text = check_release_versions._read_repo_file("VERSION", root=root, rev=target_commit).strip()
        if f"v{version_text}" != ver_tag:
            errors.append(
                f"release tag {tag_name!r} ({ver_tag}) does not match VERSION ({version_text!r}) at {target_commit[:7]}"
            )
        violations, _, _, _, _ = check_release_versions.check_version_consistency(
            root=root,
            rev=target_commit,
            include_untracked=False,
        )
        errors.extend(violations)
    elif "go.mod" in tracked:
        errors.extend(check_release_versions.check_submodule_go_mod_versions(ver_tag.lstrip("v"), root=root, rev=target_commit))
    return errors


def _validate_rc_branch_push(
    local_sha: str,
    remote_sha: str,
    remote_heads: dict[str, str],
    remote: str,
    root: Path,
) -> list[str]:
    del remote_sha, remote_heads, remote
    try:
        commit_sha = check_release_versions.deref_commit(local_sha, root=root)
        tracked = set(check_release_versions.tracked_files(root=root, rev=commit_sha))
    except (RuntimeError, ValueError, OSError) as exc:
        return [f"cannot inspect commit {local_sha[:7]} for refs/heads/rc: {exc}"]
    if "VERSION" in tracked:
        try:
            version_text = check_release_versions._read_repo_file("VERSION", root=root, rev=commit_sha).strip()
        except (RuntimeError, ValueError, OSError) as exc:
            return [f"cannot read VERSION at {commit_sha[:7]} for refs/heads/rc: {exc}"]
        kind = check_release_versions.classify_version(version_text)
        if kind not in ("rc", "stable"):
            return [
                f"refs/heads/rc rejects VERSION={version_text!r} ({kind}) at {commit_sha[:7]}; "
                "cut an RC version (X.Y.0-rc.N) or promoted stable version (X.Y.Z) before pushing to rc."
            ]
    return []


def _validate_main_branch_push(
    local_sha: str,
    remote_sha: str,
    remote_heads: dict[str, str],
    remote: str,
    root: Path,
) -> list[str]:
    del remote_sha
    try:
        commit_sha = check_release_versions.deref_commit(local_sha, root=root)
        tracked = set(check_release_versions.tracked_files(root=root, rev=commit_sha))
    except (RuntimeError, ValueError, OSError) as exc:
        return [f"cannot inspect commit {local_sha[:7]} for refs/heads/main: {exc}"]

    version_text: str | None = None
    if "VERSION" in tracked:
        try:
            version_text = check_release_versions._read_repo_file("VERSION", root=root, rev=commit_sha).strip()
        except (RuntimeError, ValueError, OSError) as exc:
            return [f"cannot read VERSION at {commit_sha[:7]} for refs/heads/main: {exc}"]
        kind = check_release_versions.classify_version(version_text)
        if kind != "stable":
            return [
                f"refs/heads/main rejects VERSION={version_text!r} ({kind}) at {commit_sha[:7]}; "
                "only stable versions (X.Y.Z) may be pushed to main."
            ]

    remote_main = remote_heads.get("main")
    if not remote_main or commit_sha == remote_main:
        return []

    try:
        parents = check_release_versions.commit_parents(commit_sha, root=root)
    except (RuntimeError, ValueError, OSError) as exc:
        return [f"cannot inspect parent commits of {commit_sha[:7]} for refs/heads/main: {exc}"]
    if len(parents) != 2 or parents[0] != remote_main:
        return [
            f"refs/heads/main requires a `--no-ff` merge commit on top of {remote}/main ({remote_main[:7]}); "
            f"got {len(parents)} parent(s) {[p[:7] for p in parents]} at {commit_sha[:7]}."
        ]

    parent2 = parents[1]
    merge_tree = _git_tree_sha(commit_sha, root=root)
    source_tree = _git_tree_sha(parent2, root=root)
    if not merge_tree or not source_tree or merge_tree != source_tree:
        return [
            f"refs/heads/main merge commit {commit_sha[:7]} tree ({(merge_tree or '?')[:7]}) "
            f"does not match its merged source commit {parent2[:7]} tree ({(source_tree or '?')[:7]}); "
            "do not add unverified edits in the merge commit, and sync any main hotfix back into rc before promoting rc to main."
        ]

    # Valid source A: promotion from remote `rc` branch.
    remote_rc = remote_heads.get("rc")
    if remote_rc and check_release_versions.is_ancestor(parent2, remote_rc, root=root):
        if version_text is not None:
            try:
                p2_tracked = set(check_release_versions.tracked_files(root=root, rev=parent2))
                if "VERSION" in p2_tracked:
                    p2_version = check_release_versions._read_repo_file("VERSION", root=root, rev=parent2).strip()
                    if p2_version != version_text:
                        return [
                            f"refs/heads/main merge source {parent2[:7]} has VERSION={p2_version!r}, "
                            f"expected {version_text!r}; promote and verify {version_text} on `rc` before merging to `main`."
                        ]
            except (RuntimeError, ValueError, OSError) as exc:
                return [f"cannot inspect VERSION on merge source {parent2[:7]}: {exc}"]
        return []

    # Valid source B: hotfix from remote `hotfix/vX.Y.Z` branch (must not smuggle ahead `develop`).
    if version_text is not None:
        hotfix_branch = f"hotfix/v{version_text}"
        remote_hotfix = remote_heads.get(hotfix_branch)
        if remote_hotfix and check_release_versions.is_ancestor(parent2, remote_hotfix, root=root):
            remote_dev = remote_heads.get("develop")
            if (
                remote_dev
                and not check_release_versions.is_ancestor(remote_dev, remote_main, root=root)
                and check_release_versions.is_ancestor(remote_dev, parent2, root=root)
            ):
                return [
                    f"refs/heads/main rejected {hotfix_branch} ({parent2[:7]}): it contains ahead commits from "
                    f"{remote}/develop ({remote_dev[:7]}). Do not disguise develop changes as a hotfix; merge develop into rc first."
                ]
            return []

    expected_hotfix = f"hotfix/v{version_text}" if version_text else "hotfix/vX.Y.Z"
    return [
        f"refs/heads/main merge source {parent2[:7]} is not on {remote}/rc or {remote}/{expected_hotfix}.",
        f"Valid paths: (1) promote via `rc` (`git push {remote} rc`, confirm CI green, then `git merge --no-ff rc -m \"release vX.Y.Z\" -m \"- <release details>\"`), "
        f"or (2) hotfix (`git push {remote} {expected_hotfix}`, confirm CI green, then `git merge --no-ff {expected_hotfix} -m \"release vX.Y.Z\" -m \"- <hotfix details>\"`).",
    ]


def _validate_branch_merge_messages(local_sha: str, remote_sha: str, remote: str, root: Path) -> list[str]:
    zero_sha = "0" * 40
    if remote_sha != zero_sha and contracts._git_commit_exists(root, remote_sha):
        exclude_args: tuple[str, ...] = ("--not", remote_sha)
    else:
        exclude_args = ("--not", f"--remotes={remote}")
    violations = contracts.collect_merge_policy_violations(root=root, target_rev=local_sha, exclude_args=exclude_args)
    return [f"{sha[:7]} ({title!r}): " + "; ".join(errs) for sha, title, errs in violations]


def _verify_prepush_stdin(root: Path = ROOT, remote: str = "origin") -> int:
    if os.getenv("PANGOLIN_SKIP_PREPUSH") == "1":
        print("[WARN] PANGOLIN_SKIP_PREPUSH=1 set; skipping pre-push release-safety guard.", file=sys.stderr)
        return 0
    zero_sha = "0" * 40
    lines = [line.strip() for line in sys.stdin.read().splitlines() if line.strip()]
    if not lines:
        return 0

    parsed_pushes: list[tuple[str, str, str, str]] = []
    staged_tag_commits: dict[str, str] = {}
    has_main_push = False
    has_rc_push = False
    has_release_tag_push = False
    has_root_release_tag_push = False

    for line in lines:
        parts = line.split()
        if len(parts) < 4:
            continue
        local_ref, local_sha, remote_ref, remote_sha = parts[:4]
        tag_name, is_root_tag, is_submod_tag = _classify_release_tag(remote_ref)
        is_release_tag = is_root_tag or is_submod_tag

        # Hard Lock 1a: NEVER allow deleting any published release tag (sum.golang.org is immutable).
        if local_sha == zero_sha:
            if is_release_tag:
                print(
                    f"[BLOCKED] Pre-push guard rejected deletion of release tag {tag_name!r}: "
                    "published Go module tags are immutable on proxy.golang.org / sum.golang.org.",
                    file=sys.stderr,
                )
                print(
                    "[POLICY ] Never delete or re-tag a published release. Cut the next patch version "
                    "(e.g. vX.Y.Z+1) with `retract` in go.mod instead.",
                    file=sys.stderr,
                )
                return 1
            continue  # deleting non-release branch/tag

        # Hard Lock 1b: NEVER allow force-moving/overwriting an existing remote release tag.
        if is_release_tag and remote_sha != zero_sha and remote_sha != local_sha:
            print(
                f"[BLOCKED] Pre-push guard rejected moving/overwriting existing remote release tag {tag_name!r} "
                f"({remote_sha[:7]} -> {local_sha[:7]}): Go module checksums on sum.golang.org are immutable.",
                file=sys.stderr,
            )
            print(
                "[POLICY ] Cut the next patch release with `retract` in go.mod instead of moving an existing tag.",
                file=sys.stderr,
            )
            return 1

        if is_release_tag:
            ver_tag, tag_kind = _release_tag_kind(tag_name)
            if tag_kind not in ("stable", "rc"):
                print(
                    f"[BLOCKED] Pre-push guard rejected release tag {tag_name!r}: version {ver_tag!r} ({tag_kind}) "
                    "is not publishable; only stable (vX.Y.Z) and RC (vX.Y.Z-rc.N) tags are allowed.",
                    file=sys.stderr,
                )
                return 1

        parsed_pushes.append((local_ref, local_sha, remote_ref, remote_sha))
        if remote_ref == "refs/heads/main":
            has_main_push = True
        elif remote_ref == "refs/heads/rc":
            has_rc_push = True
        if is_release_tag:
            has_release_tag_push = True
            if is_root_tag:
                has_root_release_tag_push = True
        if remote_ref.startswith("refs/tags/"):
            staged_tag_commits[tag_name] = check_release_versions.deref_commit(local_sha, root=root)

    # Hard Lock 2: Strict Two-Stage Release — NEVER push `main`/`rc` and release tags in the same push.
    if (has_main_push or has_rc_push) and has_release_tag_push:
        print(
            "[BLOCKED] Pre-push guard rejected pushing `main`/`rc` together with release tags in a single push.",
            file=sys.stderr,
        )
        print(
            "[POLICY ] Enforce strict two-stage release so remote CI passes before any immutable tag is published:\n"
            f"          Stable Stage 1 : git push {remote} main   (wait for GitHub Actions ci.yml + docs.yml green)\n"
            f"          Stable Stage 2a: git push {remote} <submod1>/vX.Y.Z <submod2>/vX.Y.Z ...\n"
            f"          Stable Stage 2b: git push {remote} vX.Y.Z\n"
            f"          RC     Stage 1 : git push {remote} rc     (wait for GitHub Actions ci.yml + docs.yml green)\n"
            f"          RC     Stage 2a: git push {remote} <submod1>/vX.Y.0-rc.N <submod2>/vX.Y.0-rc.N ...\n"
            f"          RC     Stage 2b: git push {remote} vX.Y.0-rc.N",
            file=sys.stderr,
        )
        return 1

    # Hard Lock 4: GitHub Actions silently skips `on: push: tags:` workflows when >3 tags are pushed together.
    if has_root_release_tag_push and len(staged_tag_commits) > GITHUB_MAX_TAGS_PER_PUSH:
        sub_tags = sorted(t for t in staged_tag_commits if check_release_versions.SUBMODULE_TAG_RE.fullmatch(t))
        root_tags = sorted(t for t in staged_tag_commits if check_release_versions.SEMVER_TAG_RE.fullmatch(t))
        print(
            f"[BLOCKED] Pre-push guard rejected pushing {len(staged_tag_commits)} tags together with root release tag "
            f"{root_tags}: GitHub Actions silently skips tag-triggered workflows when more than "
            f"{GITHUB_MAX_TAGS_PER_PUSH} tags are pushed at once.",
            file=sys.stderr,
        )
        print(
            "[HINT   ] Split Stage 2 into two commands:\n"
            f"          Stage 2a: git push {remote} {' '.join(sub_tags)}\n"
            f"          Stage 2b: git push {remote} {' '.join(root_tags)}",
            file=sys.stderr,
        )
        return 1

    remote_heads: dict[str, str] | None = None
    remote_tags: dict[str, str] | None = None
    if has_main_push or has_rc_push or has_release_tag_push:
        try:
            remote_heads = check_release_versions.list_remote_head_commits(remote, root=root)
        except RuntimeError as exc:
            print(f"[BLOCKED] Pre-push guard could not verify remote {remote!r} branches before pushing: {exc}", file=sys.stderr)
            return 1
    if has_release_tag_push:
        try:
            remote_tags = check_release_versions.list_remote_tag_commits(remote, root=root)
        except RuntimeError as exc:
            print(f"[BLOCKED] Pre-push guard could not verify remote {remote!r} state before pushing release tags: {exc}", file=sys.stderr)
            return 1

    for local_ref, local_sha, remote_ref, _remote_sha in parsed_pushes:
        tag_name, is_root_release_tag, is_submod_release_tag = _classify_release_tag(remote_ref)
        is_release_tag = is_root_release_tag or is_submod_release_tag
        if remote_ref == "refs/heads/main":
            branch_errors = _validate_main_branch_push(local_sha, _remote_sha, remote_heads or {}, remote, root)
            if branch_errors:
                print(f"[BLOCKED] Pre-push guard rejected {remote_ref}:", file=sys.stderr)
                for err in branch_errors:
                    print(f"          - {err}", file=sys.stderr)
                return 1
            merge_errors = _validate_branch_merge_messages(local_sha, _remote_sha, remote, root)
            if merge_errors:
                print(f"[BLOCKED] Pre-push guard rejected merge commit message(s) on {remote_ref}:", file=sys.stderr)
                for err in merge_errors:
                    print(f"          - {err}", file=sys.stderr)
                print('[HINT   ] Amend with: git commit --amend -m "<合併原因 Title>" -m "- <合併細節 Body>"', file=sys.stderr)
                return 1
            print(f"[OK] Pre-push branch-flow guard passed for {remote_ref} (full CI runs on GitHub Actions).", file=sys.stderr)
            continue
        if remote_ref == "refs/heads/rc":
            branch_errors = _validate_rc_branch_push(local_sha, _remote_sha, remote_heads or {}, remote, root)
            if branch_errors:
                print(f"[BLOCKED] Pre-push guard rejected {remote_ref}:", file=sys.stderr)
                for err in branch_errors:
                    print(f"          - {err}", file=sys.stderr)
                return 1
            merge_errors = _validate_branch_merge_messages(local_sha, _remote_sha, remote, root)
            if merge_errors:
                print(f"[BLOCKED] Pre-push guard rejected merge commit message(s) on {remote_ref}:", file=sys.stderr)
                for err in merge_errors:
                    print(f"          - {err}", file=sys.stderr)
                print('[HINT   ] Amend with: git commit --amend -m "<合併原因 Title>" -m "- <合併細節 Body>"', file=sys.stderr)
                return 1
            print(f"[OK] Pre-push branch-flow guard passed for {remote_ref} (full CI runs on GitHub Actions).", file=sys.stderr)
            continue
        if remote_ref.startswith("refs/heads/"):
            merge_errors = _validate_branch_merge_messages(local_sha, _remote_sha, remote, root)
            if merge_errors:
                print(f"[BLOCKED] Pre-push guard rejected merge commit message(s) on {remote_ref}:", file=sys.stderr)
                for err in merge_errors:
                    print(f"          - {err}", file=sys.stderr)
                print('[HINT   ] Amend with: git commit --amend -m "<合併原因 Title>" -m "- <合併細節 Body>"', file=sys.stderr)
                return 1
            print(f"[OK] Pre-push release-safety guard passed for {remote_ref} (full CI runs on GitHub Actions).", file=sys.stderr)
            continue
        if not is_release_tag:
            print(f"[OK] Pre-push release-safety guard passed for {remote_ref} (full CI runs on GitHub Actions).", file=sys.stderr)
            continue
        target_commit = staged_tag_commits[tag_name]

        # Hard Lock 1c: Double-check remote tag table so an existing remote release tag can never be moved.
        if remote_tags is not None and tag_name in remote_tags and remote_tags[tag_name] != target_commit:
            print(
                f"[BLOCKED] Pre-push guard rejected release tag {tag_name!r}: remote `{remote}` already has "
                f"{tag_name!r} at {remote_tags[tag_name][:7]}, refusing to move to {target_commit[:7]}.",
                file=sys.stderr,
            )
            return 1

        # Hard Lock 3: Dual-track release tag ancestry (stable -> origin/main, RC -> origin/rc).
        _, tag_kind = _release_tag_kind(tag_name)
        required_branch = "main" if tag_kind == "stable" else "rc"
        required_commit = (remote_heads or {}).get(required_branch)
        if not required_commit:
            print(
                f"[BLOCKED] Pre-push guard rejected release tag {tag_name!r}: remote `{remote}/{required_branch}` does not exist yet.\n"
                f"[POLICY ] Complete Stage 1 (`git push {remote} {required_branch}`) and confirm GitHub Actions CI passes first.",
                file=sys.stderr,
            )
            return 1
        if not check_release_versions.is_ancestor(target_commit, required_commit, root=root):
            print(
                f"[BLOCKED] Pre-push guard rejected release tag {tag_name!r}: commit {target_commit[:7]} is NOT "
                f"on remote `{remote}/{required_branch}` (currently at {required_commit[:7]}).",
                file=sys.stderr,
            )
            print(
                f"[POLICY ] Complete Stage 1 (`git push {remote} {required_branch}`) and verify GitHub Actions CI is green "
                "before pushing any release tag.",
                file=sys.stderr,
            )
            return 1

        # Fast static version & go.mod consistency check at target_commit (no Docker / no slow test run).
        version_errors = _check_tag_static_version(tag_name, target_commit, root=root)
        if version_errors:
            print(f"[BLOCKED] Pre-push guard rejected {remote_ref}: static version consistency check failed:", file=sys.stderr)
            for err in version_errors:
                print(f"          - {err}", file=sys.stderr)
            return 1

        if is_root_release_tag:
            tag_errors, discovered = check_release_versions.check_release_tags(
                tag_name,
                root=root,
                commit=target_commit,
                staged_refs=staged_tag_commits,
                check_remote=remote,
                remote_tags=remote_tags,
            )
            if tag_errors:
                print(f"[BLOCKED] Pre-push guard rejected {remote_ref}: incomplete Go multi-module release tags:", file=sys.stderr)
                for err in tag_errors:
                    print(f"          - {err}", file=sys.stderr)
                return 1
            if discovered:
                print(
                    f"[OK] Verified {len(discovered)} dynamically discovered Go sub-module tag(s) for {tag_name}: "
                    f"{[s.expected_tag(tag_name) for s in discovered]}",
                    file=sys.stderr,
                )
            try:
                root_mod_text = check_release_versions._read_repo_file("go.mod", root=root, rev=target_commit)
                root_mod_path, _ = check_release_versions.parse_go_mod(root_mod_text, source="go.mod")
            except (ValueError, RuntimeError, OSError):
                root_mod_path = ""
            if root_mod_path.startswith(("github.com/", "bitbucket.org/")):
                try:
                    check_go_get.verify_go_get(
                        root=root,
                        rev=target_commit,
                        version=tag_name,
                        verify_packages=False,
                    )
                except (RuntimeError, ValueError, OSError) as exc:
                    print(
                        f"[BLOCKED] Pre-push guard rejected {remote_ref}: real `go get` verification failed at {target_commit[:7]}:\n{exc}",
                        file=sys.stderr,
                    )
                    return 1
        elif is_submod_release_tag:
            sub_errors = check_release_versions.check_submodule_tag_push(
                tag_name,
                target_commit,
                root=root,
                staged_refs=staged_tag_commits,
                check_remote=remote,
                remote_tags=remote_tags,
            )
            if sub_errors:
                print(f"[BLOCKED] Pre-push guard rejected {remote_ref}:", file=sys.stderr)
                for err in sub_errors:
                    print(f"          - {err}", file=sys.stderr)
                return 1
        print(f"[OK] Pre-push release-safety guard passed for {remote_ref} -> {target_commit[:7]}.", file=sys.stderr)
    return 0


def _run_container_gates(gates: list[str], pkgs: list[str] | None, hashes: dict[str, str]) -> None:
    for gate in gates:
        if gate == "contracts":
            run_static_contracts()
        elif gate == "python":
            run_python_gate_tests()
        elif gate == "go-linux-fast":
            run_go_portability_checks(pkgs=pkgs)
        elif gate == "fuzz":
            run_fuzz_smoke()
        elif gate == "cli-fast":
            run_cli_cross_builds(FAST_TARGETS)
        elif gate == "cli-release":
            run_cli_cross_builds(RELEASE_TARGETS)
        elif gate == "docs":
            run_docs_checks(include_versioning=True, include_examples=True)
        else:
            raise ValueError(f"unsupported container gate: {gate}")
        if not pkgs and gate in GATE_SCOPE_KEY:
            scope_hash = hashes.get(GATE_SCOPE_KEY[gate], "")
            if scope_hash:
                record_gate_pass(gate, scope_hash, linux_docker=True, root=ROOT)
                if gate == "cli-release":
                    record_gate_pass("cli-fast", scope_hash, linux_docker=True, root=ROOT)


def _container_hashes() -> dict[str, str]:
    env_hashes = {
        "tree_sha": os.getenv("PANGOLIN_LOCAL_CI_TREE_SHA", ""),
        "go_hash": os.getenv("PANGOLIN_LOCAL_CI_GO_HASH", ""),
        "docs_hash": os.getenv("PANGOLIN_LOCAL_CI_DOCS_HASH", ""),
    }
    if all(env_hashes.values()):
        return env_hashes
    return compute_scope_hashes(ROOT)


def _filter_uncached_gates(gates: list[str], hashes: dict[str, str], require_linux_docker: bool, force: bool) -> list[str]:
    missing: list[str] = []
    for gate in gates:
        scope_hash = hashes[GATE_SCOPE_KEY[gate]]
        if not force and is_gate_cached(gate, scope_hash, require_linux_docker=require_linux_docker, root=ROOT):
            print(f"[CACHED PASS] {gate} ({GATE_SCOPE_KEY[gate]}={scope_hash[:12]})", flush=True)
        else:
            missing.append(gate)
    return missing


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mode", choices=("fast", "docs", "release", "ci"), default="fast")
    parser.add_argument("--docs", action="store_true", help="force running Docusaurus and consumer example checks in fast/ci mode")
    parser.add_argument("--skip-docs", action="store_true", help="skip docs checks even if docs files changed (not allowed in docs/release mode)")
    parser.add_argument("--no-docker", action="store_true", help="host-only quick check (cannot satisfy Linux ext4 pre-push stamp)")
    parser.add_argument("--host-only-ci", action="store_true", help="with --mode ci, run verify.py on host instead of inside Linux OCI container")
    parser.add_argument("--project", default="pangolin-verify-local", help="isolated Compose project name for --mode ci")
    parser.add_argument("--race", action="store_true", help="enable -race during --mode ci --host-only-ci")
    parser.add_argument("--only", action="append", default=[], help="run only specific atomic gate(s): " + ",".join(ATOMIC_GATES))
    parser.add_argument("--pkg", action="append", default=[], help="target specific Go package(s) for fast local debugging (implies --no-stamp)")
    parser.add_argument("--force", action="store_true", help="bypass atomic gate cache and re-run all selected gates")
    parser.add_argument("--keep-compose", action="store_true", help="keep Docker Compose fixture containers running after --mode ci for fast retries")
    parser.add_argument("--down-compose", action="store_true", help="tear down Docker Compose fixture containers for --project and exit")
    parser.add_argument("--no-stamp", action="store_true", help="do not write .cache/local-ci/<sha>.json stamp")
    parser.add_argument("--in-container", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--gates", default="", help=argparse.SUPPRESS)
    parser.add_argument("--check-prepush", action="store_true", help="internal entrypoint invoked by .githooks/pre-push")
    parser.add_argument("--remote", default="origin", help=argparse.SUPPRESS)
    args = parser.parse_args(argv)

    if args.check_prepush:
        return _verify_prepush_stdin(ROOT, remote=args.remote)
    if args.down_compose:
        down_docker_ci(args.project)
        return 0

    started = time.monotonic()
    docs_verified = False
    linux_docker_verified = False
    selected_only: list[str] = []
    for item in args.only:
        for part in item.split(","):
            part = part.strip()
            if part:
                if part not in ATOMIC_GATES:
                    parser.error(f"unknown gate '{part}'; choose from {', '.join(ATOMIC_GATES)}")
                selected_only.append(part)
    targeted_pkgs = list(args.pkg or [])
    if targeted_pkgs and not selected_only and not args.in_container:
        if args.mode == "ci":
            selected_only = ["go-linux-ci"]
        elif args.no_docker:
            selected_only = ["go-host"]
        else:
            selected_only = ["go-linux-fast"]
    try:
        if args.in_container:
            hashes = _container_hashes()
            if args.gates:
                gates = [g.strip() for g in args.gates.split(",") if g.strip()]
            elif args.mode == "docs":
                gates = ["docs"]
            elif args.mode == "release":
                gates = ["contracts", "python", "go-linux-fast", "fuzz", "cli-release", "docs"]
            else:
                gates = ["contracts", "python", "go-linux-fast", "cli-fast"]
                if args.docs:
                    gates.append("docs")
            _run_container_gates(gates, pkgs=targeted_pkgs or None, hashes=hashes)
            docs_verified = "docs" in gates
        elif selected_only:
            hashes = compute_scope_hashes(ROOT)
            host_gates = [g for g in selected_only if g == "go-host"]
            ci_gates = [g for g in selected_only if g == "go-linux-ci"]
            linux_gates = [g for g in selected_only if g not in ("go-host", "go-linux-ci")]
            if host_gates:
                if targeted_pkgs or args.force or not is_gate_cached("go-host", hashes["go_hash"], root=ROOT):
                    run_go_portability_checks(pkgs=targeted_pkgs or None)
                    if not targeted_pkgs:
                        record_gate_pass("go-host", hashes["go_hash"], linux_docker=False, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-host (go_hash={hashes['go_hash'][:12]})", flush=True)
            if ci_gates:
                if targeted_pkgs or args.force or not is_gate_cached("go-linux-ci", hashes["go_hash"], require_linux_docker=not args.host_only_ci, root=ROOT):
                    run_docker_ci(
                        args.project,
                        args.race,
                        linux_container=not args.host_only_ci,
                        keep_compose=args.keep_compose,
                        pkgs=targeted_pkgs or None,
                    )
                    if not args.host_only_ci and not targeted_pkgs:
                        record_gate_pass("go-linux-ci", hashes["go_hash"], linux_docker=True, root=ROOT)
                        record_gate_pass("go-linux-fast", hashes["go_hash"], linux_docker=True, root=ROOT)
                        record_gate_pass("contracts", hashes["tree_sha"], linux_docker=True, root=ROOT)
                        record_gate_pass("python", hashes["tree_sha"], linux_docker=True, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-linux-ci (go_hash={hashes['go_hash'][:12]})", flush=True)
            if linux_gates:
                to_run = linux_gates if (targeted_pkgs or args.force) else _filter_uncached_gates(linux_gates, hashes, require_linux_docker=not args.no_docker, force=False)
                if to_run:
                    if args.no_docker:
                        _run_container_gates(to_run, pkgs=targeted_pkgs or None, hashes=hashes)
                    else:
                        run_in_linux_docker(args.mode, run_docs="docs" in to_run, gates=to_run, pkgs=targeted_pkgs or None, hashes=hashes)
            elapsed = time.monotonic() - started
            print(f"[PASS] Targeted gates ({','.join(selected_only)}) passed in {elapsed:.1f}s.", flush=True)
            return 0
        else:
            hashes = compute_scope_hashes(ROOT)
            if args.mode == "docs":
                to_run = _filter_uncached_gates(["docs"], hashes, require_linux_docker=not args.no_docker, force=args.force)
                if to_run:
                    if args.no_docker:
                        run_docs_checks(include_versioning=True, include_examples=True)
                        record_gate_pass("docs", hashes["docs_hash"], linux_docker=False, root=ROOT)
                    else:
                        run_in_linux_docker("docs", run_docs=True, gates=to_run, hashes=hashes)
                linux_docker_verified = not args.no_docker
                docs_verified = True
            elif args.mode == "release":
                if args.force or not is_gate_cached("go-host", hashes["go_hash"], root=ROOT):
                    run_go_portability_checks()
                    record_gate_pass("go-host", hashes["go_hash"], linux_docker=False, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-host (go_hash={hashes['go_hash'][:12]})", flush=True)
                linux_gates = ["contracts", "python", "go-linux-fast", "fuzz", "cli-release", "docs"]
                to_run = _filter_uncached_gates(linux_gates, hashes, require_linux_docker=not args.no_docker, force=args.force)
                if to_run:
                    if args.no_docker:
                        for gate in to_run:
                            if gate == "contracts":
                                run_static_contracts()
                            elif gate == "python":
                                run_python_gate_tests()
                            elif gate == "go-linux-fast":
                                run_go_portability_checks()
                            elif gate == "fuzz":
                                run_fuzz_smoke()
                            elif gate == "cli-release":
                                run_cli_cross_builds(RELEASE_TARGETS)
                            elif gate == "docs":
                                run_docs_checks(include_versioning=True, include_examples=True)
                            record_gate_pass(gate, hashes[GATE_SCOPE_KEY[gate]], linux_docker=False, root=ROOT)
                    else:
                        run_in_linux_docker("release", run_docs="docs" in to_run, gates=to_run, hashes=hashes)
                linux_docker_verified = not args.no_docker
                docs_verified = True
            elif args.mode == "ci":
                if args.force or not is_gate_cached("go-host", hashes["go_hash"], root=ROOT):
                    run_go_portability_checks()
                    record_gate_pass("go-host", hashes["go_hash"], linux_docker=False, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-host (go_hash={hashes['go_hash'][:12]})", flush=True)
                if args.force or not is_gate_cached("go-linux-ci", hashes["go_hash"], require_linux_docker=not args.host_only_ci, root=ROOT):
                    run_docker_ci(args.project, args.race, linux_container=not args.host_only_ci, keep_compose=args.keep_compose)
                    if not args.host_only_ci:
                        record_gate_pass("go-linux-ci", hashes["go_hash"], linux_docker=True, root=ROOT)
                        record_gate_pass("go-linux-fast", hashes["go_hash"], linux_docker=True, root=ROOT)
                        record_gate_pass("contracts", hashes["tree_sha"], linux_docker=True, root=ROOT)
                        record_gate_pass("python", hashes["tree_sha"], linux_docker=True, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-linux-ci (go_hash={hashes['go_hash'][:12]})", flush=True)
                linux_docker_verified = not args.host_only_ci
                should_run_docs = args.docs or (not args.skip_docs and docs_changed(_changed_files_since_upstream(ROOT)))
                if should_run_docs:
                    to_run = _filter_uncached_gates(["docs"], hashes, require_linux_docker=True, force=args.force)
                    if to_run:
                        run_in_linux_docker("docs", run_docs=True, gates=to_run, hashes=hashes)
                    docs_verified = True
            else:  # fast
                should_run_docs = args.docs or (not args.skip_docs and docs_changed(_changed_files_since_upstream(ROOT)))
                if args.force or not is_gate_cached("go-host", hashes["go_hash"], root=ROOT):
                    run_go_portability_checks()
                    record_gate_pass("go-host", hashes["go_hash"], linux_docker=False, root=ROOT)
                else:
                    print(f"[CACHED PASS] go-host (go_hash={hashes['go_hash'][:12]})", flush=True)
                linux_gates = ["contracts", "python", "go-linux-fast", "cli-fast"]
                if should_run_docs:
                    linux_gates.append("docs")
                to_run = _filter_uncached_gates(linux_gates, hashes, require_linux_docker=not args.no_docker, force=args.force)
                if to_run:
                    if args.no_docker:
                        for gate in to_run:
                            if gate == "contracts":
                                run_static_contracts()
                            elif gate == "python":
                                run_python_gate_tests()
                            elif gate == "go-linux-fast":
                                run_go_portability_checks()
                            elif gate == "cli-fast":
                                run_cli_cross_builds(FAST_TARGETS)
                            elif gate == "docs":
                                run_docs_checks(include_versioning=True, include_examples=True)
                            record_gate_pass(gate, hashes[GATE_SCOPE_KEY[gate]], linux_docker=False, root=ROOT)
                    else:
                        run_in_linux_docker("fast", run_docs="docs" in to_run, gates=to_run, hashes=hashes)
                linux_docker_verified = not args.no_docker
                docs_verified = should_run_docs
    except (RuntimeError, ValueError, OSError, subprocess.CalledProcessError) as error:
        print(f"[FAIL] Local CI ({args.mode}) failed: {error}", file=sys.stderr)
        return 1

    elapsed = time.monotonic() - started
    if args.in_container:
        print(f"[PASS] In-container Linux ext4 CI ({args.mode}) passed in {elapsed:.1f}s.", flush=True)
        return 0
    commit = _git("rev-parse", "HEAD")
    clean = _working_tree_clean()
    if not args.no_stamp and not targeted_pkgs and clean:
        tree_sha = _git_tree_sha(commit, ROOT)
        path = record_stamp(commit, args.mode, docs_verified, linux_docker_verified, tree_sha=tree_sha)
        print(
            f"[PASS] Local CI ({args.mode}) passed in {elapsed:.1f}s; "
            f"recorded stamp {path.relative_to(ROOT)} (tree={(tree_sha or '')[:7]}, linux_docker={linux_docker_verified})",
            flush=True,
        )
    elif not clean:
        print(
            f"[PASS] Local CI ({args.mode}) passed in {elapsed:.1f}s "
            "(working tree dirty: commit first and re-run to record a pre-push stamp).",
            flush=True,
        )
    else:
        print(f"[PASS] Local CI ({args.mode}) passed in {elapsed:.1f}s.", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
