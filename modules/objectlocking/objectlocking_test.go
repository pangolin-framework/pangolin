package objectlocking_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectlocking"
	oldb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type allowAuth struct{}

func (allowAuth) Authorize(context.Context, string) error { return nil }

func TestObjectLockingAcquireVerifyDetachAndBreak(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ol.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tenant": tenancydb.MigrationsFor(dbport.EngineSQLite),
		"audit":  audit.MigrationsFor(dbport.EngineSQLite),
		"ac":     audit.ChainMigrationsFor(dbport.EngineSQLite),
		"ol":     oldb.MigrationsFor(dbport.EngineSQLite),
	}), 4960005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "audit", DependsOn: []string{"tenant"}, Directory: "audit"},
		{Module: "ac", DependsOn: []string{"audit"}, Directory: "ac"},
		{Module: "ol", DependsOn: []string{"tenant"}, Directory: "ol"},
	}); err != nil {
		t.Fatal(err)
	}
	store, err := oldb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	svc, err := objectlocking.NewService(store, objectlocking.WithClock(clk), objectlocking.WithAuditRecorder(audit.Recorder{Dialect: dbport.SQLiteDialect, Clock: clk}))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	alphaCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	target := objectlocking.Target{ObjectType: "invoice", ObjectID: "inv-1"}

	var rawTok string
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var aErr error
		_, rawTok, aErr = svc.Acquire(txCtx, target, 10*time.Minute, "editing")
		return aErr
	})
	if err != nil || rawTok == "" {
		t.Fatalf("Acquire: (%q, %v)", rawTok, err)
	}

	// Same user without token (second tab) MUST be rejected with ErrLocked!
	if err := svc.VerifyWrite(alphaCtx, target, ""); !errors.Is(err, objectlocking.ErrLocked) {
		t.Fatalf("second tab without token = %v, want ErrLocked", err)
	}
	// With ambient token succeeds.
	tokCtx := objectlocking.WithToken(alphaCtx, rawTok)
	if err := svc.VerifyWrite(tokCtx, target, ""); err != nil {
		t.Fatalf("with ambient token = %v", err)
	}
	// uow.Detach clears ambient token and bypass!
	detached := uow.Detach(objectlocking.WithSystemBypass(tokCtx, "job"))
	if _, ok := objectlocking.TokenFromContext(detached); ok {
		t.Fatal("Detach did not clear lock token")
	}
	if _, ok := objectlocking.BypassFromContext(detached); ok {
		t.Fatal("Detach did not clear bypass flag")
	}
	// System bypass works while attached.
	if err := svc.VerifyWrite(objectlocking.WithSystemBypass(alphaCtx, "auto-close"), target, ""); err != nil {
		t.Fatalf("system bypass = %v", err)
	}

	// Break removes lock and writes mandatory audit row.
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return svc.Break(txCtx, allowAuth{}, "invoice.lock.break", target, "user away")
	})
	if err != nil {
		t.Fatalf("Break: %v", err)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pangolin_audit_records WHERE action='objectlock.break'`).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("auditCount = (%d, %v), want 1", auditCount, err)
	}
	// Expiry allows new Acquire.
	err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, tok2, aErr := svc.Acquire(txCtx, target, time.Minute, "second")
		if aErr != nil {
			return aErr
		}
		if _, err := svc.Refresh(txCtx, target, tok2, 2*time.Minute); err != nil {
			return err
		}
		return svc.Release(txCtx, target, tok2)
	})
	if err != nil {
		t.Fatalf("Acquire/Refresh/Release: %v", err)
	}
}
