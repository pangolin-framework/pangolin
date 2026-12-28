#!/usr/bin/env python3
"""End-to-end `go get` installability verification for root and all Go sub-modules.

Exercises `cmd/go`'s real Git Smart HTTP -> `golang.org/x/mod/zip.Create` ->
`zip.Unzip` -> MVS dependency resolution -> package loading pipeline in an
isolated temporary consumer module (zero `replace` directives, fresh `GOMODCACHE`):

  1. Builds a disposable bare Git mirror of the target commit or live working
     tree (including uncommitted/untracked-unignored files) via Git alternates
     without touching the repository's `.git` index, objects, branches, or tags.
  2. Tags the candidate commit with `v<VERSION>` and `<submod>/v<VERSION>` for
     every dynamically discovered publishable Go sub-module, and serves the
     mirror over loopback Git Smart HTTP (`git http-backend`).
  3. Redirects `https://github.com/...` for the root module path to the local
     smart-HTTP endpoint via `GIT_CONFIG_*` while setting `GONOPROXY=<root_module>`
     so `cmd/go` MUST fetch the root module and every sub-module through its
     `direct` VCS + module zip packaging path.
  4. Runs real `go get` in a clean external consumer module (no `replace`),
     verifies the generated `@v/v<VERSION>.zip` archives exist in the fresh
     `GOMODCACHE`, and runs `go list <module>/...` from the unpacked zips.
  5. On publishable (stable and `-rc.N`) versions, verifies EVERY publishable sub-module
     individually in its own clean consumer module so cross-module `require`
     edges (with local `replace` ignored by Go) are proven installable.

Usage:
  python scripts/check_go_get.py
  python scripts/check_go_get.py --rev HEAD --version v0.9.1
"""
from __future__ import annotations

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from typing import Iterator
from urllib.parse import urlsplit

import check_release_versions

ROOT = Path(__file__).resolve().parents[1]

