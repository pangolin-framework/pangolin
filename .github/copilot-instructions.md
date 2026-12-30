# Repository Instructions for GitHub Copilot

Read [AGENTS.md](../AGENTS.md) and [panGOlin 工程品質與防回歸驗證規範](../design/panGOlin-framework_工程品質與防回歸驗證規範.md) before making changes. The rules below are **mandatory and non-negotiable**.

## Hard Rules: Fast Local Sanity Checks, Remote CI Verification, Immutable Releases

- **NEVER** use GitHub Actions as a blind trial-and-error loop, and **NEVER** run `git push`, `git push --force`, or push/delete tags unless the user explicitly instructs you to push.
- **NEVER** bypass `.githooks/pre-push` with `--no-verify` or `PANGOLIN_SKIP_PREPUSH=1`.
- **Full heavy CI** (Linux `-race`, real PostgreSQL/MySQL/SQLite, Bookstore E2E, official SignalR client, 5 release drills, coverage ≥ 92% overall / ≥ 90% per framework package, and tri-locale Docusaurus) runs in **GitHub Actions Stage 1** (`.github/workflows/ci.yml` + `.github/workflows/docs.yml`). Local Docker CI is **optional / on-demand** for targeted debugging, NOT mandatory before pushing.

## Fast Local Checks Before Committing

Run from the repository root (`python` on Windows, `python3` on Linux/macOS):

```bash
python scripts/contracts.py check
python scripts/release_manifest.py --check
python -m unittest discover -v -s tests/verification -p test_*.py
go test -count=1 <affected-packages>
```

For targeted local debugging against real services or Linux ext4 Docker when needed:

```bash
python scripts/local_ci.py --only <gate> --pkg <pkg>   # contracts,python,go-host,go-linux-fast,go-linux-ci,fuzz,cli-fast,cli-release,docs
```

## Two-Stage Release & Pre-Push Safety Locks

`.githooks/pre-push` (`scripts/local_ci.py --check-prepush`) runs in under 2 seconds and enforces:
1. Never delete or move any existing remote `v*` or `<submod>/v*` release tag (including `-rc.N`; `sum.golang.org` immutability).
2. Never push `main`/`rc` and release tags in the same push.
3. Enforce `develop -> rc -> main` branch flow and dual-track tag ancestry (`rc` rejects `-dev`; `main` accepts only stable `--no-ff` merge commits whose tree matches their second parent from `origin/rc` or `origin/hotfix/vX.Y.Z` without smuggling ahead `origin/develop`; stable tags must be on `origin/main`, `-rc.N` tags on `origin/rc`, and `-dev` tags are rejected).
4. Never push >3 tags together with a root release tag (GitHub Actions 3-tag trigger limit), and verify dynamic Go multi-module tag completeness plus exact `VERSION`/`go.mod` alignment and real `go get`.
5. Every **new** `--no-ff` merge commit (history reachable from baseline `df61885f31feb8cd8305885a297d5f74620f4b10` is exempt; never rewrite existing history) must use dual `-m` format: line 1 = merge reason/purpose title (≥ 10 non-space chars, `release vX.Y.Z` accepted; default `Merge branch/remote-tracking branch/pull request/tag/commit`, `Merge from `, and `Merge ... into ` titles rejected), line 2 = blank line, line 3+ = non-empty body summarizing merged details. Enforced in Python by `scripts/contracts.py check` and `scripts/local_ci.py --check-prepush` (no shell `.githooks/commit-msg`).

Standard release sequence:
- **RC pre-release**: merge `develop` into `rc`, cut `X.Y.0-rc.N`, push `rc` (Stage 1: wait for `ci.yml` + `docs.yml` green) → Stage 2a push `<submod>/vX.Y.0-rc.N` → Stage 2b push `vX.Y.0-rc.N` (creates Pre-release, skips Pages deploy). Fix RC bugs on `hotfix/vX.Y.0-rc.N` (pushed & CI green first) merged back to `rc`.
- **Stable release**: promote `VERSION` to `X.Y.0` on `rc` and pass CI → `--no-ff` merge `rc` into `main` → Stage 1 `git push origin main` (wait green) → Stage 2a push `<submod>/vX.Y.0` → Stage 2b push `vX.Y.0` (creates Release + deploys Pages) → fast-forward `rc` to `main`, sync `main` back to `develop`.
- **Main hotfix**: branch `hotfix/vX.Y.Z` from `main`, push & pass CI first → `--no-ff` merge into `main` → Stage 1/2a/2b → backport `main -> rc -> develop`.

## Handling CI Failures

1. Read the full failure log first.
2. Fix the root cause and verify with the relevant unit/verification test (or targeted `--only` / `--pkg` check).
3. Commit cleanly and confirm with the user before pushing.

## Key Repository Conventions

- Core framework packages live at the module root (`kernel`, `application`, `transport`, `persistence`, `security`, `tenancy`, `events`, `platform`, `observability`); optional modules live under `modules/`.
- Do not import `examples/` from production packages, and do not bypass `persistence/uow` or PostgreSQL `FORCE RLS`.
- `go.mod` dependencies and licenses are strictly locked in `deploy/dependencies.json`; check `python scripts/contracts.py check` after any dependency or API change.
- Public API surface is frozen in `tests/contract/api.json`; never alter public APIs silently.
