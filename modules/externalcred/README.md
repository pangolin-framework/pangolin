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
