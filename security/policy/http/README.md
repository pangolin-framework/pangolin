# `security/policy/http`

Bounded HTTP management adapter for `policy.Manager` wrapped with `transport/http.AdminSecurityHeadersConfig()` (`Cache-Control: no-store`).

Endpoints:
- `GET /permissions/definitions` (`permissions.read`)
- `GET /permissions/effective` (authenticated bound principal)
- `GET /permissions/grants` (`permissions.read`)
- `PUT /permissions/grants` (`permissions.manage`)
- `GET /roles` (`permissions.read`)
- `POST /roles` (`permissions.manage`)
- `PUT /roles/{id}` (`permissions.manage`)
- `DELETE /roles/{id}` (`permissions.manage`)
- `POST /roles/{id}/assignments` (`permissions.manage`)
- `DELETE /roles/{id}/assignments` (`permissions.manage`)
