# platform/jobs/http

Authorized HTTP control-plane adapter for `platform/jobs/database` durable jobs and optional Cron schedule controls.

## Routes

| Method | Path | Permission | UOW |
| --- | --- | --- | --- |
| `GET` | `/jobs/stats` | `jobs.read` | Read |
| `POST` | `/jobs/dead/replay` | `jobs.replay` | `ReadWrite` |
| `POST` | `/jobs/{id}/cancel` | `jobs.cancel` | `ReadWrite` |
| `GET` | `/jobs/cron` | `jobs.cron.read` | Direct (`501` if `cron == nil`) |
| `POST` | `/jobs/cron/{name}/pause` | `jobs.cron.manage` | Direct (`501` if `cron == nil`) |
| `POST` | `/jobs/cron/{name}/resume` | `jobs.cron.manage` | Direct (`501` if `cron == nil`) |
| `POST` | `/jobs/cron/{name}/trigger` | `jobs.cron.manage` | Direct (`501` if `cron == nil`) |

Both `POST /jobs/dead/replay` and `POST /jobs/{id}/cancel` run inside `uow.ReadWrite` so `platform/jobs/database` records mandatory `platform/audit` entries atomically in the same transaction.
