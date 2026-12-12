# `modules/identity/oidc`

Optional external OpenID Connect (Google / OIDC) authentication adapter isolated in its own Go sub-module so `golang.org/x/oauth2` and `github.com/coreos/go-oidc/v3` do not pollute the root `go.mod`.

- **Auth-Code + PKCE (S256)** with single-use state and nonce verification.
- **Dynamic Provider Management**: persists providers across PostgreSQL, MySQL, and SQLite (`4400002_identity_oidc.sql`) with `client_secret` encrypted at rest via `security/keyring.EnvelopeEncryptor` (`PurposeOIDCSecret`).
- **Unbound Account Flows**: returns a short-lived `LinkTicket` for explicit `CompleteUnboundCreate` or `CompleteUnboundBind`.
- **Group-to-Role Sync**: maps IdP group claims into scoped `security/policy.GrantStore` role assignments on every login.

Provider writes use optimistic concurrency on the whole configuration. `ProviderConfig.Revision` advances on every write and `Generation` only on a trust rotation. Create a provider with `Revision` 0; update it (`UpsertProvider`, `RotateProviderTrust`) by sending back the `Revision` and `Incarnation` you read, otherwise the call returns `ErrConflict` and must be reloaded. `Incarnation` is a random identity assigned when the provider row is created; pending auth states and link tickets are bound to it, so a provider deleted and re-created under the same ID never accepts the old ones. Store implementations must make `CompareAndSwapProvider(ctx, p, expectedRevision)` the linearization point (migration `4920008_oidc_provider_revision.sql`).

Each subject contributes roles under `LinkRoleOrigin(providerID, generation, subject)`; unbinding one subject preserves other subjects and manual grants. Role sync passes a link fence (`UpdateLinkSyncedRoles`): if the link was unbound meanwhile, the roles are withdrawn and no tokens are issued. Set `Config.LinkTx` so callback, create/bind and unbind run their database section in one transaction shared by `Store` and `RoleStore` (IdP HTTP calls stay outside it); without a transaction the service uses a compensating protocol that cannot cover a process crash between grant and compensation. Unbind all links explicitly before deleting a provider. Historical assignments without provenance block upgrade until [reviewed reconciliation](../../../docs/guides/oidc-origin-reconciliation.md) is complete. See [ADR18](../../../docs/adr/ADR18-review-5a4ca2e-fences.md).
