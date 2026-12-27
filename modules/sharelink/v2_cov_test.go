package sharelink_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyFailureLimiter struct{ allow bool }

func (l spyFailureLimiter) AllowFailure(context.Context, string, string) (bool, time.Duration, error) {
	return l.allow, time.Minute, nil
}

type fakeShortStore struct {
	sharelink.Store
	links map[string]sharelink.Link
	setID string
}

func (f *fakeShortStore) SetShortCodeHash(_ context.Context, _, _, _, id, hash string) error {
	f.setID = id
	f.links[hash] = sharelink.Link{ID: id, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", ResourceType: "doc", ResourceID: "d1", AllowedActions: []string{"read"}, AllowAnonymous: true}
	return nil
}
func (f *fakeShortStore) GetByShortCodeHash(_ context.Context, hash string) (sharelink.Link, bool, error) {
	l, ok := f.links[hash]
	return l, ok, nil
}
func (f *fakeShortStore) ConsumeUse(_ context.Context, id string, _ time.Time) (sharelink.Link, error) {
	return sharelink.Link{ID: id, MaxUses: 3, UsedCount: 1}, nil
}

func TestShareLinkV2Coverage(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))

	// Short code normalize & generate bounds.
	if code, err := sharelink.GenerateShortCode(2); err != nil || len(code) < 8 {
		t.Fatalf("GenerateShortCode(2) = (%q, %v)", code, err)
	}
	if code, err := sharelink.GenerateShortCode(99); err != nil || len(code) < 24 {
		t.Fatalf("GenerateShortCode(99) = (%q, %v)", code, err)
	}
	if norm, err := sharelink.NormalizeShortCode("il0o-abcd"); err != nil || norm != "1100ABCD" {
		t.Fatalf("NormalizeShortCode = (%q, %v)", norm, err)
	}
	if _, err := sharelink.NormalizeShortCode("short"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.NormalizeShortCode("bad!char!"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.HashShortCode("x"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	// HolderName bounds & control chars.
	if name, err := sharelink.ValidateHolderName("   "); err != nil || name != "" {
		t.Fatal(err)
	}
	if _, err := sharelink.ValidateHolderName(strings.Repeat("a", 81)); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.ValidateHolderName("bad\nname"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	// HolderKey issue & verify errors.
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, sharelink.PurposeHolderKey, keyring.AlgAES256GCM)
	if _, _, err := sharelink.IssueHolderKey(ctx, nil, "t1", "s1", "Guest", time.Minute, clk.Now()); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	tok, _, err := sharelink.IssueHolderKey(ctx, kr, "t1", "s1", "Guest", time.Minute, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, tok, "t2", "s1", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, tok, "t1", "s1", clk.Now().Add(2*time.Minute)); !errors.Is(err, sharelink.ErrExpired) {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "shk:onlykid", "shk:kid:!!!", "shk:missing:AAAA"} {
		if _, err := sharelink.VerifyHolderKey(ctx, kr, bad, "t1", "s1", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
			t.Fatalf("bad token %q = %v", bad, err)
		}
	}
	// IncludeSharedSQL + Suspend + WithGrant(nil).
	if sharelink.WithGrant(nil, sharelink.Grant{}) != nil || sharelink.Suspend(nil) != nil {
		t.Fatal("nil ctx guards failed")
	}
	gCtx := sharelink.WithGrant(ctx, sharelink.Grant{LinkID: "sl1", ResourceType: "doc", ResourceID: "d1", Action: "read"})
	if clause, args, ok := sharelink.IncludeSharedSQL(gCtx, dbport.SQLiteDialect, "id", "doc", "read", 3); !ok || clause != "(id = ?)" || len(args) != 1 || args[0] != "d1" {
		t.Fatalf("IncludeSharedSQL = (%q, %v, %v)", clause, args, ok)
	}
	if _, _, ok := sharelink.IncludeSharedSQL(sharelink.Suspend(gCtx), dbport.SQLiteDialect, "id", "doc", "read", 1); ok {
		t.Fatal("suspended grant must not produce SQL predicate")
	}
	// RedeemShortCode rate-limited / missing / denied action.
	fs := &fakeShortStore{links: map[string]sharelink.Link{}}
	svc, err := sharelink.NewService(fs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", spyFailureLimiter{allow: false}); !errors.Is(err, sharelink.ErrRateLimited) {
		t.Fatalf("rate limited = %v", err)
	}
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", spyFailureLimiter{allow: true}); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("missing = %v", err)
	}
	h, _ := sharelink.HashShortCode("ABCD-EFGH")
	_ = fs.SetShortCodeHash(ctx, "t1", "tenant", "t1", "sl-1", h)
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "delete", "1.2.3.4", nil); !errors.Is(err, sharelink.ErrActionDenied) {
		t.Fatalf("action denied = %v", err)
	}
	// Happy redeem, revoked, expired, auth-required branches.
	if g, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", nil); err != nil || g.RemainingUses != 2 {
		t.Fatalf("happy RedeemShortCode = (%+v, %v)", g, err)
	}
	rev := clk.Now()
	l := fs.links[h]
	l.RevokedAt = &rev
	fs.links[h] = l
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", spyFailureLimiter{allow: true}); !errors.Is(err, sharelink.ErrRevoked) {
		t.Fatalf("revoked = %v", err)
	}
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	l.RevokedAt = nil
	l.ExpiresAt = &past
	fs.links[h] = l
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", spyFailureLimiter{allow: true}); !errors.Is(err, sharelink.ErrExpired) {
		t.Fatalf("expired = %v", err)
	}
	l.ExpiresAt = nil
	l.AllowAnonymous = false
	fs.links[h] = l
	if _, err := svc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", nil); !errors.Is(err, sharelink.ErrAuthRequired) {
		t.Fatalf("auth required = %v", err)
	}
	if _, err := svc.AssignShortCode(ctx, "sl-1"); !errors.Is(err, sharelink.ErrScopeConflict) && err == nil {
		t.Fatal("AssignShortCode without scope should fail")
	}
	// Additional v2 edge coverage: invalid holder name, empty keyring, short/tampered token, wrong shareID, ActiveGrant(nil), Suspend no-op, unsupported store, scoped AssignShortCode, auth-via-identity/scope, ConsumeUse error mapping.
	if _, _, err := sharelink.IssueHolderKey(ctx, kr, "t1", "s1", "bad\nname", time.Minute, clk.Now()); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	emptyMem, _ := keyring.NewMemoryStore()
	emptyKR, _ := keyring.NewManager(emptyMem, keyring.WithClock(clk))
	if _, _, err := sharelink.IssueHolderKey(ctx, emptyKR, "t1", "s1", "ok", time.Minute, clk.Now()); err == nil {
		t.Fatal("expected missing active key error")
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, tok, "t1", "other-share", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, tok[:len(tok)-2]+"AA", "t1", "s1", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.VerifyHolderKey(ctx, kr, "shk:"+strings.Split(tok, ":")[1]+":AAAA", "t1", "s1", clk.Now()); !errors.Is(err, sharelink.ErrHolderInvalid) {
		t.Fatal(err)
	}
	if _, ok := sharelink.ActiveGrant(nil); ok {
		t.Fatal("expected false for ActiveGrant(nil)")
	}
	if sharelink.Suspend(ctx) == nil {
		t.Fatal("expected non-nil Suspend(ctx)")
	}
	// Non-ShortCodeStore fails cleanly.
	var plainStore sharelink.Store
	plainSvc, _ := sharelink.NewService(struct{ sharelink.Store }{plainStore})
	if _, err := plainSvc.AssignShortCode(ctx, "sl-1"); err == nil {
		t.Fatal("expected unsupported error")
	}
	if _, err := plainSvc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", nil); err == nil {
		t.Fatal("expected unsupported error")
	}
	// Valid scoped AssignShortCode + AllowAnonymous=false authenticated via identity reader.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if code, err := svc.AssignShortCode(aCtx, "sl-ok"); err != nil || len(code) < 8 {
		t.Fatalf("AssignShortCode = (%q, %v)", code, err)
	}
	idSvc, _ := sharelink.NewService(fs, sharelink.WithIdentityReader(idFn))
	l.ExpiresAt = nil
	l.RevokedAt = nil
	l.AllowAnonymous = false
	fs.links[h] = l
	if _, err := idSvc.RedeemShortCode(ctx, "ABCD-EFGH", "read", "1.2.3.4", nil); err != nil {
		t.Fatalf("RedeemShortCode via identity = %v", err)
	}
	if _, err := svc.RedeemShortCode(aCtx, "ABCD-EFGH", "read", "1.2.3.4", nil); err != nil {
		t.Fatalf("RedeemShortCode via scope = %v", err)
	}
	if _, err := svc.RedeemShortCode(ctx, "x", "read", "1.2.3.4", errFailLimiter{err: errors.New("rl down")}); err == nil {
		t.Fatal("expected limiter error")
	}
}

type errFailLimiter struct{ err error }

func (l errFailLimiter) AllowFailure(context.Context, string, string) (bool, time.Duration, error) {
	return false, 0, l.err
}
