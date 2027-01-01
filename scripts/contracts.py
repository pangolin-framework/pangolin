"""Contract, public API surface, architecture import, and dependency checks.

Validates the specification contracts, profile plans, fixture manifests,
configuration bounds, Go import boundaries, frozen public API surface, and
reviewed dependency/license allowlist. Never marks planned runtime acceptance
cases as passed.
"""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import posixpath
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/pangolin-framework/pangolin"
MERGE_POLICY_BASELINE = "df61885f31feb8cd8305885a297d5f74620f4b10"
_MAIN_MERGE_POLICY_BASELINE = "1b15cf45dbde61ca468e126b18b67d578c63478f"
MIN_MERGE_TITLE_NONSPACE_LEN = 10
_FORBIDDEN_MERGE_TITLE_RE = re.compile(
    r"^(?:"
    r"merge\s+(?:branch|remote-tracking\s+branch|pull\s+request|tag|commit)\b"
    r"|merge\s+from\s+"
    r"|merge\s+.+\s+into\s+"
    r")",
    re.IGNORECASE,
)


def load(path):
    return json.loads(Path(path).read_text(encoding="utf-8-sig"))


def digest(path):
    with Path(path).open("rb") as handle:
        return hashlib.file_digest(handle, "sha256").hexdigest()


def go_environment(root):
    env = os.environ.copy()
    for name, directory in (("GOMODCACHE", "go-mod"), ("GOTMPDIR", "go-tmp")):
        path = root / ".cache" / directory
        path.mkdir(parents=True, exist_ok=True)
        env[name] = str(path)
    env["GOTOOLCHAIN"] = "local"
    return env


def command(args, root=ROOT):
    return subprocess.run(args, cwd=root, env=go_environment(root), capture_output=True, text=True, encoding="utf-8", errors="replace", check=True).stdout


def _go_git_scope(root):
    """Whether root owns a git scope for its own Go inventory: inside a work
    tree (rev-parse) and not itself git-ignored — a test fixture under an
    ignored path resolves git ancestors but is never enumerated by ls-files.
    Any other git failure fails closed (no silent fallback)."""
    root = Path(root)
    rev = subprocess.run(["git", "-c", "core.quotepath=false", "rev-parse", "--show-toplevel"], cwd=root, env=go_environment(root), capture_output=True, text=True, encoding="utf-8", errors="replace")
    if rev.returncode == 128 and "not a git repository" in rev.stderr:
        return False
    if rev.returncode != 0:
        raise ValueError("resolving the source repository failed (no silent fallback): " + (rev.stderr or "").strip()[:200])
    check = subprocess.run(["git", "-c", "core.quotepath=false", "check-ignore", "-q", "."], cwd=root, env=go_environment(root), capture_output=True, text=True, encoding="utf-8", errors="replace")
    if check.returncode in (0, 1):
        return check.returncode != 0
    raise ValueError("checking the git ignore state of the inventory root failed (no silent fallback): " + (check.stderr or "").strip()[:200])


