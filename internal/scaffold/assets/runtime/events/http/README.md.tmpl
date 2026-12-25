# events/http

Authorized HTTP control-plane adapter for `events/database` outbox/inbox queues.

## Routes

| Method | Path | Permission | UOW |
| --- | --- | --- | --- |
| `GET` | `/events/queues/{queue}/stats` | `events.queue.read` | Read |
| `GET` | `/events/queues/{queue}/dead` | `events.queue.read` | Read |
| `POST` | `/events/queues/{queue}/dead/replay` | `events.queue.replay` | `ReadWrite` |

`queue` must be `outbox` or `inbox`. This package does not import `modules/*`, wraps responses with `transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())`, returns `application/problem+json` errors, and delegates batch replay auditing to `events/database.Store.ReplayDeadBatch`.
