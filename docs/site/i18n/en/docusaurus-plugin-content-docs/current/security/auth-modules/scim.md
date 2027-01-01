---
title: SCIM 2.0 Enterprise Directory Provisioning (modules/scim)
sidebar_label: SCIM 2.0 Provisioning
description: Guide to panGOlin v0.12.0 pure-stdlib SCIM 2.0 (RFC 7643 / 7644) inbound provisioning, including Entra ID / Okta PATCH quirks, allowlisted filters, If-Match concurrency, and atomic single-UOW offboarding.
---

:::tip[New in v0.12.0]
`modules/scim`, `modules/scim/database` (migration `4970005_scim.sql`), and `modules/scim/http` are **v0.12.0** 100% pure Go standard-library RFC 7643 / 7644 directory provisioning packages supporting **PostgreSQL `FORCE RLS`, MySQL 8.4, and SQLite**.
:::

## 1. RFC 7643 / 7644 Inbound Endpoints

Mounting `modules/scim/http` exposes standard inbound provisioning routes:

- **Routes**: `/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}`
- **Media type**: `application/scim+json`
- **Security controls**: Enforces `scim.provision` permission checks, a 1 MiB request body limit, and optional rate limiting.
- **Initial account state**: `CreateUser` explicitly sets `InitialState: identity.StateActive` (matching the strict `identity.Service.ActivateAccountSystem` transition guard that only reactivates `StateSuspended` accounts).

## 2. Entra ID / Okta PATCH Quirks, Allowlisted Filters & Optimistic Concurrency

- **Entra ID / Okta PATCH compatibility**: `ApplyUserPatch` / `ApplyGroupPatch` handle mixed-case `op`, `"True"`/`"False"` string booleans, path-less enterprise URN extension objects, and filtered paths (`emails[type eq "work"].value`, `members[value eq "..."]`).
- **Allowlisted filter compilation**: `ParseFilter` caps length at `1024`, nesting depth at `8`, accepts case-insensitive operators, restricts attributes to indexed allowlists, and compiles directly to parameterized `persistence/database.WhereBuilder` predicates to prevent SQL injection and full-table scans.
- **`If-Match` optimistic concurrency**:
  - Pass `Service.WithIfMatch` per request for `PUT`, `PATCH`, and `DELETE` on both users and groups.
  - Stale versions return **`412 Precondition Failed`**; duplicate names return **`409 Conflict`**.
  - When deleting a user with a valid `If-Match` encounters a group version conflict, the API returns **`409 Conflict`** (`Store.DeleteUser` invokes the deprovisioning callback only after securing the expected version).
- **Email retention rules**:
  - An explicit primary email takes precedence over an email-shaped username.
  - Disabling a user or sending a `PUT` on a linked account without `emails` preserves the existing address when the username is not an email.
  - Renaming a linked account from an email username to a plain name without specifying `emails` (including via `PATCH`) retains the original email as primary.

## 3. Origin-Scoped Role Sync & Atomic Full-Chain Offboarding

- **Origin-isolated role reconciliation**: Calls `policy.GrantStore.SyncOriginRoles` with `Origin = "scim:<provider_id>"`, never touching `manual` or `oidc:*` role assignments.
- **Single writable UOW revocation**: On `active=false` or `DELETE /Users/{id}`, executes atomically inside **one writable UOW** shared across provisioning stores:
  1. `Identity.SuspendAccountSystem` (bumps account `Revision` and revokes all sessions and refresh tokens)
  2. `APIKeys.RevokeCreatorBoundByUser`
  3. `OIDCRevoker.RevokeSubjectGrants`
  4. Clear SCIM-origin roles
  5. Record `platform/audit` entry
- **Rollback & retry tolerance**: Any failed revocation marks the transaction for rollback. SCIM returns success only after commit, and repeating an inactive update re-runs deprovisioning—so revocation adapters must tolerate retries.

## Next Steps

- Review account states and `ActivateAccountSystem`: **[Accounts & Login (`modules/identity`)](accounts.md)**.
- Learn how `Origin`-scoped role sync isolates providers: **[Permission Definitions, Roles & Multi-Origin Sync](../permissions/definitions-and-grants.md)**.
- Pair with phishing-resistant passwordless auth: **[WebAuthn / Passkeys (`modules/identity/webauthn`)](webauthn.md)**.