# Git hook / worktree / `-C` / `-c` environment variables exported by a parent
# `git push` process. If inherited, they bind child `git` invocations (both our
# bare-mirror setup and `cmd/go`'s internal VCS cache commands) to the outer
# repository or worktree instead of each subprocess's own `cwd`.
_GIT_LOCAL_ENV_VARS = (
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_COMMON_DIR",
    "GIT_CONFIG",
    "GIT_CONFIG_COUNT",
    "GIT_CONFIG_PARAMETERS",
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


def _sanitized_env() -> dict[str, str]:
    """Return a copy of `os.environ` cleared of parent Git hook/worktree bindings."""
    env = os.environ.copy()
    for key in _GIT_LOCAL_ENV_VARS:
        env.pop(key, None)
    for key in list(env):
        if key.startswith(("GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_")):
            env.pop(key, None)
    return env


def _escape_module_path(path: str) -> str:
    """Escape uppercase ASCII letters as `!<lower>` per golang.org/x/mod/module.EscapePath."""
    out: list[str] = []
    for ch in path:
        if "A" <= ch <= "Z":
            out.append("!" + ch.lower())
        else:
            out.append(ch)
    return "".join(out)


def _run(
    argv: list[str],
    *,
    cwd: Path,
    env: dict[str, str],
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        argv,
        cwd=cwd,
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )


def _checked(argv: list[str], *, cwd: Path, env: dict[str, str], context: str) -> str:
    proc = _run(argv, cwd=cwd, env=env)
    if proc.returncode != 0:
        detail = ((proc.stdout or "") + "\n" + (proc.stderr or "")).strip()
        raise RuntimeError(f"{context} failed (exit {proc.returncode}): {' '.join(argv)}\n{detail}")
    return proc.stdout


def _parse_go_directive(go_mod_text: str) -> str:
    for raw in go_mod_text.splitlines():
        line = raw.split("//", 1)[0].strip()
        if line.startswith("go "):
            parts = line.split()
            if len(parts) >= 2:
                return parts[1]
    return "1.27.0"


def _discover_cached_download_uris(root: Path) -> list[str]:
    """Return `file:///...` URIs for existing local Go module download caches."""
    candidates: list[Path] = [root / ".cache" / "go-mod" / "cache" / "download"]
    env_modcache = os.environ.get("GOMODCACHE", "").strip()
    if env_modcache:
        candidates.append(Path(env_modcache) / "cache" / "download")

    clean_env = _sanitized_env()
    clean_env.pop("GOMODCACHE", None)
    clean_env["GOTOOLCHAIN"] = "local"
    probe = _run(["go", "env", "GOMODCACHE"], cwd=root, env=clean_env)
    if probe.returncode == 0 and probe.stdout.strip():
        candidates.append(Path(probe.stdout.strip()) / "cache" / "download")

    seen: set[Path] = set()
    uris: list[str] = []
    for cand in candidates:
        try:
            resolved = cand.resolve()
        except OSError:
            continue
        if resolved in seen or not resolved.is_dir():
            continue
        seen.add(resolved)
        uris.append(resolved.as_uri())
    return uris


def _build_goproxy_chain(root: Path) -> str:
    uris = _discover_cached_download_uris(root)
    base_proxy = os.environ.get("GOPROXY", "").strip()
    if not base_proxy:
        clean_env = _sanitized_env()
        clean_env["GOTOOLCHAIN"] = "local"
        probe = _run(["go", "env", "GOPROXY"], cwd=root, env=clean_env)
        base_proxy = probe.stdout.strip() if probe.returncode == 0 and probe.stdout.strip() else "https://proxy.golang.org,direct"
    parts = [*uris, base_proxy]
    return "|".join(p for p in parts if p)


def _find_git_http_backend(cwd: Path) -> Path | None:
    proc = _run(["git", "--exec-path"], cwd=cwd, env=_sanitized_env())
    if proc.returncode != 0 or not proc.stdout.strip():
        return None
    exec_dir = Path(proc.stdout.strip())
    for name in ("git-http-backend.exe", "git-http-backend"):
        cand = exec_dir / name
        if cand.is_file():
            return cand
    return None


@contextmanager
def _serve_git_smart_http(project_root: Path, repo_name: str) -> Iterator[str]:
    """Serve `project_root/<repo_name>` over loopback Git Smart HTTP (`git http-backend`)."""
    backend = _find_git_http_backend(project_root)
    if backend is None:
        # Fallback to direct path if git-http-backend is absent on an exotic git install.
        yield (project_root / repo_name).resolve().as_posix()
        return

    class GitSmartHTTPHandler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: object) -> None:
            return

        def _handle(self) -> None:
            parsed = urlsplit(self.path)
            length = int(self.headers.get("Content-Length") or "0")
            body = self.rfile.read(length) if length > 0 else b""
            cgi_env = _sanitized_env()
            cgi_env.update({
                "GIT_PROJECT_ROOT": str(project_root),
                "GIT_HTTP_EXPORT_ALL": "1",
                "PATH_INFO": parsed.path,
                "QUERY_STRING": parsed.query,
                "REQUEST_METHOD": self.command,
                "REMOTE_ADDR": "127.0.0.1",
            })
            if "Content-Type" in self.headers:
                cgi_env["CONTENT_TYPE"] = self.headers["Content-Type"]
            if length > 0:
                cgi_env["CONTENT_LENGTH"] = str(length)
            proc = subprocess.run(
                [str(backend)],
                cwd=project_root,
                env=cgi_env,
                input=body,
                capture_output=True,
            )
            raw = proc.stdout
            sep = b"\r\n\r\n" if b"\r\n\r\n" in raw else b"\n\n"
            header_blob, payload = raw.split(sep, 1) if sep in raw else (b"", raw)
            status_code = 200
            out_headers: list[tuple[str, str]] = []
            for hline in header_blob.decode("iso-8859-1", errors="replace").splitlines():
                if ":" not in hline:
                    continue
                k, v = hline.split(":", 1)
                k_clean, v_clean = k.strip(), v.strip()
                if k_clean.lower() == "status":
                    try:
                        status_code = int(v_clean.split()[0])
                    except (ValueError, IndexError):
                        status_code = 500
                else:
                    out_headers.append((k_clean, v_clean))
            self.send_response(status_code)
            for k, v in out_headers:
                self.send_header(k, v)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            if payload:
                self.wfile.write(payload)

        def do_GET(self) -> None:
            self._handle()

        def do_POST(self) -> None:
            self._handle()

    server = ThreadingHTTPServer(("127.0.0.1", 0), GitSmartHTTPHandler)
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{port}/{repo_name}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2.0)