def _go_sources(root=ROOT):
    """Tracked Go source inventory: (package dir args, `go list -e -json` entries)."""
    root = Path(root)
    if not _go_git_scope(root):
        # A module genuinely outside git — or physically inside an ignored
        # path such as a repo-internal GOTMPDIR test fixture — has no git
        # scope of its own and keeps the earlier `go list` semantics.
        listing = subprocess.run(["go", "list", "-e", "-json", "./..."], cwd=root, env=go_environment(root), capture_output=True, text=True, encoding="utf-8", errors="replace")
        return ["./..."], json_stream(listing.stdout) if listing.stdout else []
    names = [name for name in command(["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard", "--", "*.go"], root).splitlines() if name.strip()]
    names = [name for name in names
             if not name.startswith(("..", "/", "\\")) and ".." not in Path(name).parts
             and (root / name).is_file()]
    if not names:
        raise ValueError("no tracked Go source files in the working tree")
    # Nested modules (a go.mod inside the tree, e.g. examples/basics) are
    # separate module units the historical `./...` patterns never crossed.
    def _nested(directory):
        parts = [part for part in directory.split("/") if part]
        return any((root / Path(*parts[:index + 1]) / "go.mod").is_file() for index in range(len(parts)))
    names = [name for name in names if not _nested(posixpath.dirname(name)) and not any(part.startswith("_") for part in Path(posixpath.dirname(name)).parts)]
    counts = {}
    for name in names:
        counts[posixpath.dirname(name)] = counts.get(posixpath.dirname(name), 0) + 1
    if sum(counts.values()) != len(names):
        raise ValueError("go package inventory does not cover every tracked Go file")
    dirs = sorted("./" + directory if directory else "./" for directory in counts)
    listing = subprocess.run(["go", "list", "-e", "-json", *dirs], cwd=root, env=go_environment(root), capture_output=True, text=True, encoding="utf-8", errors="replace")
    if listing.returncode:
        raise ValueError("go package inventory failed: " + listing.stderr.strip()[:400])
    return dirs, json_stream(listing.stdout)


def _inventory_path(entry):
    path = entry["ImportPath"]
    if path == MODULE:
        return "./"
    return "./" + path[len(MODULE) + 1:] if path.startswith(MODULE + "/") else path


def go_packages(root=ROOT, tags=False):
    """Complete Gate inventory of Go packages from tracked source files.

    `go list ./...` also walks ignored generated/bug-reproducer directories
    under artifacts/; the engineering gates instead derive the package list
    from git ls-files, so every tracked hand-written package (including
    build-tagged sources and test-only packages) is included and only ignored
    generated/artifact directories are excluded. Untracked, non-ignored Go
    files count as well: they belong to the same working-tree source identity.

    With tags=False (default) the list keeps exactly the packages the
    historical `./...` patterns selected under default build constraints:
    directories whose tracked Go files are excluded by build constraints
    (the integration-tagged tests/mN suites) are omitted and only run under
    `-tags=integration`. With tags=True the full tracked list is returned for
    those tagged commands.
    """
    dirs, entries = _go_sources(root)
    if tags:
        return dirs
    default = [_inventory_path(entry) for entry in entries
               if "build constraints exclude" not in ((entry.get("Error") or {}).get("Err", ""))]
    if not default:
        raise ValueError("default go package inventory is empty")
    return sorted(default)


def go_build_packages(root=ROOT):
    """Packages with non-test sources: `go build` rejects test-only packages
    that the historical `./...` pattern silently skipped."""
    _, entries = _go_sources(root)
    buildable = [_inventory_path(entry) for entry in entries
                 if entry.get("GoFiles") and "build constraints exclude" not in ((entry.get("Error") or {}).get("Err", ""))]
    if not buildable:
        raise ValueError("go build package inventory is empty")
    return sorted(buildable)


def json_stream(text):
    decoder, records = json.JSONDecoder(), []
    while text.strip():
        value, end = decoder.raw_decode(text.lstrip())
        records.append(value)
        text = text.lstrip()[end:]
    return records


def api_surface(root=ROOT):
    packages = command(["go", "list", *go_packages(root)], root).splitlines()
    result = {}
    for package in packages:
        if "/internal/" in package or "/tools/" in package or "/tests/" in package:
            continue
        # Generated/history reproduction packages under artifacts/ are working
        # archives, not published framework API.
        if package.startswith(MODULE + "/artifacts/"):
            continue
        text = command(["go", "doc", "-all", package], root).replace("\r\n", "\n")
        result[package] = {"sha256": hashlib.sha256(text.encode()).hexdigest(), "surface": text}
    return {"baseline": "v1.3", "packages": result}


def check_api(expected, actual):
    if expected != actual:
        raise ValueError("public API surface changed; review the specification/ADR and run contracts.py freeze-api explicitly")


