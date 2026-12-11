# `modules/identity/oidc`

Optional external OpenID Connect (Google / OIDC) authentication adapter isolated in its own Go sub-module so `golang.org/x/oauth2` and `github.com/coreos/go-oidc/v3` do not pollute the root `go.mod`.

- **Auth-Code + PKCE (S256)** with single-use state and nonce verification.
- **Dynamic Provider Management**: persists providers across PostgreSQL, MySQL, and SQLite (`4400002_identity_oidc.sql`) with `client_secret` encrypted at rest via `security/keyring.EnvelopeEncryptor` (`PurposeOIDCSecret`).
- **Unbound Account Flows**: returns a short-lived `LinkTicket` for explicit `CompleteUnboundCreate` or `CompleteUnboundBind`.
- **Group-to-Role Sync**: maps IdP group claims into scoped `security/policy.GrantStore` role assignments on every login.

Store implementations must support `CompareAndSwapProvider` and reject stale trust-generation writes with `ErrConflict`. Each subject contributes roles under `LinkRoleOrigin(providerID, generation, subject)`; unbinding one subject preserves other subjects and manual grants. Unbind all links explicitly before deleting a provider. Historical assignments without provenance block upgrade until [reviewed reconciliation](../../../docs/guides/oidc-origin-reconciliation.md) is complete.
