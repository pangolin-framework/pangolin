# `modules/identity/http`

Public auth, self-service (`/me`), and admin (`/admin/accounts`) HTTP endpoints for `modules/identity`, wrapped with `transport/http.AdminSecurityHeadersConfig()` (`Cache-Control: no-store`).

Malformed query encoding and duplicate scalar paging parameters return HTTP 400 before listing. Verify with `go test ./modules/identity/http`.
