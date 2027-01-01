# platform/features/http

Authorized HTTP management endpoints for SaaS editions, feature definitions, tenant plan assignments, and per-tenant feature overrides.

Malformed query encoding and duplicate scalar paging parameters return HTTP 400 before listing. Verify with `go test ./platform/features/http`.
