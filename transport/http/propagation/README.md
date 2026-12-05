# transport/http/propagation

Cryptographically signed downstream HTTP context propagation using `security/keyring` (`HS256` / `EdDSA`), short-lived replay windows, caller service allowlists, outbound `RoundTripper`, and inbound `Middleware` restoring `identity` (including `Actor`+`Subject` impersonation), `scope`, `i18n` locale/timezone, and `observability` trace context.
