package tenantmanagement_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestTenantManagementRenameSuspendRotateAndCache(t *testing.T) {
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(tm.ErrHostOnly, &coded) || coded.Code() != "HOST_ONLY" || coded.HTTPStatus() != http.StatusForbidden || tm.ErrHostOnly.Error() == "" {
		t.Fatal("ErrHostOnly contract mismatch")
	}
	if _, err := tm.NewService(nil, nil); !errors.Is(err, tm.ErrInvalid) {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm_cov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"tm": tmdb.MigrationsFor(dbport.EngineSQLite)}), 4960011, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := tmdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM)
	pub := &pubSpy{}

	isHost := true
	svc, err := tm.NewService(st, func(context.Context) bool { return isHost },
		tm.WithClock(clk),
		tm.WithKeyRing(kr),
		tm.WithProvisionPublisher(pub),
		tm.WithCacheTTLs(2*time.Minute, 10*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	hCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})

	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, cErr := svc.Create(uCtx, "11111111-1111-4111-8111-111111111111", "Beta", "postgres://db/1", domain.ExtraProperties{})
		return cErr
	}); err != nil {
		t.Fatal(err)
	}
	// UUID lookup hits positive cache.
	if got, found, err := svc.FindByIDOrName(ctx, "11111111-1111-4111-8111-111111111111"); err != nil || !found || got.Name != "Beta" {
		t.Fatalf("UUID FindByIDOrName = (%+v, %v, %v)", got, found, err)
	}
	// Missing lookup populates negative cache; advance clock expires it.
	if _, found, err := svc.FindByIDOrName(ctx, "ghost"); err != nil || found {
		t.Fatal("expected miss")
	}
	if _, err := svc.CheckActive(ctx, "ghost"); !errors.Is(err, tm.ErrNotFound) {
		t.Fatalf("CheckActive ghost = %v", err)
	}
	clk.Advance(15 * time.Second)
	// Rename invalidates old/new caches.
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return svc.Rename(uCtx, "11111111-1111-4111-8111-111111111111", "Beta-Renamed", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.CheckActive(ctx, "beta-renamed"); err != nil || got.Name != "Beta-Renamed" {
		t.Fatalf("CheckActive after rename = (%+v, %v)", got, err)
	}
	// RotateDSN bumps version and emits secret-free event.
	var dsnVer int64
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		var rErr error
		dsnVer, rErr = svc.RotateDSN(uCtx, "11111111-1111-4111-8111-111111111111", "postgres://db/2", 2)
		return rErr
	}); err != nil || dsnVer != 2 {
		t.Fatalf("RotateDSN = (%d, %v)", dsnVer, err)
	}
	// Suspend immediately blocks CheckActive.
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return svc.Suspend(uCtx, "11111111-1111-4111-8111-111111111111", 3)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckActive(ctx, "beta-renamed"); !errors.Is(err, tm.ErrHostOnly) {
		t.Fatalf("suspended CheckActive = %v", err)
	}
	// Non-host rejected on Rename/RotateDSN/Suspend.
	if !svc.IsHost(hCtx) {
		t.Fatal("expected IsHost true")
	}
	isHost = false
	if svc.IsHost(hCtx) {
		t.Fatal("expected IsHost false")
	}
	if err := svc.Rename(hCtx, "x", "y", 1); !errors.Is(err, tm.ErrHostOnly) {
		t.Fatal(err)
	}
	if _, err := svc.RotateDSN(hCtx, "x", "dsn", 1); !errors.Is(err, tm.ErrHostOnly) {
		t.Fatal(err)
	}
	if err := svc.Suspend(hCtx, "x", 1); !errors.Is(err, tm.ErrHostOnly) {
		t.Fatal(err)
	}
	if _, _, err := svc.FindByIDOrName(ctx, ""); !errors.Is(err, tm.ErrInvalid) {
		t.Fatal(err)
	}
	// Extra error branches: missing tenant on Rename/Suspend, Create without KeyRing DSN.
	isHost = true
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := svc.Rename(uCtx, "missing", "NewName", 1); !errors.Is(err, tm.ErrNotFound) {
			t.Fatalf("Rename missing = %v", err)
		}
		if err := svc.Suspend(uCtx, "missing", 1); !errors.Is(err, tm.ErrNotFound) {
			t.Fatalf("Suspend missing = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	noRingSvc, _ := tm.NewService(st, func(context.Context) bool { return true }, tm.WithClock(clk))
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, cErr := noRingSvc.Create(uCtx, "t-noring", "NoRing", "postgres://secret", domain.ExtraProperties{})
		return cErr
	}); !errors.Is(err, tm.ErrInvalid) {
		t.Fatalf("DSN without keyring = %v", err)
	}
	if _, err := noRingSvc.CheckActive(ctx, ""); !errors.Is(err, tm.ErrInvalid) {
		t.Fatal(err)
	}
	// Additional error & validation coverage.
	for _, bad := range []string{"", "bad\nname", "bad\x00name", string(make([]byte, tm.MaxNameLength+1)), "11111111-1111-4111-8111-111111111111"} {
		if _, err := tm.NormalizeName(bad); !errors.Is(err, tm.ErrInvalid) {
			t.Fatalf("NormalizeName(%q) = %v", bad, err)
		}
	}
	if _, err := svc.Create(hCtx, "t-ou", "OutsideUOW", "", domain.ExtraProperties{}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := svc.Rename(hCtx, "t-ou", "New", 1); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := svc.Suspend(hCtx, "t-ou", 1); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := svc.SoftDelete(hCtx, "t-ou", 1); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := svc.RotateDSN(hCtx, "t-ou", "dsn", 1); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := svc.Create(uCtx, "", "Valid", "", domain.ExtraProperties{}); !errors.Is(err, tm.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.Rename(uCtx, "x", "11111111-1111-4111-8111-111111111111", 1); !errors.Is(err, tm.ErrInvalid) {
			t.Fatal(err)
		}
		if err := svc.SoftDelete(uCtx, "11111111-1111-4111-8111-111111111111", 4); err != nil {
			return err
		}
		if err := svc.Rename(uCtx, "11111111-1111-4111-8111-111111111111", "CannotRenameDeleted", 5); !errors.Is(err, tm.ErrConflict) {
			t.Fatalf("Rename deleted = %v", err)
		}
		if _, err := noRingSvc.RotateDSN(uCtx, "x", "postgres://secret", 1); !errors.Is(err, tm.ErrInvalid) {
			t.Fatalf("RotateDSN no ring = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Empty keyring (no active key) & publisher/store errors.
	emptyMem, _ := keyring.NewMemoryStore()
	emptyKR, _ := keyring.NewManager(emptyMem, keyring.WithClock(clk))
	failPub := &errPubSpy{err: errors.New("pub down")}
	errTM, _ := tm.NewService(st, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithKeyRing(emptyKR), tm.WithProvisionPublisher(failPub))
	_ = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := errTM.Create(uCtx, "t-ek", "EmptyKey", "postgres://dsn", domain.ExtraProperties{}); err == nil {
			t.Fatal("expected missing active key error")
		}
		if _, err := errTM.Create(uCtx, "t-ep", "EmptyPub", "", domain.ExtraProperties{}); err == nil {
			t.Fatal("expected publisher error")
		}
		return nil
	})
	failSt := &errTMStore{err: errors.New("db down")}
	failTMSvc, _ := tm.NewService(failSt, func(context.Context) bool { return true }, tm.WithClock(clk))
	if _, _, err := failTMSvc.FindByIDOrName(ctx, "lookup-err"); err == nil {
		t.Fatal("expected FindByIDOrName store error")
	}
	_ = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := failTMSvc.RotateDSN(uCtx, "id", "", 1); err == nil {
			t.Fatal("expected UpdateDSN store error")
		}
		return nil
	})
}

type errPubSpy struct{ err error }

func (p *errPubSpy) PublishProvisionEvent(context.Context, string, string, int64) error { return p.err }

type errTMStore struct {
	tm.Store
	err error
}

func (s *errTMStore) GetByID(context.Context, string) (tm.Tenant, bool, error) {
	return tm.Tenant{}, false, s.err
}
func (s *errTMStore) UpdateDSN(context.Context, string, string, int64, time.Time) (int64, error) {
	return 0, s.err
}
