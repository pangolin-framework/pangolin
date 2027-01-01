# `security/scope/external`

Mode C external-authority `scope.ScopeProvider` for infrastructure platforms (Git Forge, Drone CI, Kubernetes, IAM/LDAP). Zero mandatory DB transaction coupling.

## Pit-of-Success Usage

1. Provide `FetchAuthority` (calling your external API via `platform/httpclient`) and `Permissions: grantAuthorizer`.
2. `Provider` automatically implements `scope.ScopeProvider`, `scope.HierarchyProvider`, `scope.MembershipChecker`, `scope.AnonymousScopeProvider`, `policy.RoleResolver`, and `policy.BatchRuleEvaluator`.
3. `Resolve` runs before `uow.Within` opens a database transaction and HMAC-SHA256 signs the snapshot into `ScopeBinding.AuthorityRevision`. Inside UOWs, `ResolveRoles` and `EvaluateBatch` verify the snapshot strictly in memory (zero network I/O).
4. A missing or expired binding in a read-only or writable UOW returns `scope.ErrAuthorityUnavailable`. Reacquire outside the UOW. The deprecated `ForbidFetchInWriteTx` flag cannot opt out. `CatalogRequireActive` checks the local catalog before accepting even a cached snapshot.
5. `FreshnessWithinWindow` (default `2s`, request-memo scoped) avoids double remote API calls when HTTP `ResolveScope` precedes a `ReadWrite` `uow.Within` call (`scope.WithLiveAuthority`). Set `FreshnessAlwaysLiveOnWrite` to always re-fetch on writes.
6. `CustomAuthorizeEscapeHatch` is a last-resort override requiring non-empty `CustomAuthorizeReason`, logging a startup warning, and still enforcing `identity.CheckDelegation` and `Restrictions.CheckRestrictions`.

## Error Mapping

- Upstream `401` / `403` / `404` -> `scope.ErrDenied` (HTTP `403`)
- Upstream `429` / `5xx` / timeout / circuit-open / network -> `scope.ErrAuthorityUnavailable` (HTTP `503`)

## Testing

```powershell
go test -count=1 -cover ./security/scope/external/...
```

Only a direct fetch can populate the request memo used for live admission. An L2 hit cannot satisfy this check. Dynamic evaluation abstains for another scope kind. Direct binding still rejects it.

Custom authorization requires an explicit `Restrictions` checker or `Permissions` implementing `policy.RestrictionChecker`. Anonymous callbacks require a checker that accepts anonymous principals. A snapshot denial always blocks the callback.
