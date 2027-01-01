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
- `GET /role-templates/{scope_kind}` (`permissions.read`)
- `POST /role-templates/{scope_kind}` (`permissions.manage`)
- `PUT /role-templates/{scope_kind}/{role_id}` (`permissions.manage`)
- `DELETE /role-templates/{scope_kind}/{role_id}` (`permissions.manage`)
- `GET /role-templates/{scope_kind}/{role_id}/grants` (`permissions.read`)
- `PUT /role-templates/{scope_kind}/{role_id}/grants` (`permissions.manage`)

## Effective permissions

`GET /permissions/effective` returns the registered codes allowed by the Manager's configured authorizer in the caller's bound scope. A restriction can remove `permissions.read` even when a grant allows it. The list still returns HTTP 200 (possibly `{"permissions":[]}`), while `GET /permissions/definitions` returns 403. An authority failure aborts the list without partial results.

Pass the same authorizer used for operations to `policy.NewManager` to include organization restrictions. The default evaluates grants alone. Check resource policies and ownership again when performing an operation.

Malformed query encoding and duplicate scalar paging parameters return HTTP 400 before listing. Verify with `go test ./security/policy/http`.
