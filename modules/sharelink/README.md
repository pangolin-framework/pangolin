# modules/sharelink

Owner-issued scoped share links for individual resources:
- Binds `(TenantID, ScopeKind, ScopeID, ResourceType, ResourceID, AllowedActions)` and persists only the SHA-256 hash of the share token.
- Supports authenticated-only or anonymous access, expiration, atomic database usage limits, instant revocation, and audit logging.
