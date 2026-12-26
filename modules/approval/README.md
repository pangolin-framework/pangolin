# modules/approval

Thin human-approval governance layer resting on `modules/workflow` (`approval_requests`, `approval_tasks`, `approval_delegations`, migration `4960010_approval.sql` across PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, SQLite).

- Enforces `Maker != Checker` penetrating proxy delegation chains with cycle detection.
- Deduplicated `Any` / `All` / `Quorum (N-of-M)` voting, dynamic `AddSigner`, and SHA-256 snapshot tamper verification before final approval.
- Emits `approval.approved` / `approval.rejected` into `workflow.Runtime` and writes mandatory `platform/audit` records when configured.