def check_profiles(groups, profiles, max_milestone=None):
    if max_milestone is not None:
        groups = [group for group in groups if int(group["milestone"][1:]) <= max_milestone]
    expected = {s["id"]: g for g in groups for s in g["subtests"]}
    if len(expected) != sum(len(g["subtests"]) for g in groups):
        raise ValueError("duplicate named subtest")
    for profile in profiles:
        seen = set()
        if profile["status"] != "planned" or profile["baseline"] != "v1.3":
            raise ValueError("a profile plan cannot claim runtime verification")
        for entry in profile["subtests"]:
            ident = entry["id"]
            if ident not in expected:
                if max_milestone is None:
                    raise ValueError("invalid profile/subtest mapping: " + ident)
                # Out-of-scope appendix rows are validated by the gate of their own milestone scope.
                continue
            if ident in seen or entry["requirement"] != expected[ident]["requirement"]:
                raise ValueError("invalid profile/subtest mapping: " + ident)
            seen.add(ident)
            if not entry["reason"] or entry["evidence"] != next(s["evidence"] for s in expected[ident]["subtests"] if s["id"] == ident):
                raise ValueError("missing applicability reason or evidence template")
            na = entry["applicability"] == "not-applicable"
            if entry["applicability"] not in ("required", "not-applicable") or entry["status"] != ("not-applicable" if na else "planned"):
                raise ValueError("invalid profile status")
            if na and profile["profile"] != "tenant-only":
                raise ValueError("organization/replacement fixture cannot skip required contracts")
            if na and ident.split("/")[0] in {"A75", "A92", "A95"}:
                raise ValueError("required scope/downgrade negatives cannot be N/A")
            if na and ident in {"A74/missing-required-provider", "A74/duplicate-kind", "A74/unsupported-kind-no-fallback", "A77/missing-scope", "A77/pool-reuse", "A79/missing-org-scope", "A79/unavailable-provider"}:
                raise ValueError("required scope isolation negative cannot be N/A")
        if seen != set(expected):
            raise ValueError("profile omits named subtests")


def check_imports(packages):
    for package in packages:
        name = package["ImportPath"]
        role = name[len(MODULE):].split("/")
        framework = name == MODULE or name.startswith(MODULE + "/") and role[1] in {"kernel", "persistence", "security", "events", "tenancy", "platform", "observability", "transport", "modules", "application", "domain"}
        for imported in package.get("Imports", []):
            if framework and imported.startswith(MODULE + "/examples/"):
                raise ValueError("framework imports example: " + name + " -> " + imported)
            project_role = imported[len(MODULE):].split("/") if imported.startswith(MODULE + "/") else []
            concrete = imported in {"database/sql", "net/http"} or bool({"infrastructure", "transport"} & set(project_role)) or imported.startswith(("github.com/jackc/", "github.com/nats-io/", "github.com/go-sql-driver/", "modernc.org/sqlite", MODULE + "/persistence/postgres", MODULE + "/persistence/mysql", MODULE + "/persistence/sqlite", MODULE + "/events/nats", MODULE + "/transport/"))
            if "domain" in role and ("." in imported.split("/")[0] and imported != MODULE + "/domain" or concrete):
                raise ValueError("forbidden Domain import: " + name + " -> " + imported)
            if "application" in role and concrete:
                raise ValueError("forbidden Application import: " + name + " -> " + imported)
            if name == MODULE + "/application/paging" or name.startswith(MODULE + "/application/paging/"):
                if imported in {"database/sql", "database/sql/driver", "net/http"} or imported == MODULE or imported.startswith(MODULE + "/") or "." in imported.split("/")[0]:
                    raise ValueError("forbidden application/paging import (stdlib-only contract): " + name + " -> " + imported)
            if name.startswith(MODULE + "/persistence/") and (imported == MODULE + "/application" or imported.startswith(MODULE + "/application/")):
                raise ValueError("forbidden persistence -> application import: " + name + " -> " + imported)
            if name.startswith(tuple(MODULE + "/" + path for path in ("kernel/", "persistence/uow", "security/scope", "tenancy", "events/"))) and imported.startswith(MODULE + "/modules/"):
                raise ValueError("Core depends on organization implementation/contracts: " + name)


