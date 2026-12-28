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

func TestWebAuthnDBStoreRoundTripCASAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wa.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"webauthn": wadb.MigrationsFor(dbport.EngineSQLite),
	}), 4970004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "webauthn", Directory: "webauthn"}}); err != nil {
		t.Fatal(err)
	}
	st, err := wadb.NewStore(res.Pool(), res.Dialect())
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
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()

	cred := webauthn.Credential{
		ID: "wac_1", TenantID: "t-1", AccountID: "acc_1", CredentialID: "cred-b64",
		PublicKeyCOSE: []byte{0xa1, 0x01, 0x02}, Algorithm: webauthn.AlgES256,
		AAGUID: "00000000-0000-0000-0000-000000000001", Name: "Key 1",
		Transports: []string{"usb"}, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertCredential(txCtx, cred)
	}); err != nil {
		t.Fatalf("InsertCredential: %v", err)
	}
	// Duplicate rejected.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.InsertCredential(txCtx, cred)
	}); !errors.Is(err, webauthn.ErrConflict) {
		t.Fatalf("duplicate InsertCredential err = %v, want ErrConflict", err)
	}
	got, ok, err := st.GetCredentialByCredentialID(aCtx, "t-1", "cred-b64")
	if err != nil || !ok || got.ID != "wac_1" || len(got.Transports) != 1 {
		t.Fatalf("GetCredentialByCredentialID = (%+v, %v, %v)", got, ok, err)
	}
	// Synced passkey 0 -> 0 succeeds.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateCredentialUsage(txCtx, "t-1", "wac_1", 0, 0, true, now.Add(time.Minute))
	}); err != nil {
		t.Fatalf("synced 0->0 update failed: %v", err)
	}
	// Advance 0 -> 5 succeeds; stale CAS 0 -> 6 fails.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateCredentialUsage(txCtx, "t-1", "wac_1", 0, 5, true, now.Add(2*time.Minute))
	}); err != nil {
		t.Fatalf("0->5 update failed: %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateCredentialUsage(txCtx, "t-1", "wac_1", 0, 6, true, now.Add(3*time.Minute))
	}); !errors.Is(err, webauthn.ErrConflict) {
		t.Fatalf("stale CAS err = %v, want ErrConflict", err)
	}
	// Freeze blocks usage updates.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.FreezeCredential(txCtx, "t-1", "wac_1", "clone_detected", now.Add(4*time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return st.UpdateCredentialUsage(txCtx, "t-1", "wac_1", 5, 7, true, now.Add(5*time.Minute))
	}); !errors.Is(err, webauthn.ErrConflict) {
		t.Fatalf("frozen update err = %v, want ErrConflict", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := st.UnfreezeCredential(txCtx, "t-1", "wac_1", now.Add(6*time.Minute)); err != nil {
			return err
		}
		if err := st.RenameCredential(txCtx, "t-1", "acc_1", "wac_1", "Backup Key", now.Add(6*time.Minute)); err != nil {
			return err
		}
		return st.DeleteCredential(txCtx, "t-1", "acc_1", "wac_1")
	}); err != nil {
		t.Fatalf("unfreeze/rename/delete: %v", err)
	}
	// Cross-tenant denied.
	if _, _, err := st.GetCredentialByID(aCtx, "t-other", "wac_1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant GetCredentialByID err = %v, want scope.ErrDenied", err)
	}
	if _, err := st.ListAccountCredentials(aCtx, "t-other", "acc_1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant ListAccountCredentials err = %v, want scope.ErrDenied", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(wadb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
}
