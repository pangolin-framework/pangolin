package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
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
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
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
	ceiling, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: creatorAuthz})
	if err != nil {
		t.Fatal(err)
	}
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

type stubStore struct {
	base                  apikey.Store
	createErr             error
	rotateErr             error
	listExpiringErr       error
	markExpiryNotifiedErr error
	findOverride          func(ctx context.Context, hash string) (apikey.APIKey, error)
}

func (s *stubStore) Create(ctx context.Context, key apikey.APIKey) error {
	if s.createErr != nil {
		return s.createErr
	}
	return s.base.Create(ctx, key)
}
func (s *stubStore) Get(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	return s.base.Get(ctx, target, keyID)
}
func (s *stubStore) GetForShare(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	return s.base.GetForShare(ctx, target, keyID)
}
func (s *stubStore) FindBySecretHash(ctx context.Context, secretHash string) (apikey.APIKey, error) {
	if s.findOverride != nil {
		return s.findOverride(ctx, secretHash)
	}
	return s.base.FindBySecretHash(ctx, secretHash)
}
func (s *stubStore) List(ctx context.Context, target scope.ScopeRef) ([]apikey.APIKey, error) {
	return s.base.List(ctx, target)
}
func (s *stubStore) ListByCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) ([]apikey.APIKey, error) {
	return s.base.ListByCreator(ctx, target, creator)
}
func (s *stubStore) ListPage(ctx context.Context, target scope.ScopeRef, q apikey.PageQuery) ([]apikey.APIKey, int64, error) {
	return s.base.ListPage(ctx, target, q)
}
func (s *stubStore) Rotate(ctx context.Context, target scope.ScopeRef, keyID, expectedSecretHash, newPrefix, newSecretHash, prevSecretHash string, prevExpiresAt *time.Time, now time.Time) (apikey.APIKey, error) {
	if s.rotateErr != nil {
		return apikey.APIKey{}, s.rotateErr
	}
	return s.base.Rotate(ctx, target, keyID, expectedSecretHash, newPrefix, newSecretHash, prevSecretHash, prevExpiresAt, now)
}
func (s *stubStore) Revoke(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
	return s.base.Revoke(ctx, target, keyID, at)
}
func (s *stubStore) RevokeWithReason(ctx context.Context, target scope.ScopeRef, keyID, reason string, at time.Time) error {
	return s.base.RevokeWithReason(ctx, target, keyID, reason, at)
}
func (s *stubStore) TouchLastUsed(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
	return s.base.TouchLastUsed(ctx, target, keyID, at)
}
func (s *stubStore) ListExpiringUnnotified(ctx context.Context, target scope.ScopeRef, now, cutoff time.Time) ([]apikey.APIKey, error) {
	if s.listExpiringErr != nil {
		return nil, s.listExpiringErr
	}
	return s.base.ListExpiringUnnotified(ctx, target, now, cutoff)
}
func (s *stubStore) MarkExpiryNotified(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
	if s.markExpiryNotifiedErr != nil {
		return s.markExpiryNotifiedErr
	}
	return s.base.MarkExpiryNotified(ctx, target, keyID, at)
}
func (s *stubStore) ReleaseExpiryNotificationClaim(ctx context.Context, target scope.ScopeRef, keyID string, claimedAt time.Time) error {
	if rel, ok := s.base.(interface {
		ReleaseExpiryNotificationClaim(context.Context, scope.ScopeRef, string, time.Time) error
	}); ok {
		return rel.ReleaseExpiryNotificationClaim(ctx, target, keyID, claimedAt)
	}
	return nil
}

func newTestSQLiteStore(t *testing.T) apikey.Store {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey_unit.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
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
	store, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestRegisterPermissionsAndNewServiceDefaults(t *testing.T) {
	if err := apikey.RegisterPermissions(nil); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("RegisterPermissions(nil) = %v, want ErrInvalid", err)
	}
	b := policy.NewDefinitionBuilder()
	if err := apikey.RegisterPermissions(b); err != nil {
		t.Fatalf("RegisterPermissions: %v", err)
	}
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, ok := reg.Get(apikey.PermissionRead); !ok {
		t.Fatalf("PermissionRead not registered")
	}
	if _, ok := reg.Get(apikey.PermissionManage); !ok {
		t.Fatalf("PermissionManage not registered")
	}

	if _, err := apikey.NewService(apikey.Config{}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NewService(nil store) = %v, want ErrInvalid", err)
	}
	// Default Clock path works cleanly.
	svc, err := apikey.NewService(apikey.Config{Store: newTestSQLiteStore(t), DefaultMode: apikey.AuthorityModeIndependentService})
	if err != nil {
		t.Fatalf("NewService default clock: %v", err)
	}
	creatorCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, apikey.PermissionRead, "books.read"}}
	if _, err := svc.Create(creatorCtx, authz, apikey.CreateRequest{
		Name:        "default-clock-key",
		Permissions: []string{"books.read"},
	}); err != nil {
		t.Fatalf("Create with default clock: %v", err)
	}
}

