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
1. Never delete or move any existing remote `v*` or `<submod>/v*` release tag (`sum.golang.org` immutability).
2. Never push `main` and release tags in the same push.
3. Require release tag commits to already exist on remote `origin/main` (Stage 1 CI green first).
4. Never push >3 tags together with a root release tag (GitHub Actions 3-tag trigger limit), and verify dynamic Go multi-module tag completeness plus static `VERSION`/`go.mod` alignment.

Standard release sequence:
1. **Stage 1**: `git push origin main` → wait for GitHub Actions `ci.yml` + `docs.yml` green.
2. **Stage 2a**: `git push origin <submod1>/vX.Y.Z <submod2>/vX.Y.Z ...`
3. **Stage 2b**: `git push origin vX.Y.Z` (triggers `release.yml`).

## Handling CI Failures

1. Read the full failure log first.
2. Fix the root cause and verify with the relevant unit/verification test (or targeted `--only` / `--pkg` check).
3. Commit cleanly and confirm with the user before pushing.

## Key Repository Conventions

- Core framework packages live at the module root (`kernel`, `application`, `transport`, `persistence`, `security`, `tenancy`, `events`, `platform`, `observability`); optional modules live under `modules/`.
- Do not import `examples/` from production packages, and do not bypass `persistence/uow` or PostgreSQL `FORCE RLS`.
- `go.mod` dependencies and licenses are strictly locked in `deploy/dependencies.json`; check `python scripts/contracts.py check` after any dependency or API change.
- Public API surface is frozen in `tests/contract/api.json`; never alter public APIs silently.