def _prepare_candidate_bare_repo(
    root: Path,
    bare_dir: Path,
    tmp_base: Path,
    *,
    rev: str | None,
    root_tag: str,
    submodule_dirs: list[str],
) -> str:
    """Populate `bare_dir` with the candidate tree and synthetic release tags."""
    git_env = _sanitized_env()
    git_env.update({
        "GIT_AUTHOR_NAME": "panGOlin CI",
        "GIT_AUTHOR_EMAIL": "ci@pangolin.local",
        "GIT_COMMITTER_NAME": "panGOlin CI",
        "GIT_COMMITTER_EMAIL": "ci@pangolin.local",
    })

    common_probe = _run(["git", "-c", "core.quotepath=false", "rev-parse", "--git-common-dir"], cwd=root, env=git_env)
    in_git = common_probe.returncode == 0 and bool(common_probe.stdout.strip())
    if in_git:
        ignore_probe = _run(["git", "-c", "core.quotepath=false", "check-ignore", "-q", "."], cwd=root, env=git_env)
        if ignore_probe.returncode == 0:
            in_git = False

    _checked(["git", "init", "--bare", "--quiet", str(bare_dir)], cwd=tmp_base, env=git_env, context="git init --bare")

    candidate_tags = {root_tag, *(f"{sub}/{root_tag}" for sub in submodule_dirs)}

    if in_git:
        raw_common = Path(common_probe.stdout.strip())
        common_dir = raw_common.resolve() if raw_common.is_absolute() else (root / raw_common).resolve()
        alternates = bare_dir / "objects" / "info" / "alternates"
        alternates.parent.mkdir(parents=True, exist_ok=True)
        alternates.write_text((common_dir / "objects").as_posix() + "\n", encoding="utf-8", newline="\n")

        refs_out = _run(
            ["git", "-c", "core.quotepath=false", "for-each-ref", "--format=%(objectname) %(refname)", "refs/tags"],
            cwd=root,
            env=git_env,
        )
        if refs_out.returncode == 0 and refs_out.stdout.strip():
            packed_lines = ["# pack-refs with: peeled fully-peeled sorted"]
            for line in refs_out.stdout.splitlines():
                parts = line.strip().split()
                if len(parts) != 2:
                    continue
                sha, refname = parts
                short_tag = refname[len("refs/tags/"):] if refname.startswith("refs/tags/") else refname
                if short_tag in candidate_tags:
                    continue
                packed_lines.append(f"{sha} {refname}")
            if len(packed_lines) > 1:
                (bare_dir / "packed-refs").write_text("\n".join(packed_lines) + "\n", encoding="utf-8", newline="\n")

        if rev:
            candidate_commit = _checked(
                ["git", "-c", "core.quotepath=false", "rev-parse", "--verify", f"{rev}^{{commit}}"],
                cwd=root,
                env=git_env,
                context=f"resolve revision {rev}",
            ).strip()
        else:
            status = _checked(
                ["git", "-c", "core.quotepath=false", "status", "--porcelain"],
                cwd=root,
                env=git_env,
                context="git status",
            ).strip()
            if not status:
                candidate_commit = _checked(
                    ["git", "-c", "core.quotepath=false", "rev-parse", "--verify", "HEAD^{commit}"],
                    cwd=root,
                    env=git_env,
                    context="resolve HEAD",
                ).strip()
            else:
                temp_index = tmp_base / "candidate.index"
                idx_env = git_env.copy()
                idx_env["GIT_INDEX_FILE"] = str(temp_index)
                idx_env["GIT_OBJECT_DIRECTORY"] = str(bare_dir / "objects")
                idx_env["GIT_ALTERNATE_OBJECT_DIRECTORIES"] = str(common_dir / "objects")
                head_probe = _run(["git", "rev-parse", "--verify", "--quiet", "HEAD"], cwd=root, env=git_env)
                parent_args: list[str] = []
                if head_probe.returncode == 0 and head_probe.stdout.strip():
                    head_sha = head_probe.stdout.strip()
                    _checked(["git", "read-tree", head_sha], cwd=root, env=idx_env, context="git read-tree")
                    parent_args = ["-p", head_sha]
                _checked(["git", "-c", "core.quotepath=false", "add", "-A"], cwd=root, env=idx_env, context="stage candidate working tree")
                tree_sha = _checked(["git", "write-tree"], cwd=root, env=idx_env, context="git write-tree").strip()
                candidate_commit = _checked(
                    ["git", "commit-tree", tree_sha, *parent_args, "-m", f"ci go-get candidate {root_tag}"],
                    cwd=bare_dir,
                    env=git_env,
                    context="git commit-tree",
                ).strip()
    else:
        work_copy = tmp_base / "work-src"
        shutil.copytree(
            root,
            work_copy,
            ignore=shutil.ignore_patterns(".git", ".cache", "artifacts", "node_modules"),
        )
        _checked(["git", "init", "-b", "main", "--quiet"], cwd=work_copy, env=git_env, context="init plain fixture git")
        _checked(["git", "add", "-A"], cwd=work_copy, env=git_env, context="stage plain fixture")
        _checked(["git", "commit", "--quiet", "-m", "fixture"], cwd=work_copy, env=git_env, context="commit plain fixture")
        alternates = bare_dir / "objects" / "info" / "alternates"
        alternates.parent.mkdir(parents=True, exist_ok=True)
        alternates.write_text((work_copy / ".git" / "objects").resolve().as_posix() + "\n", encoding="utf-8", newline="\n")
        candidate_commit = _checked(["git", "rev-parse", "HEAD"], cwd=work_copy, env=git_env, context="fixture HEAD").strip()

    _checked(["git", "update-ref", "refs/heads/main", candidate_commit], cwd=bare_dir, env=git_env, context="set main ref")
    _checked(["git", "symbolic-ref", "HEAD", "refs/heads/main"], cwd=bare_dir, env=git_env, context="set bare HEAD")
    for tag in sorted(candidate_tags):
        _checked(["git", "update-ref", f"refs/tags/{tag}", candidate_commit], cwd=bare_dir, env=git_env, context=f"tag {tag}")

    return candidate_commit


