package database

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAPIKeyStoreUOWCommitRollbackListByCreatorAndReadOnlyTouch(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "apikey_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4910004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	sc := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	exp := now.Add(time.Hour)
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	}, akUOWTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	uowCtx, err := reg.Bind(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}

	// 1. ReadWrite UOW exercises Create, Get, FindBySecretHash, List, ListByCreator, Rotate, TouchLastUsed,
	//    ListExpiringUnnotified, MarkExpiryNotified, ReleaseExpiryNotificationClaim, RevokeWithReason.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		k1 := apikey.APIKey{
			ID: "ak-uow-1", Scope: sc, Name: "a1", Prefix: "pgak_a1",
			SecretHash: apikey.HashSecret("s1"), Creator: alice,
			AuthorityMode: apikey.AuthorityModeIndependentService,
			Permissions:   []string{"books.read"}, ExpiresAt: &exp,
			CreatedAt: now, UpdatedAt: now,
		}
		k2 := apikey.APIKey{
			ID: "ak-uow-2", Scope: sc, Name: "b1", Prefix: "pgak_b1",
			SecretHash: apikey.HashSecret("s2"), Creator: bob,
			AuthorityMode: apikey.AuthorityModeIndependentService,
			Permissions:   []string{"books.read"}, ExpiresAt: &exp,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := store.Create(txCtx, k1); err != nil {
			return err
		}
		if err := store.Create(txCtx, k2); err != nil {
			return err
		}
		if _, err := store.Get(txCtx, sc, k1.ID); err != nil {
			return err
		}
		if _, err := store.FindBySecretHash(txCtx, k1.SecretHash); err != nil {
			return err
		}
		all, err := store.List(txCtx, sc)
		if err != nil || len(all) != 2 {
			t.Fatalf("List in UOW = (%d, %v)", len(all), err)
		}
		byAlice, err := store.ListByCreator(txCtx, sc, alice)
		if err != nil || len(byAlice) != 1 || byAlice[0].ID != k1.ID {
			t.Fatalf("ListByCreator(alice) in UOW = (%+v, %v)", byAlice, err)
		}
		if err := store.TouchLastUsed(txCtx, sc, k1.ID, now.Add(time.Minute)); err != nil {
			return err
		}
		grace := now.Add(5 * time.Minute)
		if _, err := store.Rotate(txCtx, sc, k1.ID, k1.SecretHash, "pgak_a1n", apikey.HashSecret("s1new"), k1.SecretHash, &grace, now.Add(time.Minute)); err != nil {
			return err
		}
		expList, err := store.ListExpiringUnnotified(txCtx, sc, now, now.Add(2*time.Hour))
		if err != nil || len(expList) != 2 {
			t.Fatalf("ListExpiringUnnotified in UOW = (%d, %v)", len(expList), err)
		}
		if err := store.MarkExpiryNotified(txCtx, sc, k1.ID, now.Add(time.Minute)); err != nil {
			return err
		}
		if err := store.ReleaseExpiryNotificationClaim(txCtx, sc, k1.ID, now.Add(time.Minute)); err != nil {
			return err
		}
		if err := store.RevokeWithReason(txCtx, sc, k2.ID, "rotated out", now.Add(2*time.Minute)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadWrite UOW commit: %v", err)
	}

	gotK2, err := store.Get(ctx, sc, "ak-uow-2")
	if err != nil || gotK2.RevokedAt == nil || gotK2.RevokeReason != "rotated out" {
		t.Fatalf("Get(ak-uow-2) after commit = (%+v, %v)", gotK2, err)
	}
	byBob, err := store.ListByCreator(ctx, sc, bob)
	if err != nil || len(byBob) != 1 || byBob[0].RevokeReason != "rotated out" {
		t.Fatalf("ListByCreator(bob) outside UOW = (%+v, %v)", byBob, err)
	}

	// 2. ReadOnly UOW: TouchLastUsed MUST be a safe no-op that does NOT poison the UOW!
	if err := mgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if err := store.TouchLastUsed(txCtx, sc, "ak-uow-1", now.Add(10*time.Minute)); err != nil {
			return err
		}
		_, err := store.ListByCreator(txCtx, sc, alice)
		return err
	}); err != nil {
		t.Fatalf("ReadOnly UOW with TouchLastUsed must succeed cleanly, got %v", err)
	}

	// 3. Rollback discards Create.
	sentinel := errors.New("rollback apikey")
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if err := store.Create(txCtx, apikey.APIKey{
			ID: "ak-rb", Scope: sc, Name: "rb", Prefix: "pgak_rb",
			SecretHash: apikey.HashSecret("srb"), Creator: alice,
			AuthorityMode: apikey.AuthorityModeIndependentService,
			Permissions:   []string{"books.read"}, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("rollback UOW err = %v", err)
	}
	if _, err := store.Get(ctx, sc, "ak-rb"); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("rolled-back key should not exist, got %v", err)
	}
}

type akUOWTenantProv struct{}

func (akUOWTenantProv) Kinds() []string { return []string{"tenant"} }
func (akUOWTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (akUOWTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
