package database_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestKeyRingStoreUOWCommitRollbackAndReadOnly(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "keyring_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"keyring": keyringdb.MigrationsFor(d.Engine),
	}), 4200001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "keyring", Directory: "keyring"}}); err != nil {
		t.Fatal(err)
	}
	store, err := keyringdb.NewStore(res.Pool(), d, nil)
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

	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	_, priv1, _ := ed25519.GenerateKey(rand.Reader)
	_, priv2, _ := ed25519.GenerateKey(rand.Reader)
	aesMat := make([]byte, 32)
	_, _ = rand.Read(aesMat)

	k1 := keyring.Key{
		ID: "k-uow-1", Purpose: keyring.PurposeJWTSigning, Algorithm: keyring.AlgEd25519,
		State: keyring.StateActive, Material: keyring.NewSecretBytes(priv1), CreatedAt: now,
	}
	k2 := keyring.Key{
		ID: "k-uow-2", Purpose: keyring.PurposeJWTSigning, Algorithm: keyring.AlgEd25519,
		State: keyring.StateActive, Material: keyring.NewSecretBytes(priv2), CreatedAt: now.Add(time.Minute),
	}

	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, krUOWTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	uowCtx, err := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. ReadWrite UOW exercises PutIfNoActive, List, Get, Active, Rotate, Revoke on MaxOpen:1.
	if err := mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		cur, inserted, err := store.PutIfNoActive(txCtx, k1)
		if err != nil || !inserted || cur.ID != k1.ID {
			t.Fatalf("PutIfNoActive in UOW = (%+v, %v, %v)", cur, inserted, err)
		}
		if _, err := store.Get(txCtx, keyring.PurposeJWTSigning, k1.ID); err != nil {
			return err
		}
		if _, err := store.Active(txCtx, keyring.PurposeJWTSigning); err != nil {
			return err
		}
		if _, err := store.List(txCtx, keyring.PurposeJWTSigning); err != nil {
			return err
		}
		if err := store.Rotate(txCtx, k2); err != nil {
			return err
		}
		if err := store.Revoke(txCtx, keyring.PurposeJWTSigning, k1.ID); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("ReadWrite UOW commit: %v", err)
	}

	// 2. Rollback discards PutIfNoActive.
	sentinel := errors.New("rollback keyring")
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		k3 := keyring.Key{
			ID: "k-uow-rb", Purpose: keyring.PurposeOIDCSecret, Algorithm: keyring.AlgAES256GCM,
			State: keyring.StateActive, Material: keyring.NewSecretBytes(aesMat), CreatedAt: now,
		}
		if _, _, err := store.PutIfNoActive(txCtx, k3); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("rollback UOW err = %v", err)
	}
	if _, err := store.Get(ctx, keyring.PurposeOIDCSecret, "k-uow-rb"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("rolled-back key should not exist, got %v", err)
	}

	// 3. ReadOnly UOW rejects PutIfNoActive, Rotate, Revoke.
	err = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		if _, _, err := store.PutIfNoActive(txCtx, k1); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("PutIfNoActive in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if err := store.Rotate(txCtx, k2); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("Rotate in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		if err := store.Revoke(txCtx, keyring.PurposeJWTSigning, k2.ID); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("Revoke in ReadOnly UOW = %v, want ErrReadOnly", err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("ReadOnly UOW err = %v", err)
	}
}

type krUOWTenantProv struct{}

func (krUOWTenantProv) Kinds() []string { return []string{"tenant"} }
func (krUOWTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (krUOWTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
