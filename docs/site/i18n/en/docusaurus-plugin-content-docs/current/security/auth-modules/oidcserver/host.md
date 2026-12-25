---
title: Integrate with a Go application
sidebar_label: Host Integration
description: Connect migrations, keys, Identity, authorization, admin APIs and Root DI.
---

:::tip[New in v0.9.0]
This guide targets **v0.10.0**. Install the OIDC Server Go sub-module via `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0`.
:::

Place the following files in one `package main`. The first three functions come from `docs/site/static/examples/oidcserver.go`. Reuse your existing Identity service and unit of work.

## Step 1. Add the submodule and migrations

With the application and `pangolin` checkouts side by side, run this from the application's module directory. Use `go work use` instead of `go work init` if you have a workspace.

```sh
go work init . ../pangolin ../pangolin/modules/oidcserver ../pangolin/modules/identity/oidc
```

Run `migrate` during deployment with a migration account. If you already manage Identity and Audit, add only the `oidcserver` source and entry. `d.Engine` selects the PostgreSQL, MySQL or SQLite version of `4940001_oidc_records.sql`.

```go title="schema.go"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func migrate(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"identity":    iddb.MigrationsFor(d.Engine),
		"audit":       audit.MigrationsFor(d.Engine),
		"audit_chain": audit.ChainMigrationsFor(d.Engine),
		"oidcserver":  opdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4400001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "audit", Directory: "audit"},
		{Module: "audit_chain", Directory: "audit_chain", DependsOn: []string{"audit"}},
		{Module: "oidcserver", Directory: "oidcserver"},
	})
}
```

## Step 2. Connect Identity, keys and authorization

Provision these purposes once in the [KeyRing](../../keyring.md) for `acme`. Persist and share the keys across nodes. The sample's in-memory keys are temporary.

| Purpose | Algorithm | Use |
|---|---|---|
| `oidc.acme` | RS256 | Sign tokens and publish verification keys through JWKS |
| `oidc.records.acme` | AES-256-GCM | Encrypt grants, consent records and challenges |

Pass the same `identity.Config` used to build `users`, including `KeyRing` and `Encryptor`. A shared MFA challenge store allows another node to complete the second step.

```go title="provider.go"
package main

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
)

func providerConfig(origin, tenant string, users *identity.Service,
	id identity.Config, d database.Dialect, manager uow.UnitOfWorkManager,
	authorize func(context.Context, op.Access) error,
) (op.Config, error) {
	records, err := opdb.New(d, id.Encryptor)
	if err != nil {
		return op.Config{}, err
	}
	adapter := identityadapter.NewWithChallenges(users, id,
		identityadapter.ChallengeStore{Store: records})
	return op.Config{
		Tenant: tenant, Issuer: origin + "/t/" + tenant, Product: "Acme",
		UserAudience: "reports-api", ServiceAudience: "reports-jobs",
		Scopes: []string{"reports.read"},
		Clock:  clock.Effective(id.Clock), Keys: id.KeyRing, Identity: adapter,
		Store: records, UOW: manager, Audit: audit.NewRecorder(d),
		Authorize: authorize,
	}, nil
}
```

Connect `authorize` to your policies. Authentication alone does not authorize the employee to grant access to `reports`.

| Operation | `op.Access.Action` | Check |
|---|---|---|
| Create a public client | `admin.access`, `client.create`, `client.policy` | Authenticated operator, tenant, target and privileges |
| Consent, issue and use a grant | `grant.consent`, `grant.issue`, `grant.use` | `Subject`, `ClientID`, `Scopes` and ownership |
| Release a claim | `claim.issue` | Consent and current disclosure policy |

Return an error if the authority is unavailable or a decision cannot be made. Keep the local JWT verifier on existing routes. Validate access tokens for the reports API against its configured issuer and audience.

## Step 3. Mount protocol endpoints and optional administration

For `origin` of `https://login.example.org` and tenant `acme` the issuer is `https://login.example.org/t/acme`. Preserve the prefix and let the OP control its unit of work.

```go title="routes.go"
package main

import (
	"net/http"

	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

func mount(mux *http.ServeMux, server *op.Server, origin, tenant string,
	adminSession op.AdminSession,
) error {
	prefix := "/t/" + tenant + "/"
	if adminSession != nil {
		admin, err := server.Admin(origin, adminSession)
		if err != nil {
			return err
		}
		mux.Handle(prefix+"api/v1/oidc-admin/", admin)
	}
	mux.Handle(prefix, server)
	return nil
}
```

Pass `nil` for `adminSession` to omit the admin API. Otherwise verify the operator's session, applicable MFA and CSRF for writes, and return a context bound to the user and tenant. Writes require the admin `Origin` and `Content-Type: application/json`. Retrieve the API definition with `op.AdminOpenAPI()`.

## Step 4. Choose direct construction or Root DI

The sample calls `op.New(ctx, cfg)` and then `mount`. With an existing Root, add `root` to your existing `runtime.StartRoot` call. Resolve the tenant after startup succeeds.

```go title="bootstrap.go"
package main

import (
	"context"
	"fmt"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/runtime"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

func startProvider(ctx context.Context, host runtime.Host, mux *http.ServeMux,
	origin string, cfg op.Config, admin op.AdminSession,
) error {
	root := &op.Module{Tenants: []op.Config{cfg}}
	if err := runtime.StartRoot(ctx, host, root); err != nil {
		return err
	}
	server, ok := root.Server(cfg.Tenant)
	if !ok {
		return fmt.Errorf("OIDC tenant %q unavailable", cfg.Tenant)
	}
	return mount(mux, server, origin, cfg.Tenant, admin)
}
```

For Root DI, use `ReplaceContract` in the host module's `PostConfigure` and leave the corresponding config fields empty.

| Responsibility | Contract | With `op.New` |
|---|---|---|
| Reuse a verified host session | `SessionResolver` | `Config.Sessions` |
| Local and upstream sign-in | `AuthenticationProvider` | `Config.Authentication` |
| Report verified authentication strength | `ACRProvider` | `Config.ACR` |
| Provide UserInfo names | `UserInfoClaimsProvider` | `Config.UserInfo` |
When migrating from the former UI integration, remove renderer registration and brand settings. Handle HTTP responses in the host instead. Keep resource authorization in `Config.Authorize`. Supply a custom `MFAAuthenticator` through the `AuthenticationProvider` result’s `LoginMethods.MFA`.

Next　[Minimal sign-in UI](login.md)
