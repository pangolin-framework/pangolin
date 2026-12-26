package sharelink_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	shorg "github.com/pangolin-framework/pangolin/modules/sharelink/organization"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubFailureLimiter struct {
	remaining int
	calls     int
}

func (l *stubFailureLimiter) AllowFailure(context.Context, string, string) (bool, time.Duration, error) {
	l.calls++
	if l.remaining <= 0 {
		return false, 30 * time.Second, nil
	}
	l.remaining--
	return true, 0, nil
}

func TestShareLinkV2ShortCodeHolderKeySuspendAndOrgBridge(t *testing.T) {
	ctx := context.Background()
	norm, err := sharelink.NormalizeShortCode("abio-l234")
	if err != nil || norm != "AB101234" {
		t.Fatalf("NormalizeShortCode = (%q, %v), want AB101234", norm, err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "shv2.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"sl": shdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960006, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "sl", Directory: "sl"}}); err != nil {
		t.Fatal(err)
	}
	store, err := shdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	svc, err := sharelink.NewService(store, sharelink.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ownerCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

	link, _, err := svc.Create(ownerCtx, sharelink.CreateRequest{
		ResourceType:   "doc",
		ResourceID:     "d1",
		AllowedActions: []string{"read"},
		AllowAnonymous: true,
		TTL:            time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	code, err := svc.AssignShortCode(ownerCtx, link.ID)
	if err != nil {
		t.Fatal(err)
	}
	limiter := &stubFailureLimiter{remaining: 1}
	// Successful redemption does NOT burn failure limiter.
	grant, err := svc.RedeemShortCode(ctx, code, "read", "1.2.3.4", limiter)
	if err != nil || grant.ResourceID != "d1" || limiter.calls != 0 {
		t.Fatalf("RedeemShortCode = (%+v, %v, calls=%d)", grant, err, limiter.calls)
	}
	// Invalid codes burn limiter until rate limited.
	if _, err := svc.RedeemShortCode(ctx, "ZZZZ-ZZZZ", "read", "1.2.3.4", limiter); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("bad code = %v, want ErrNotFound", err)
	}
	if _, err := svc.RedeemShortCode(ctx, "ZZZZ-ZZZZ", "read", "1.2.3.4", limiter); !errors.Is(err, sharelink.ErrRateLimited) {
		t.Fatalf("second bad code = %v, want ErrRateLimited", err)
	}

	// HolderKey stateless encryption + expiry.
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, sharelink.PurposeHolderKey, keyring.AlgAES256GCM)
	hk, claims, err := sharelink.IssueHolderKey(ctx, kr, "t-alpha", link.ID, "Guest Alice", 5*time.Minute, clk.Now())
	if err != nil || claims.Name != "Guest Alice" {
		t.Fatalf("IssueHolderKey = (%+v, %v)", claims, err)
	}
	verified, err := sharelink.VerifyHolderKey(ctx, kr, hk, "t-alpha", link.ID, clk.Now())
	if err != nil || verified.HolderUID != claims.HolderUID {
		t.Fatalf("VerifyHolderKey = (%+v, %v)", verified, err)
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, hk, "t-alpha", "other-link", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
		t.Fatalf("wrong shareID = %v, want ErrHolderInvalid", err)
	}

	// Suspend blocks re-delegation.
	withShare := sharelink.WithGrant(ctx, grant)
	if _, ok := sharelink.ActiveGrant(withShare); !ok {
		t.Fatal("expected active grant")
	}
	if _, ok := sharelink.ActiveGrant(sharelink.Suspend(withShare)); ok {
		t.Fatal("expected grant suspended")
	}

	// Org bridge rejects conflicting multi-org grants.
	orgA := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-a"}
	orgB := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-b"}
	if _, err := shorg.ResolveDelegatedScope(ctx, []sharelink.Grant{{LinkID: "1", Owner: orgA}, {LinkID: "2", Owner: orgB}}); !errors.Is(err, sharelink.ErrScopeConflict) {
		t.Fatalf("conflicting org grants = %v, want ErrScopeConflict", err)
	}
}