def _repo_origin_url(module_path: str) -> str:
    """Derive the VCS origin URL cmd/go resolves for `module_path` (e.g. https://github.com/org/repo)."""
    parts = module_path.split("/")
    if len(parts) >= 3 and parts[0] in ("github.com", "bitbucket.org"):
        return f"https://{parts[0]}/{parts[1]}/{parts[2]}"
    return f"https://{module_path}"


def verify_go_get(
    root: Path = ROOT,
    *,
    rev: str | None = None,
    version: str | None = None,
    verify_packages: bool = True,
) -> dict[str, object]:
    """Verify root module and all publishable sub-modules can be installed via real `go get`."""
    started = time.monotonic()
    root = Path(root).resolve()

    root_mod_text = check_release_versions._read_repo_file("go.mod", root=root, rev=rev)
    root_module, _ = check_release_versions.parse_go_mod(root_mod_text, source="go.mod")
    go_directive = _parse_go_directive(root_mod_text)

    if version is None:
        raw_ver = check_release_versions._read_repo_file("VERSION", root=root, rev=rev).strip()
        root_tag = raw_ver if raw_ver.startswith("v") else f"v{raw_ver}"
    else:
        root_tag = version if version.startswith("v") else f"v{version}"

    if not check_release_versions.SEMVER_TAG_RE.fullmatch(root_tag):
        raise ValueError(f"invalid SemVer version for go get verification: {root_tag!r}")

    use_isolated = check_release_versions.is_publishable_version(root_tag)
    submodules = check_release_versions.discover_publishable_submodules(root=root, rev=rev)
    sub_dirs = [s.rel_dir for s in submodules]
    all_modules = [root_module, *(s.module_path for s in submodules)]

    goproxy_chain = _build_goproxy_chain(root)
    origin_url = _repo_origin_url(root_module)

    with tempfile.TemporaryDirectory(prefix="pg-goget-") as tmp:
        tmp_base = Path(tmp).resolve()
        repo_name = "origin.git"
        bare_dir = tmp_base / repo_name
        fresh_modcache = tmp_base / "gomodcache"
        go_tmp = tmp_base / "gotmp"
        fresh_modcache.mkdir(parents=True, exist_ok=True)
        go_tmp.mkdir(parents=True, exist_ok=True)

        candidate_commit = _prepare_candidate_bare_repo(
            root,
            bare_dir,
            tmp_base,
            rev=rev,
            root_tag=root_tag,
            submodule_dirs=sub_dirs,
        )

        with _serve_git_smart_http(tmp_base, repo_name) as local_git_url:
            go_env = _sanitized_env()
            go_env.update({
                "GOMODCACHE": str(fresh_modcache),
                "GOTMPDIR": str(go_tmp),
                "GOPROXY": goproxy_chain,
                "GONOPROXY": root_module,
                "GONOSUMDB": "*",
                "GOSUMDB": "off",
                "GOWORK": "off",
                "GOTOOLCHAIN": "local",
                "GIT_TERMINAL_PROMPT": "0",
                "GIT_CONFIG_COUNT": "1",
                "GIT_CONFIG_KEY_0": f"url.{local_git_url}.insteadOf",
                "GIT_CONFIG_VALUE_0": origin_url,
            })

            try:
                # 1. Verify standalone `go get <root_module>@<root_tag>` in a clean consumer module.
                root_consumer = tmp_base / "consumer-root"
                root_consumer.mkdir()
                (root_consumer / "go.mod").write_text(
                    f"module example.com/pangolin-goget-root\n\ngo {go_directive}\n",
                    encoding="utf-8",
                    newline="\n",
                )
                _checked(
                    ["go", "get", f"{root_module}@{root_tag}"],
                    cwd=root_consumer,
                    env=go_env,
                    context=f"go get {root_module}@{root_tag}",
                )
                if verify_packages:
                    _checked(
                        ["go", "get", f"{root_module}/...@{root_tag}"],
                        cwd=root_consumer,
                        env=go_env,
                        context=f"go get {root_module}/...@{root_tag}",
                    )
                    _checked(
                        ["go", "list", f"{root_module}/..."],
                        cwd=root_consumer,
                        env=go_env,
                        context=f"go list {root_module}/...",
                    )

                # 2. Verify all publishable Go sub-modules via real `go get`.
                if submodules:
                    if use_isolated:
                        for idx, sub in enumerate(submodules):
                            sub_consumer = tmp_base / f"consumer-sub-{idx}"
                            sub_consumer.mkdir()
                            (sub_consumer / "go.mod").write_text(
                                f"module example.com/pangolin-goget-sub-{idx}\n\ngo {go_directive}\n",
                                encoding="utf-8",
                                newline="\n",
                            )
                            _checked(
                                ["go", "get", f"{sub.module_path}@{root_tag}"],
                                cwd=sub_consumer,
                                env=go_env,
                                context=f"go get {sub.module_path}@{root_tag}",
                            )
                            if verify_packages:
                                _checked(
                                    ["go", "get", f"{sub.module_path}/...@{root_tag}"],
                                    cwd=sub_consumer,
                                    env=go_env,
                                    context=f"go get {sub.module_path}/...@{root_tag}",
                                )
                                _checked(
                                    ["go", "list", f"{sub.module_path}/..."],
                                    cwd=sub_consumer,
                                    env=go_env,
                                    context=f"go list {sub.module_path}/...",
                                )
                    else:
                        all_consumer = tmp_base / "consumer-all-dev"
                        all_consumer.mkdir()
                        (all_consumer / "go.mod").write_text(
                            f"module example.com/pangolin-goget-dev\n\ngo {go_directive}\n",
                            encoding="utf-8",
                            newline="\n",
                        )
                        suffix = "/..." if verify_packages else ""
                        targets = [f"{m}{suffix}@{root_tag}" for m in all_modules]
                        _checked(
                            ["go", "get", *targets],
                            cwd=all_consumer,
                            env=go_env,
                            context=f"go get all modules @{root_tag}",
                        )
                        if verify_packages:
                            pkg_patterns = [f"{s.module_path}/..." for s in submodules]
                            _checked(
                                ["go", "list", *pkg_patterns],
                                cwd=all_consumer,
                                env=go_env,
                                context=f"go list sub-modules @{root_tag}",
                            )

                # 3. Fail-closed proof that cmd/go genuinely built and cached `.zip` archives
                # for the root module and every publishable sub-module in the fresh GOMODCACHE.
                for mod_path in all_modules:
                    escaped = _escape_module_path(mod_path)
                    zip_path = fresh_modcache / "cache" / "download" / escaped / "@v" / f"{root_tag}.zip"
                    if not zip_path.is_file() or zip_path.stat().st_size == 0:
                        raise RuntimeError(
                            f"expected module zip archive was not produced by go get: {zip_path}"
                        )
            finally:
                _run(["go", "clean", "-modcache"], cwd=tmp_base, env=go_env)

    elapsed = round(time.monotonic() - started, 2)
    return {
        "status": "passed",
        "version": root_tag,
        "commit": candidate_commit,
        "modules_verified": all_modules,
        "mode": "per-module-isolated" if use_isolated else "co-versioned-prerelease",
        "seconds": elapsed,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rev", default=None, help="git revision to verify (defaults to live working tree)")
    parser.add_argument("--version", default=None, help="override candidate SemVer tag (defaults to v<VERSION>)")
    parser.add_argument("--skip-package-list", action="store_true", help="only verify `go get` download/zip without `go list ./...`")
    args = parser.parse_args(argv)

    try:
        result = verify_go_get(
            ROOT,
            rev=args.rev,
            version=args.version,
            verify_packages=not args.skip_package_list,
        )
    except (RuntimeError, ValueError, OSError) as exc:
        print(f"FAIL: go get installability check failed:\n{exc}", file=sys.stderr)
        return 1

    mods = result["modules_verified"]
    assert isinstance(mods, list)
    print(
        f"PASS: verified real `go get` installability ({result['mode']}) for {len(mods)} module(s) "
        f"at {result['version']} ({str(result['commit'])[:7]}) in {result['seconds']}s: {mods}"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
