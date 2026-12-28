package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func TestServiceRevokeCreatorBoundByUser(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ak.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dbport.EngineSQLite),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := apikeydb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	var hookCalls int
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	reg, err := scope.NewRegistry(idFn, tenancy.Provider{
		Authority: &dynamicTenantAuth{active: map[string]bool{"t1:user:alice": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness:    apikey.PrincipalLivenessFunc(func(context.Context, string, scope.PrincipalRef) error { return nil }),
		Membership:  reg,
		Permissions: faultPolicyAuthorizer{err: nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: ca,
		Clock:            clk,
		OnRevoked: func(context.Context, scope.ScopeRef, string) {
			hookCalls++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RevokeCreatorBoundByUser(ctx, "", "alice", "r"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("empty tenant err = %v", err)
	}
	uCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, apikey.PermissionRead, "items.read"}}
	var revoked int
	if err := mgr.Within(uCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := svc.Create(txCtx, authz, apikey.CreateRequest{
			Name: "k1", Permissions: []string{"items.read"},
		}); err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		var rErr error
		revoked, rErr = svc.RevokeCreatorBoundByUser(txCtx, "t1", "alice", "scim.deprovision")
		if rErr != nil {
			t.Fatalf("RevokeCreatorBoundByUser failed: %v", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if revoked != 1 || hookCalls != 1 {
		t.Fatalf("revoked=%d hookCalls=%d, want 1/1", revoked, hookCalls)
	}
}
