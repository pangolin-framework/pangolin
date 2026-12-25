# modules/tenantmanagement/http

Host-only HTTP control-plane adapter for `modules/tenantmanagement`.

## Routes

| Method | Path | Permission | UOW |
| --- | --- | --- | --- |
| `POST` | `/tenants` | `tenantmanagement.write` | `ReadWrite` |
| `GET` | `/tenants/{idOrName}` | `tenantmanagement.read` | Read |
| `PATCH` | `/tenants/{id}/name` | `tenantmanagement.write` | `ReadWrite` |
| `POST` | `/tenants/{id}/suspend` | `tenantmanagement.write` | `ReadWrite` |
| `DELETE` | `/tenants/{id}` | `tenantmanagement.write` | `ReadWrite` |
| `POST` | `/tenants/{id}/dsn` | `tenantmanagement.write` | `ReadWrite` |

Responses are wrapped with `transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())`, return RFC 9457 `application/problem+json` errors, enforce `http.MaxBytesReader`, and never expose `DSNCiphertext` or plaintext DSNs.
