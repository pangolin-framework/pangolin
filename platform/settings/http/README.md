# `platform/settings/http`

Bounded HTTP management adapter for `platform/settings.Service` wrapped with `transport/http.AdminSecurityHeadersConfig()` (`Cache-Control: no-store`).

Endpoints:
- `GET /settings` (`settings.read`) — lists all setting inspections with redacted secrets
- `GET /settings/{key}` (`settings.read`) — inspects full resolution `Chain` and `Locked` state
- `PUT /settings/{key}` (`settings.write`, `settings.write.global`, or `settings.write.user`) — updates a setting; returns `423 Locked` when configuration-locked
- `DELETE /settings/{key}` — deletes/resets a layer override; returns `409 Conflict` when blocked by `BeforeDelete`
- `POST /settings/reload` (`settings.write`) — triggers cache eviction and reload listeners