def duration(value):
    match = re.fullmatch(r"([0-9]+(?:\.[0-9]+)?)(ms|s|m|h)", value)
    if not match or float(match[1]) <= 0:
        raise ValueError("invalid positive duration: " + value)
    return float(match[1]) * {"ms": .001, "s": 1, "m": 60, "h": 3600}[match[2]]


def check_config(profile):
    for section in profile.values():
        if not isinstance(section, dict):
            continue
        for key, value in section.items():
            if isinstance(value, (int, float)) and (not math.isfinite(value) or value <= 0):
                raise ValueError("nonpositive profile value: " + key)
            if isinstance(value, str) and (re.fullmatch(r"-?[0-9.]+(?:ms|s|m|h)", value) or key.endswith(("timeout", "retention", "window", "budget")) or key in ("lease", "retry_initial", "retry_max", "alert_oldest_pending")):
                duration(value)
    for key in ("default_timeout", "cleanup_timeout", "hook_timeout"):
        duration(profile["uow"][key])
    if duration(profile["events"]["inbox_retention"]) < max(duration(profile["events"][key]) for key in ("broker_retention", "manual_replay_window")):
        raise ValueError("Inbox retention does not cover configured replay windows")
    if duration(profile["idempotency"]["result_retention"]) < duration(profile["idempotency"]["retry_window"]):
        raise ValueError("idempotency retention is shorter than retry guarantee")


