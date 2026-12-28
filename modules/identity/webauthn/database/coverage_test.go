package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	wadb "github.com/pangolin-framework/pangolin/modules/identity/webauthn/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestWebAuthnDBStoreErrorPaths(t *testing.T) {
	ctx := context.Background()
	if _, err := wadb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("nil DB err = %v", err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wacov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"wa": wadb.MigrationsFor(dbport.EngineSQLite),
	}), 4970004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "wa", Directory: "wa"}}); err != nil {
		t.Fatal(err)
	}
	st, err := wadb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()

	// Not-found mutations & reads.
	if _, ok, err := st.GetCredentialByID(aCtx, "t-1", "none"); err != nil || ok {
		t.Fatalf("missing by id = (%v, %v)", ok, err)
	}
	if _, ok, err := st.GetCredentialByCredentialID(aCtx, "t-1", "none"); err != nil || ok {
		t.Fatalf("missing by cid = (%v, %v)", ok, err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := st.FreezeCredential(txCtx, "t-1", "none", "r", now); !errors.Is(err, webauthn.ErrNotFound) {
			return errors.New("expected freeze ErrNotFound")
		}
		if err := st.RenameCredential(txCtx, "t-1", "acc", "none", "n", now); !errors.Is(err, webauthn.ErrNotFound) {
			return errors.New("expected rename ErrNotFound")
		}
		if err := st.UnfreezeCredential(txCtx, "t-1", "none", now); !errors.Is(err, webauthn.ErrNotFound) {
			return errors.New("expected unfreeze ErrNotFound")
		}
		if err := st.DeleteCredential(txCtx, "t-1", "acc", "none"); !errors.Is(err, webauthn.ErrNotFound) {
			return errors.New("expected delete ErrNotFound")
		}
		cred := webauthn.Credential{
			ID: "wac_c1", TenantID: "t-1", AccountID: "acc", CredentialID: "cid_c1",
			PublicKeyCOSE: []byte{1}, Algorithm: webauthn.AlgEdDSA, CreatedAt: now, LastUsedAt: &now, UpdatedAt: now,
		}
		if err := st.InsertCredential(txCtx, cred); err != nil {
			return err
		}
		list, err := st.ListAccountCredentials(txCtx, "t-1", "acc")
		if err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
			return errors.New("bad ListAccountCredentials in UOW")
		}
		if _, ok, err := st.GetCredentialByID(txCtx, "t-1", "wac_c1"); err != nil || !ok {
			return errors.New("bad GetCredentialByID in UOW")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Non-RW writes fail closed.
	if err := st.InsertCredential(aCtx, webauthn.Credential{TenantID: "t-1"}); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.UpdateCredentialUsage(aCtx, "t-1", "x", 0, 1, false, now); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.FreezeCredential(aCtx, "t-1", "x", "r", now); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.RenameCredential(aCtx, "t-1", "a", "x", "n", now); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.UnfreezeCredential(aCtx, "t-1", "x", now); err == nil {
		t.Fatal("expected UOW required")
	}
	if err := st.DeleteCredential(aCtx, "t-1", "a", "x"); err == nil {
		t.Fatal("expected UOW required")
	}
	// Unscoped fails closed.
	if _, _, err := st.GetCredentialByCredentialID(ctx, "t-1", "cid_c1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.InsertCredential(ctx, webauthn.Credential{TenantID: "t-1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.UpdateCredentialUsage(ctx, "t-1", "x", 0, 1, false, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.FreezeCredential(ctx, "t-1", "x", "r", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.RenameCredential(ctx, "t-1", "a", "x", "n", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.UnfreezeCredential(ctx, "t-1", "x", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	if err := st.DeleteCredential(ctx, "t-1", "a", "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("expected scope denied")
	}
	// Corrupt timestamps + dropped-table error branches cover scanCredRow and exec errors.
	if _, err := res.Pool().Exec(`UPDATE pangolin_identity_webauthn_credentials SET created_at = 'bad-ts' WHERE id = 'wac_c1'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.GetCredentialByID(aCtx, "t-1", "wac_c1"); err == nil {
		t.Fatal("expected bad created_at error")
	}
	if _, err := res.Pool().Exec(`DROP TABLE pangolin_identity_webauthn_credentials`); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertCredential(txCtx, webauthn.Credential{TenantID: "t-1", ID: "x", CreatedAt: now, UpdatedAt: now})
	}); err == nil {
		t.Fatal("expected insert error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateCredentialUsage(txCtx, "t-1", "x", 0, 1, false, now)
	}); err == nil {
		t.Fatal("expected update error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.FreezeCredential(txCtx, "t-1", "x", "r", now)
	}); err == nil {
		t.Fatal("expected freeze error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.RenameCredential(txCtx, "t-1", "a", "x", "n", now)
	}); err == nil {
		t.Fatal("expected rename error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UnfreezeCredential(txCtx, "t-1", "x", now)
	}); err == nil {
		t.Fatal("expected unfreeze error")
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.DeleteCredential(txCtx, "t-1", "a", "x")
	}); err == nil {
		t.Fatal("expected delete error")
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetCredentialByID(aCtx, "t-1", "wac_c1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := st.GetCredentialByCredentialID(aCtx, "t-1", "cid_c1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListAccountCredentials(aCtx, "t-1", "acc"); err == nil {
		t.Fatal("expected closed DB error")
	}
}
