# `modules/scim`

100% pure-stdlib RFC 7643 / RFC 7644 SCIM 2.0 enterprise directory provisioning core providing:

- Allowlisted recursive-descent RFC 7644 filter parser (`filter.go`, max length 1024, max depth 8, case-insensitive operators, parameterized `WhereBuilder` SQL compilation).
- Entra ID & Okta compatible PATCH engine (`patch.go`, case-insensitive `op`, string boolean coercion, path-less enterprise URN maps, and filtered value paths).
- Origin-scoped group-to-role reconciliation (`policy.GrantStore.SyncOriginRoles` with `Origin = "scim:<provider_id>"`).
- Single-UOW immediate offboarding revocation (`Identity.SuspendAccountSystem`, `APIKeys.RevokeCreatorBoundByUser`, `OIDCRevoker.RevokeSubjectGrants`, SCIM-origin role clear, and `platform/audit`).

Use one writable UOW across provisioning stores. Failed revocations mark the joined transaction for rollback. Repeating an inactive update reruns deprovisioning, so revocation adapters must tolerate retries.