def check_data(root=ROOT):
    import contract_matrix
    matrix = load(root / "tests/contract/subtests.json")
    cases = load(root / "tests/contract/cases.json")["cases"]
    spec = (root / "design/panGOlin-framework_實作規範書.md").read_text(encoding="utf-8-sig")
    plan = (root / "design/panGOlin-framework_里程碑規劃書.md").read_text(encoding="utf-8-sig")
    rows = {line.split("|")[1].strip(): [part.strip() for part in line.strip("|").split("|")] for line in spec.splitlines() if re.match(r"^\| A\d{2} \|", line)}
    appendix_plan = re.findall(r"(?m)^\| M7 \| (RT-\d{3}) \| (A\d{2,3}) \|", plan)
    if len(matrix["groups"]) != 95 + len(appendix_plan):
        raise ValueError("expected " + str(95 + len(appendix_plan)) + " subtest groups")
    for group, case in zip(matrix["groups"], cases):
        if any(group[key] != case[key] for key in ("id", "requirement", "milestone", "status")):
            raise ValueError("case/subtest group drift")
        row = rows[group["id"]]
        if group["fixture"] != "tests/fixtures/manifest.json":
            raise ValueError("unknown group fixture reference")
        if group["source_sha256"] != hashlib.sha256("|".join(row).encode()).hexdigest() or [group["setup"], group["stimulus"], group["expected"]] != row[2:]:
            raise ValueError("specification row changed: " + group["id"])
        names = contract_matrix.SCENARIOS[int(group["id"][1:])].split()
        if [s["id"] for s in group["subtests"]] != [group["id"] + "/" + name for name in names]:
            raise ValueError("subtest decomposition drift")
        if any(s["status"] != "planned" or s["assertion_ref"] != group["id"] + ".expected" for s in group["subtests"]):
            raise ValueError("planned subtest cannot claim runtime success")
    if len(cases) != len(matrix["groups"]) - len(appendix_plan):
        raise ValueError("case plan drift")
    appendix = matrix["groups"][95:]
    if appendix:
        appendix_rows = {[part.strip() for part in line.strip("|").split("|")][0]: [part.strip() for part in line.strip("|").split("|")]
                         for line in spec.splitlines() if re.match(r"^\| RT-\d{3} \|", line)}
        if len(appendix_rows) != len(appendix_plan):
            raise ValueError("realtime specification rows missing")
        for (requirement, case_id), group in zip(appendix_plan, appendix):
            if group["milestone"] != "M7" or group["requirement"] != requirement or group["id"] != case_id:
                raise ValueError("realtime milestone plan drift: " + group["id"])
            row = appendix_rows.get(requirement)
            if not row or row[1] != case_id or [group["stimulus"], group["expected"]] != row[2:]:
                raise ValueError("realtime specification row changed: " + group["id"])
            if group["fixture"] != "tests/fixtures/manifest.json":
                raise ValueError("unknown group fixture reference")
            if "source_sha256" in group:
                raise ValueError("realtime appendix binds the specification directly, not a historical hash")
            names = contract_matrix.SCENARIOS[int(group["id"][1:])].split()
            if [s["id"] for s in group["subtests"]] != [group["id"] + "/" + name for name in names]:
                raise ValueError("subtest decomposition drift")
            if any(s["assertion_ref"] != group["id"] + ".expected" for s in group["subtests"]):
                raise ValueError("planned subtest cannot claim runtime success")
            if any(s["status"] not in ("planned", "pending") for s in group["subtests"]):
                raise ValueError("planned subtest cannot claim runtime success")
        if len(appendix) != 9:
            raise ValueError("expected 9 realtime requirement subtest groups")
    profiles = [load(root / f"tests/contract/profiles/{p}.json") for p in ("tenant-only", "organization-enabled", "replacement-contract")]
    if [p["profile"] for p in profiles] != ["tenant-only", "organization-enabled", "replacement-contract"]:
        raise ValueError("profile identity does not match its manifest path")
    check_profiles(matrix["groups"], profiles)
    fixtures = load(root / "tests/fixtures/manifest.json")
    for name in fixtures["files"]:
        load(root / name)
    scopes = load(root / "tests/fixtures/scopes.json")
    ids = [(item["tenant"], item["kind"], item["id"]) for item in scopes["catalog"]]
    if len(set(ids)) != len(ids) or any((item["tenant"], item["kind"], item["scope"]) not in ids for item in scopes["memberships"] + scopes["enterprise_roles"] + scopes["service_grants"]):
        raise ValueError("fixture catalog references are inconsistent")
    for key, value in scopes["assemblies"].items():
        if set(value["kinds"]) != ({"tenant"} if key == "tenant-only" else {"tenant", "org.enterprise", "org.organization"}):
            raise ValueError("fixture kind capabilities drift")
    modules = load(root / "tests/fixtures/modules.json")
    if modules["layers"] != [["a"], ["b", "c"]] or modules["partial_start_failure"]["ready"]:
        raise ValueError("lifecycle fixture has contradictory observations")
    check_config(load(root / "deploy/profiles/local.json"))
    return {"groups": len(matrix["groups"]), "named_subtests": sum(len(g["subtests"]) for g in matrix["groups"]), "profiles": 3, "fixture_files": len(fixtures["files"])}


def _git_clean_env():
    env = os.environ.copy()
    env["LC_ALL"] = "C"
    return env