func TestServiceValidationErrorsListRotateRevokeNotifyAndAuthorizer(t *testing.T) {
	ctx := context.Background()
	baseStore := newTestSQLiteStore(t)
	stub := &stubStore{base: baseStore}
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

	var onExpiringErr error
	svc, err := apikey.NewService(apikey.Config{
		Store:       stub,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
		OnExpiring: func(_ context.Context, _ apikey.APIKey) error {
			return onExpiringErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	creatorCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	manageAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, apikey.PermissionRead, "books.read", "books.write"}}
	denyAuthz := fixedAuthz{allowed: nil}

	// Create validation & authz errors.
	if _, err := svc.Create(creatorCtx, denyAuthz, apikey.CreateRequest{Name: "k", Permissions: []string{"books.read"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Create denied = %v, want ErrDenied", err)
	}
	if _, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{Name: "  ", Permissions: []string{"books.read"}}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create empty name = %v, want ErrInvalid", err)
	}
	if _, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{Name: "k", Permissions: nil}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create empty perms = %v, want ErrInvalid", err)
	}
	past := now.Add(-time.Minute)
	if _, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{Name: "k", Permissions: []string{"books.read"}, ExpiresAt: &past}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create past expiry = %v, want ErrInvalid", err)
	}
	if _, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{Name: "k", Permissions: []string{"books.read", "  "}}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create blank perm = %v, want ErrInvalid", err)
	}
	// Store.Create error propagation.
	storeBoom := errors.New("boom-create")
	stub.createErr = storeBoom
	if _, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{Name: "k", Permissions: []string{"books.read"}}); !errors.Is(err, storeBoom) {
		t.Fatalf("Create store err = %v, want %v", err, storeBoom)
	}
	stub.createErr = nil

	// Duplicate permissions are deduplicated and sorted.
	exp := now.Add(2 * time.Hour)
	created, err := svc.Create(creatorCtx, manageAuthz, apikey.CreateRequest{
		Name:        "dedup-key",
		Permissions: []string{"books.write", "books.read", "books.write"},
		ExpiresAt:   &exp,
	})
	if err != nil {
		t.Fatalf("Create dedup: %v", err)
	}
	if !slices.Equal(created.Key.Permissions, []string{"books.read", "books.write"}) {
		t.Fatalf("dedup perms = %v", created.Key.Permissions)
	}

	// List authz failure and success.
	if _, err := svc.List(creatorCtx, denyAuthz); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("List denied = %v", err)
	}
	listed, err := svc.List(creatorCtx, manageAuthz)
	if err != nil || len(listed) != 1 || listed[0].ID != created.Key.ID {
		t.Fatalf("List = (%+v, %v)", listed, err)
	}

	// Rotate validation & error branches.
	if _, err := svc.Rotate(creatorCtx, denyAuthz, created.Key.ID, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Rotate denied = %v", err)
	}
	if _, err := svc.Rotate(creatorCtx, manageAuthz, created.Key.ID, -time.Second); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Rotate negative grace = %v, want ErrInvalid", err)
	}
	if _, err := svc.Rotate(creatorCtx, manageAuthz, "missing-id", 0); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Rotate missing = %v, want ErrNotFound", err)
	}
	rotBoom := errors.New("boom-rotate")
	stub.rotateErr = rotBoom
	if _, err := svc.Rotate(creatorCtx, manageAuthz, created.Key.ID, 0); !errors.Is(err, rotBoom) {
		t.Fatalf("Rotate store err = %v, want %v", err, rotBoom)
	}
	stub.rotateErr = nil
	// Rotate with zero grace period succeeds and clears previous secret.
	rotZero, err := svc.Rotate(creatorCtx, manageAuthz, created.Key.ID, 0)
	if err != nil || rotZero.Key.PrevSecretHash != "" {
		t.Fatalf("Rotate zero grace = (%+v, %v)", rotZero, err)
	}

	// NotifyExpiring validation and error paths.
	if _, err := svc.NotifyExpiring(ctx, t1Ref, 0); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NotifyExpiring window=0 = %v, want ErrInvalid", err)
	}
	if _, err := svc.NotifyExpiring(ctx, scope.ScopeRef{}, time.Hour); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NotifyExpiring invalid scope = %v, want ErrInvalid", err)
	}
	listExpBoom := errors.New("boom-list-exp")
	stub.listExpiringErr = listExpBoom
	if _, err := svc.NotifyExpiring(ctx, t1Ref, 4*time.Hour); !errors.Is(err, listExpBoom) {
		t.Fatalf("NotifyExpiring list err = %v, want %v", err, listExpBoom)
	}
	stub.listExpiringErr = nil

	notifyBoom := errors.New("boom-notify")
	onExpiringErr = notifyBoom
	if _, err := svc.NotifyExpiring(ctx, t1Ref, 4*time.Hour); !errors.Is(err, notifyBoom) {
		t.Fatalf("NotifyExpiring hook err = %v, want %v", err, notifyBoom)
	}
	onExpiringErr = nil

	markBoom := errors.New("boom-mark")
	stub.markExpiryNotifiedErr = markBoom
	if _, err := svc.NotifyExpiring(ctx, t1Ref, 4*time.Hour); !errors.Is(err, markBoom) {
		t.Fatalf("NotifyExpiring mark err = %v, want %v", err, markBoom)
	}
	stub.markExpiryNotifiedErr = nil

	// Verify edge cases: nil receiver, nil ctx, wrong kind, empty secret, unknown secret, expired key.
	var nilSvc *apikey.Service
	if _, err := nilSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "x"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("nilSvc.Verify = %v", err)
	}
	if _, err := svc.Verify(nil, secid.Credential{Kind: secid.APIKeyKind, Value: "x"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify nil ctx = %v", err)
	}
	if _, err := svc.Verify(ctx, secid.Credential{Kind: "bearer", Value: rotZero.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify wrong kind = %v", err)
	}
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "   "}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify blank value = %v", err)
	}
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgak_unknown_secret"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify unknown secret = %v", err)
	}

	// Authorizer edge cases: unbound ctx, delegation to base, nil base, unknown key, expired key.
	authzWithBase, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: manageAuthz})
	if err != nil {
		t.Fatal(err)
	}
	authzNoBase, err := svc.NewAuthorizer(apikey.AuthorizerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := authzWithBase.Authorize(ctx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorizer unbound ctx = %v, want ErrDenied", err)
	}
	// Non-apikey user delegates to base (allow and deny).
	if err := authzWithBase.Authorize(creatorCtx, "books.read"); err != nil {
		t.Fatalf("Authorizer delegate allow = %v", err)
	}
	if err := authzWithBase.Authorize(creatorCtx, "books.delete"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorizer delegate deny = %v", err)
	}
	// Non-apikey user with nil base is denied.
	if err := authzNoBase.Authorize(creatorCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorizer nil base = %v, want ErrDenied", err)
	}
	// Unknown apikey principal is denied.
	unknownKeyCtx := bindPrincipal(t, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:missing"}, "t1")
	if err := authzWithBase.Authorize(unknownKeyCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorizer unknown key = %v, want ErrDenied", err)
	}

	// Advance clock past key expiry -> Verify, Rotate, and Authorizer all reject.
	now = exp.Add(time.Minute)
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotZero.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("Verify expired = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Rotate(creatorCtx, manageAuthz, created.Key.ID, 0); !errors.Is(err, apikey.ErrExpired) {
		t.Fatalf("Rotate expired = %v, want ErrExpired", err)
	}
	keyCtx := bindPrincipal(t, created.Key.PrincipalRef(), "t1")
	if err := authzWithBase.Authorize(keyCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorizer expired key = %v, want ErrDenied", err)
	}

	// Revoke validation & errors, then Rotate revoked key -> ErrRevoked.
	if err := svc.Revoke(creatorCtx, denyAuthz, created.Key.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Revoke denied = %v", err)
	}
	if err := svc.Revoke(creatorCtx, manageAuthz, "missing-id"); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("Revoke missing = %v, want ErrNotFound", err)
	}
	if err := svc.Revoke(creatorCtx, manageAuthz, created.Key.ID); err != nil {
		t.Fatalf("Revoke without OnRevoked hook: %v", err)
	}
	if _, err := svc.Rotate(creatorCtx, manageAuthz, created.Key.ID, 0); !errors.Is(err, apikey.ErrRevoked) {
		t.Fatalf("Rotate revoked = %v, want ErrRevoked", err)
	}
}
