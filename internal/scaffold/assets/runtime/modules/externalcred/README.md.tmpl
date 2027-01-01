# modules/externalcred

Pure-stdlib external control-plane credential store supporting OAuth2 S256 PKCE
(without requiring `id_token`) and machine tokens (PAT / exchangeable private
keys) with AES-256-GCM envelope encryption via `security/keyring`
(`PurposeExternalCred = "external.credential"`), SSRF-safe outbound requests via
`platform/httpclient`, and concurrent refresh serialization via in-process
singleflight + `platform/lock` + optimistic CAS double-check.

- Wire `svc.RevokeAccountTokensHook()` into `modules/identity.Config.OnAccountDeleted`
  so deleted accounts revoke every bound external token atomically.
- Migrations live in `modules/externalcred/database` (`4980002_externalcred.sql`).

## OAuth callbacks and refresh

`StartOAuth2` stores the verifier server-side. The signed state carries a random nonce. `CompleteOAuth2` consumes the verifier once before exchange. Start again after failure, expiry, restart, or an upgrade from the old state format. The default store holds up to 4096 pending flows per Service and rejects overflow with `ErrOAuthState`. Replicas must use the same `StateSigningKey` and a shared `Config.StateStore` that protects verifiers, enforces expiry and atomically consumes each nonce.

Complete, refresh and machine-token exchange require a context outside any UOW, including read-only units. Acquire a fresh token before starting work. Reads of unexpired tokens can still use the active store. Both stores reject requests outside a bound tenant.
