package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fixedAuthz struct {
	allowed []string
}

func (f fixedAuthz) Authorize(_ context.Context, perm string) error {
	if slices.Contains(f.allowed, perm) {
		return nil
	}
	return scope.ErrDenied
}

type tenantProv struct{}

func (tenantProv) Kinds() []string { return []string{"tenant"} }
func (tenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (tenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindPrincipal(t *testing.T, p scope.PrincipalRef, tenantID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return p, tenantID, true
	}, tenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestAPIKeyCeilingRotationRevocationAndExpiryNotifications(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	var disconnectedKey string
	var notifiedKeys []string
	store, _ := apikeydb.NewStore(res.Pool(), dialect)
	svc, err := apikey.NewService(apikey.Config{
		Store: store,
		Clock: func() time.Time { return now },
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			disconnectedKey = keyID
		},
		OnExpiring: func(_ context.Context, key apikey.APIKey) error {
			notifiedKeys = append(notifiedKeys, key.ID)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	creatorCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	creatorAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, apikey.PermissionRead, "books.read"}}

	// Escalation attempt: requesting "books.delete" that creator does NOT hold fails closed!
	if _, err := svc.Create(creatorCtx, creatorAuthz, apikey.CreateRequest{
		Name:        "ci-bot",
		Permissions: []string{"books.read", "books.delete"},
	}); !errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("escalation Create = %v, want ErrPermissionEscalation", err)
	}

	// Valid creation within creator's ceiling with expiry in 24h.
	exp := now.Add(24 * time.Hour)
	created, err := svc.Create(creatorCtx, creatorAuthz, apikey.CreateRequest{
		Name:        "ci-bot",
		Permissions: []string{"books.read"},
		ExpiresAt:   &exp,
	})
	if err != nil || created.Secret == "" {
		t.Fatalf("Create = (%+v, %v)", created, err)
	}

	// Verify via identity.Pipeline and test ceiling Authorizer.
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}
	authedCtx, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: created.Secret})
	if err != nil {
		t.Fatalf("AuthenticateCredential: %v", err)
	}
	p, tenant, ok := secid.Identity(authedCtx)
	if !ok || p.Kind != secid.PrincipalService || tenant != "t1" {
		t.Fatalf("Identity = (%+v, %q, %v)", p, tenant, ok)
	}
	keyScopeCtx := bindPrincipal(t, p, "t1")
	ceiling := svc.Authorizer(creatorAuthz)
	if err := ceiling.Authorize(keyScopeCtx, "books.read"); err != nil {
		t.Fatalf("allowed perm failed: %v", err)
	}
	if err := ceiling.Authorize(keyScopeCtx, apikey.PermissionManage); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("out-of-ceiling perm allowed: %v", err)
	}

	// Zero-downtime rotation with 1-hour grace period.
	rotated, err := svc.Rotate(creatorCtx, creatorAuthz, created.Key.ID, time.Hour)
	if err != nil || rotated.Secret == created.Secret {
		t.Fatalf("Rotate = (%+v, %v)", rotated, err)
	}
	// Both old and new keys work during grace window.
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: created.Secret}); err != nil {
		t.Fatalf("old key failed during grace: %v", err)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("new key failed during grace: %v", err)
	}
	// Advance clock past grace window -> old key fails, new key still succeeds.
	now = now.Add(2 * time.Hour)
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: created.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("old key accepted after grace: %v", err)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("new key failed after grace: %v", err)
	}

	// Expiry reminder fires once within 48h window.
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	expiring, err := svc.NotifyExpiring(ctx, t1Ref, 48*time.Hour)
	if err != nil || len(expiring) != 1 || len(notifiedKeys) != 1 {
		t.Fatalf("NotifyExpiring = (%d, %v)", len(expiring), err)
	}
	expiring2, err := svc.NotifyExpiring(ctx, t1Ref, 48*time.Hour)
	if err != nil || len(expiring2) != 0 {
		t.Fatalf("duplicate NotifyExpiring = (%d, %v)", len(expiring2), err)
	}

	// Instant revocation invokes OnRevoked (realtime disconnect hook) and rejects immediately.
	if err := svc.Revoke(creatorCtx, creatorAuthz, created.Key.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if disconnectedKey != created.Key.ID {
		t.Fatalf("OnRevoked not triggered: got %q", disconnectedKey)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("revoked key accepted: %v", err)
	}
	if err := ceiling.Authorize(keyScopeCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("revoked key authorized: %v", err)
	}
}

func TestAPIKeyMigrationsForAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(apikeydb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
