---
title: Dynamic & External Authorization (Mode C)
sidebar_label: Dynamic & External Authz
description: Follow the 4-tier authorization ladder using security/scope/external, policy.RoleResolver, RoleTemplateStore, modules/externalcred, and modules/decisions/policy.
---

# Dynamic & External Authorization

:::tip[New in v0.12.0]
This page documents Mode C external authority authorization (`security/scope/external`), 3-layer role templates (`4980001`), the external credential vault (`modules/externalcred`, `4980002`–`4980003`), and the CEL policy bridge (`modules/decisions/policy`) (ADR28).
:::

When your platform reads permissions live from an external system (such as **Drone CI** calling a Git server, a **Kubernetes** control plane calling `SubjectAccessReview`, or **IAM / LDAP** groups) or evaluates contextual rules (maintenance windows, IP CIDRs, branch protection), follow panGOlin's **4-tier authorization decision ladder** instead of hardcoding rules inside `ScopeProvider.Authorize`.

## 1. 4-Tier Authorization Decision Ladder

| Tier | When to Use | Standard Choice | Goes Through `*policy.GrantAuthorizer` |
|---|---|---|---|
| **Tier 1 (Preferred)** | External system assigns roles/levels (Git `pull`/`push`/`admin`, K8s `view`/`edit`/`admin`) | `security/scope/external` + `policy.RoleResolver` + `policy.RoleTemplateStore` | Yes |
| **Tier 2** | Dynamic attributes, time windows, or decision tables | `policy.RuleEvaluator` / `BatchRuleEvaluator` or `modules/decisions/policy` (CEL/DMN) | Yes (`Undetermined` fails closed) |
| **Tier 3** | Single-row ownership or workflow state | `policy.ResourcePolicy` (dual permissions `*.update` / `*.update.any`) | Yes |
| **Tier 4 (Last Resort)** | Rare legacy protocols that cannot map to `policy.Registry` | `external.ProviderConfig.CustomAuthorizeEscapeHatch` (requires non-empty `CustomAuthorizeReason`) | Still enforces `identity.CheckDelegation` and `Restrictions` |

## 2. Mode C: `security/scope/external` & `RoleTemplateStore`

- **Zero DB transaction coupling**: `FetchAuthority` runs before `uow.Within` and signs the snapshot with HMAC-SHA256 into `ScopeBinding.AuthorityRevision`. Inside the UOW, `ResolveRoles` and `EvaluateBatch` only verify the snapshot with zero network I/O.
- `CatalogRequireActive` checks the local resource before every cache hit. Fetch the snapshot before entering a UOW. A missing or expired snapshot in a read-only or writable UOW returns `scope.ErrAuthorityUnavailable`. The deprecated `ForbidFetchInWriteTx` flag cannot opt out. Shared authorizers use `Kinds()` to preserve static precedence for unrelated kinds. A bound tenant can read system defaults and modify only its own templates.
- **Fail-closed error mapping**: Upstream `401`/`403`/`404` map to `scope.ErrDenied` (`403`); `429`/`5xx`/timeouts map to `scope.ErrAuthorityUnavailable` (`503`), and L2 cache strictly enforces `MaxStale = 0`.
- **Three-layer template precedence (migration `4980001_policy_role_templates.sql`)**: Per `role_id`, `instance permission_grants > tenant role_template_grants > system role_template_grants (tenant_id='')`; across different roles `Deny` always wins. `policy.Manager` requires `tenant` scope and validates `AllowedScopeKinds` against `targetScopeKind`.

### Minimal Wiring Example

For the full runnable example, see `examples/basics/external-authz/main.go` (run `go -C examples/basics run ./external-authz`):

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func wireExternalScope(
	idFn scope.IdentityReader,
	store policy.GrantStore,
	polReg *policy.Registry,
	clk clock.Clock,
) (*external.Provider, *policy.GrantAuthorizer, error) {
	ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Identity:    idFn,
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.repo.writer"}}, nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}
	return prov, ga, nil
}
```

## 3. CLI Preset, Non-Blocking Advisory & Companion Modules

- **Scaffold**: `pangolin module add gitrepo --preset scope --kind git.repo --parent tenant --authority external` (zero `AuthorizeFunc`).
- **Non-blocking advisory**: `pangolin check` and `pangolin doctor` run `archguard.CheckAuthzDesign` and emit `[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]` while keeping exit code `0` by default (opt-in `"strictAuthzDesign": true` in `pangolin.json`).
- **External credential vault (`modules/externalcred`, migration `4980002`–`4980003`)**: Pure-stdlib S256 PKCE OAuth2 (no `id_token` required) and machine tokens encrypted under `keyring.PurposeExternalCred` with `singleflight` + `platform/lock` refresh and `RevokeAccountTokensHook()`.
- **CEL policy bridge (`modules/decisions/policy`)**: One-way bridge to `policy.BatchRuleEvaluator` supporting `RestrictOnly: true`; `Undetermined` always fails closed.

Explicit system and tenant denials on a permission or its parent block dynamic authorization and remove the permission from effective lists. Each external provider contributes roles and decisions only for its own kind. Write admission may reuse a recent direct fetch from the same request. An L2 hit cannot extend that window.

`CustomAuthorizeEscapeHatch` requires a reason and a valid `RestrictionChecker` supplied through `Restrictions` or implemented by `Permissions`. The check also applies to anonymous callbacks. A snapshot denial blocks the callback.

`StartOAuth2` keeps the PKCE verifier on the server. `CompleteOAuth2` consumes it once before exchange. Start again if exchange fails. Each Service holds up to 4096 pending flows by default and loses them on restart. Replicas must share `StateSigningKey` and a `Config.StateStore` with atomic consumption. Exchange codes, refresh tokens and exchange machine credentials outside any UOW. Even read-only units reject these operations before network I/O. A bound tenant limits credential access. A closed UOW cannot fall back to a standalone SQL transaction.
Apply `4980003_oauth_generations.sql` before upgrading all replicas together. Restart pending authorizations. Custom PKCE stores must implement `OAuthFlowStore`. Account revocation, connection changes and recreation under the same ID invalidate earlier callbacks. The service checks revisions before exchange and again at persistence. Omit `expires_in` or supply a positive whole number of seconds within the supported duration range.

## Next Steps

- Pair with decision tables and CEL rules: **[Decisions & Stateful Rules](../modules/decisions-and-rules.md)**.
- Review permission definitions, grants, and role templates: **[Permission Definitions & Grants](permissions/definitions-and-grants.md)**.
- Scaffold an external-authority scope module via CLI: **[Adding Modules: `pangolin module add`](../reference/cli-module.md)**.
