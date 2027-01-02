"""Validate reviewed UC contracts against complete go test JSON streams.

The expected inventory comes from manifest.json and source, never the run log.
Catalog status is deliberately ignored: execution is the only PASS evidence.
"""
import hashlib
import json
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/pangolin-framework/pangolin/"
OPTIONAL = ("persistence/bob", "persistence/ent", "modules/ai/openai", "modules/identity/oidc", "modules/mcp", "modules/oidcserver", "platform/blob/s3", "platform/cache/redis", "platform/mail/gomail", "platform/tabular/excel")


def catalog(root=ROOT, module="root"):
    entries = json.loads((root / "tests/usecases/manifest.json").read_text(encoding="utf-8"))
    result = {}
    identifiers = set()
    for entry in entries:
        # A catalogue declaration can never stand in for execution evidence.
        if entry["id"] in identifiers or entry.get("status") != "catalogued":
            raise ValueError("duplicate UC ID or static execution status: " + entry["id"])
        identifiers.add(entry["id"])
        directory, test = entry["test"].rsplit(".", 1)
        owner = next((m for m in OPTIONAL if directory == m or directory.startswith(m + "/")), "root")
        if owner != module:
            continue
        key = MODULE + directory + ":" + test
        if key in result or not entry["subtests"]:
            raise ValueError("duplicate or empty UC contract: " + key)
        # Existing contracts use either per-engine outer subtests or a single
        # explicitly selected engine. Determine that layout from checked source.
        files = list((root / directory).glob("*_test.go"))
        bodies = [re.split(r"\nfunc ", p.read_text(encoding="utf-8").split("func " + test + "(", 1)[1], maxsplit=1)[0]
                  for p in files if "func " + test + "(" in p.read_text(encoding="utf-8")]
        if len(bodies) != 1:
            raise ValueError("UC implementation missing or duplicated: " + key)
        body = bodies[0]
        if re.search(r"ucharness\.ForEachEngine\(", body) and entry["engines"] != ["sqlite", "postgres", "mysql"]:
            raise ValueError("UC ForEachEngine inventory drift: " + key)
        engine_outer = entry.get("engine_layout") == "outer" or bool(re.search(r"ucharness\.For(?:EachEngine|Engines)\(", body))
        paths = entry.get("paths") or [test + "/" + prefix + leaf
                   for prefix in ([e + "/" for e in entry["engines"]] if engine_outer else [""])
                   for leaf in entry["subtests"]]
        result[key] = {"id": entry["id"], "paths": paths, "engines": entry["engines"] if engine_outer else []}
    if not result:
        raise ValueError("empty UC contract inventory: " + module)
    base = root / ("tests/usecases" if module == "root" else module)
    actual = {MODULE + p.parent.relative_to(root).as_posix() + ":" + name
              for p in base.rglob("*_test.go")
              for name in re.findall(r"^func (TestUC_\w+)\(", p.read_text(encoding="utf-8"), re.MULTILINE)}
    if actual != result.keys():
        raise ValueError("UC catalogue/source drift: " + ", ".join(sorted(actual ^ result.keys())))
    if any(len(c["paths"]) != len(set(c["paths"])) for c in result.values()):
        raise ValueError("duplicate expected UC paths")
    return result


def validate(text, expected, *, profile="release", commit, expected_commit):
    if profile not in ("fast", "release") or not re.fullmatch(r"[0-9a-f]{40}", commit or "") or commit != expected_commit:
        raise ValueError("invalid UC profile or candidate SHA")
    events = []
    for line in text.splitlines():
        if line.startswith("{"):
            try:
                events.append(json.loads(line))
            except (ValueError, TypeError) as error:
                raise ValueError("invalid UC JSON stream") from error
    if not events or any(e.get("Action") == "fail" for e in events):
        raise ValueError("UC failure or missing JSON events")
    packages = {key.split(":", 1)[0] for key in expected}
    runs, terminals, package_terminals, skips = set(), {}, {}, set()
    env_marked = {(e.get("Package"), e.get("Test")) for e in events
                  if e.get("Action") == "output" and "UC-ENV:" in e.get("Output", "")}
    for e in events:
        pkg, test, action = e.get("Package", ""), e.get("Test", ""), e.get("Action")
        if test:
            key = (pkg, test)
            top = test.split("/", 1)[0]
            if top.startswith("TestUC_") and pkg + ":" + top not in expected:
                raise ValueError("unknown UC test: " + pkg + ":" + test)
            if action == "run":
                if key in runs:
                    raise ValueError("duplicate UC run: " + test)
                runs.add(key)
            if action in ("pass", "skip"):
                if key in terminals or key not in runs:
                    raise ValueError("duplicate UC result or result without run: " + test)
                terminals[key] = action
            if action == "skip":
                # Only fast runs permit an explicit environment marker, never
                # arbitrary skips or inherited success for required release UCs.
                if profile != "fast" or not any(mp == pkg and (mt == test or mt.startswith(test + "/")) for mp, mt in env_marked):
                    raise ValueError("required or unmarked UC skip: " + test)
                skips.add(key)
        elif action in ("pass", "skip"):
            if action == "skip" and pkg not in packages and not any(p == pkg for p, _ in runs):
                continue
            if pkg in package_terminals or action != "pass":
                raise ValueError("duplicate or non-passing UC package: " + pkg)
            package_terminals[pkg] = action
    if packages - package_terminals.keys():
        raise ValueError("missing UC package terminal pass: " + ", ".join(sorted(packages - package_terminals.keys())))
    if runs - terminals.keys():
        raise ValueError("unterminated UC tests")
    passed = []
    for key, contract in expected.items():
        pkg, _ = key.split(":", 1)
        for path in contract["paths"]:
            identity = (pkg, path)
            if terminals.get(identity) == "pass":
                passed.append(pkg + ":" + path)
            elif profile == "fast" and any(p == pkg and (path == s or path.startswith(s + "/")) for p, s in skips):
                continue
            else:
                raise ValueError("missing required UC leaf: " + pkg + ":" + path)
    for (pkg, test), action in terminals.items():
        top = test.split("/", 1)[0]
        contract = expected.get(pkg + ":" + top)
        if contract and not any(p == pkg and other.startswith(test + "/") for p, other in runs):
            if test not in contract["paths"] and not (profile == "fast" and (pkg, test) in skips):
                raise ValueError("unknown UC leaf: " + pkg + ":" + test)
    if not passed:
        raise ValueError("no passing UC leaves")
    return {"commit": commit, "profile": profile, "tests": sorted(passed),
            "log_sha256": hashlib.sha256(text.encode()).hexdigest(),
            "contract_sha256": hashlib.sha256(json.dumps(expected, sort_keys=True).encode()).hexdigest()}