def _git_commit_exists(root, rev):
    res = subprocess.run(
        ["git", "-c", "core.quotepath=false", "cat-file", "-e", f"{rev}^{{commit}}"],
        cwd=root,
        env=_git_clean_env(),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    return res.returncode == 0


def _existing_merge_baselines(root=ROOT, baselines=None):
    candidates = (MERGE_POLICY_BASELINE, _MAIN_MERGE_POLICY_BASELINE) if baselines is None else tuple(baselines)
    return [b for b in candidates if b and _git_commit_exists(root, b)]


def validate_merge_commit_message(message):
    """Validate a new merge commit message (Title = reason, blank line, Body = details)."""
    normalized = (message or "").replace("\r\n", "\n").replace("\r", "\n")
    lines = [line for line in normalized.split("\n") if not line.startswith("#")]
    while lines and not lines[-1].strip():
        lines.pop()
    errors = []
    if not lines or not lines[0].strip():
        return ["merge commit title (line 1) must not be empty"]
    title = lines[0].strip()
    if _FORBIDDEN_MERGE_TITLE_RE.search(title):
        errors.append(f"forbidden default/plumbing merge title: {title!r}")
    if len("".join(title.split())) < MIN_MERGE_TITLE_NONSPACE_LEN:
        errors.append(f"merge commit title is too short ({len(''.join(title.split()))} < {MIN_MERGE_TITLE_NONSPACE_LEN} non-space chars): {title!r}")
    if len(lines) < 3:
        errors.append("merge commit requires a blank line on line 2 and a non-empty body from line 3 onward")
        return errors
    if lines[1].strip() != "":
        errors.append("merge commit line 2 must be a blank line separating title and body")
    if not "\n".join(lines[2:]).strip():
        errors.append("merge commit body (line 3+) must not be empty")
    return errors


def collect_merge_policy_violations(root=ROOT, target_rev="HEAD", exclude_args=(), baselines=None):
    """Return list of `(sha, title, errors)` for violating merge commits reachable from `target_rev`."""
    root = Path(root)
    if not _git_commit_exists(root, target_rev):
        return []
    # In `git rev-list`, `--not` is a stateful toggle rather than a unary prefix;
    # emit `--not` exactly once before all excluded commits/refs.
    exclusions = [arg for arg in exclude_args if arg != "--not"]
    exclusions.extend(_existing_merge_baselines(root, baselines))
    args = ["git", "-c", "core.quotepath=false", "rev-list", "--merges", target_rev]
    if exclusions:
        args.append("--not")
        args.extend(exclusions)
    rev_res = subprocess.run(
        args,
        cwd=root,
        env=_git_clean_env(),
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=True,
    )
    shas = [line.strip() for line in rev_res.stdout.splitlines() if line.strip()]
    violations = []
    for sha in shas:
        msg_res = subprocess.run(
            ["git", "-c", "core.quotepath=false", "log", "-1", "--format=%B", sha],
            cwd=root,
            env=_git_clean_env(),
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=True,
        )
        msg = msg_res.stdout
        title = next((line.strip() for line in msg.splitlines() if line.strip()), "")
        errs = validate_merge_commit_message(msg)
        if errs:
            violations.append((sha, title, errs))
    return violations


def check_merge_commits(root=ROOT, target_rev="HEAD", exclude_args=(), baselines=None):
    violations = collect_merge_policy_violations(root=root, target_rev=target_rev, exclude_args=exclude_args, baselines=baselines)
    if not violations:
        return
    details = []
    for sha, title, errs in violations:
        details.append(f"  - {sha[:7]} ({title!r}): " + "; ".join(errs))
    raise ValueError(
        "merge commit message policy violation:\n"
        + "\n".join(details)
        + '\nFix with: git commit --amend -m "<合併原因 Title>" -m "- <合併細節 Body>"'
    )


def check(root=ROOT):
    import product_version
    framework_version = product_version.check(root)
    if _go_git_scope(root):
        check_merge_commits(root)
    result = check_data(root)
    check_api(load(root / "tests/contract/api.json"), api_surface(root))
    packages = json_stream(command(["go", "list", "-json", *go_packages(root)], root))
    check_imports(packages)
    # A separate tenant-only dependency graph must not capture organization ports/implementation.
    tenant = command(["go", "list", "-deps", "./internal/testkit/assemblies/tenant"], root).splitlines()
    if any(name.startswith(MODULE + "/modules/organization") for name in tenant):
        raise ValueError("tenant-only fixture captures organization dependency")
    import dependencies
    dependency_result = dependencies.check()
    return dict(result, api_packages=len(load(root / "tests/contract/api.json")["packages"]), dependencies=dependency_result, framework_version=framework_version)


def revision(root=ROOT):
    return command(["git", "rev-parse", "HEAD"], root).strip()


def clean(root=ROOT):
    return not command(["git", "status", "--porcelain"], root).strip()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["check", "freeze-api"])
    args = parser.parse_args()
    try:
        if args.action == "freeze-api":
            (ROOT / "tests/contract/api.json").write_text(json.dumps(api_surface(), ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        else:
            print(json.dumps(check(), indent=2))
        return 0
    except (ValueError, OSError, KeyError, subprocess.CalledProcessError) as error:
        print("contract check failed:", error, file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
