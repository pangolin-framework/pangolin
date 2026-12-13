package database

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAPIKeyGetForShareGuardsAndConcurrentRevokeSerialization(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "apikey_lock.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4920001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS test_activations (id TEXT PRIMARY KEY, key_id TEXT NOT NULL, seq INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	store, err := NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clk,
	})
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
	workerP := scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return workerP, "t1", true
	}, akUOWTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	workerCtx, err := reg.Bind(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}

	now := clk.Now()
	if err := store.Create(ctx, apikey.APIKey{
		ID: "ak_lock_1", Scope: sc, Name: "lock-key", Prefix: "pgak_lock",
		SecretHash: apikey.HashSecret("lock-secret"), Creator: scope.PrincipalRef{Kind: "user", ID: "alice"},
		AuthorityMode: apikey.AuthorityModeIndependentService,
		Permissions:   []string{"deployments.write"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. GetForShare and Revalidate(LockRow: true) MUST fail closed outside a ReadWrite UOW!
	if err := store.Create(ctx, apikey.APIKey{ID: "bad-mode"}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create invalid AuthorityMode = %v, want ErrInvalid", err)
	}
	if _, err := store.GetForShare(ctx, sc, "ak_lock_1"); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("GetForShare outside UOW = %v, want ErrRequired", err)
	}
	if err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		_, err := store.GetForShare(txCtx, sc, "ak_lock_1")
		if !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("GetForShare in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		return err
	}); !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("ReadOnly UOW guard = %v, want ErrReadOnly", err)
	}
	if err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, err := store.GetForShare(txCtx, sc, "missing-key"); !errors.Is(err, apikey.ErrNotFound) {
			t.Fatalf("GetForShare missing = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("ReadWrite GetForShare missing check: %v", err)
	}
	if _, err := svc.Revalidate(workerCtx, apikey.RevalidateRequest{
		Target: sc, KeyID: "ak_lock_1", Permission: "deployments.write", LockRow: true,
	}); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("Revalidate(LockRow:true) outside UOW = %v, want ErrRequired", err)
	}

	// 2. AK-011: Barrier-synchronized concurrency — Revoke vs multiple Revalidate(LockRow:true) + activation writes.
	// Every transaction serializes strictly: once Revoke commits, NO subsequent activation can succeed.
	const activators = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	var revokedCommitted atomic.Bool
	var postRevokeActivations atomic.Int32
	var activatedCount atomic.Int32
	var deniedCount atomic.Int32

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
			return store.RevokeWithReason(txCtx, sc, "ak_lock_1", "concurrent-revoke", clk.Now())
		})
		if err != nil {
			t.Errorf("concurrent RevokeWithReason failed: %v", err)
			return
		}
		revokedCommitted.Store(true)
	}()

	for i := 0; i < activators; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			sawRevokedBeforeBegin := revokedCommitted.Load()
			err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				if _, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
					Target: sc, KeyID: "ak_lock_1", Permission: "deployments.write", LockRow: true,
				}); err != nil {
					return err
				}
				ex, err := dbport.Current(txCtx)
				if err != nil {
					return err
				}
				_, err = ex.Exec(txCtx, "INSERT INTO test_activations(id, key_id, seq) VALUES(?, ?, ?)", fmt.Sprintf("act-%d", idx), "ak_lock_1", idx)
				return err
			})
			if err == nil {
				activatedCount.Add(1)
				if sawRevokedBeforeBegin {
					postRevokeActivations.Add(1)
				}
			} else if errors.Is(err, scope.ErrDenied) {
				deniedCount.Add(1)
			} else {
				t.Errorf("activator %d unexpected error: %v", idx, err)
			}
		}()
	}

	close(start)
	wg.Wait()

	if postRevokeActivations.Load() != 0 {
		t.Fatalf("AK-011 violation: %d activations succeeded AFTER revoke already committed", postRevokeActivations.Load())
	}
	if activatedCount.Load()+deniedCount.Load() != activators {
		t.Fatalf("unexpected outcomes: activated=%d denied=%d total=%d", activatedCount.Load(), deniedCount.Load(), activators)
	}
	// Post-revoke activation MUST always fail closed.
	err = mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target: sc, KeyID: "ak_lock_1", Permission: "deployments.write", LockRow: true,
		})
		return err
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("post-revoke Revalidate(LockRow:true) = %v, want ErrDenied", err)
	}

	// P2 #6: Create normalizes nil Permissions slice to JSON "[]" (not "null").
	nilPermKey := apikey.APIKey{
		ID:            "ak_nil_perms",
		Scope:         sc,
		Name:          "nil-perms",
		Prefix:        "pgak_nilperm0",
		SecretHash:    apikey.HashSecret("nil-perm-secret"),
		Creator:       scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "alice"},
		AuthorityMode: apikey.AuthorityModeIndependentService,
		Permissions:   nil,
		CreatedAt:     clk.Now(),
		UpdatedAt:     clk.Now(),
	}
	if err := store.Create(ctx, nilPermKey); err != nil {
		t.Fatalf("store.Create(nil perms): %v", err)
	}
	var rawPerms string
	tbl := d.Table("pangolin_security", "api_keys")
	if err := res.Pool().QueryRowContext(ctx, "SELECT permissions_json FROM "+tbl+" WHERE id = ?", "ak_nil_perms").Scan(&rawPerms); err != nil {
		t.Fatal(err)
	}
	if rawPerms != "[]" {
		t.Fatalf("permissions_json for nil slice = %q, want \"[]\"", rawPerms)
	}

	// Nit #14: Corrupt permissions JSON in DB MUST fail closed instead of silently returning empty permissions.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE "+tbl+" SET permissions_json = 'not-json' WHERE id = ?", "ak_lock_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, sc, "ak_lock_1"); err == nil {
		t.Fatal("expected error when permissions JSON is corrupt, got nil")
	}
}
