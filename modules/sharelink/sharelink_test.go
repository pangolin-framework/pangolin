package sharelink_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	shhttp "github.com/pangolin-framework/pangolin/modules/sharelink/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func tenantCtx(t *testing.T, tid, user string) context.Context {
	t.Helper()
	r, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tid, true
	}, stubProv{})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type allowAuth struct{}

func (allowAuth) Authorize(context.Context, string) error { return nil }

func TestShareLinkLifecycleHashOnlyAuthQuotaExpiryRevokeAndHTTP(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := sharelink.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "share.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"sharelink": shdb.MigrationsFor(dialect.Engine),
	}), 4700007, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "sharelink", Directory: "sharelink"}}); err != nil {
		t.Fatal(err)
	}
	store, err := shdb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	var auditBuf bytes.Buffer
	secLog, err := audit.NewSecurityLog(&auditBuf)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	svc, err := sharelink.NewService(store,
		sharelink.WithAudit(sharelink.SecurityLogAudit{Log: secLog}),
		sharelink.WithClock(clock.Func(func() time.Time { return now })),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctxOwner := tenantCtx(t, "t1", "alice")

	// 1. Anonymous-allowed link with max 2 uses and 1h TTL.
	link, rawTok, err := svc.Create(ctxOwner, sharelink.CreateRequest{
		ResourceType:   "invoice",
		ResourceID:     "inv-42",
		AllowedActions: []string{"read", "download"},
		AllowAnonymous: true,
		MaxUses:        2,
		TTL:            time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Verify DB never stores raw token (only SHA-256 hash) and JSON hides TokenHash.
	if link.TokenHash == rawTok || link.TokenHash != sharelink.HashToken(rawTok) {
		t.Fatal("token must be hashed with SHA-256")
	}
	encodedLink, _ := json.Marshal(link)
	if strings.Contains(string(encodedLink), link.TokenHash) || strings.Contains(string(encodedLink), rawTok) {
		t.Fatalf("JSON serialized secret token/hash: %s", encodedLink)
	}

	// Disallowed action rejected without consuming usage!
	if _, err := svc.Redeem(context.Background(), rawTok, "delete"); !errors.Is(err, sharelink.ErrActionDenied) {
		t.Fatalf("expected ErrActionDenied, got %v", err)
	}

	// 2 anonymous redemptions succeed, 3rd hits ErrUsageExhausted!
	g1, err := svc.Redeem(context.Background(), rawTok, "read")
	if err != nil || g1.ResourceID != "inv-42" || g1.RemainingUses != 1 {
		t.Fatalf("redeem 1 failed: %+v err=%v", g1, err)
	}
	g2, err := svc.Redeem(context.Background(), rawTok, "download")
	if err != nil || g2.RemainingUses != 0 {
		t.Fatalf("redeem 2 failed: %+v err=%v", g2, err)
	}
	if _, err := svc.Redeem(context.Background(), rawTok, "read"); !errors.Is(err, sharelink.ErrUsageExhausted) {
		t.Fatalf("redeem 3 expected ErrUsageExhausted, got %v", err)
	}

	// 2. Authenticated-only link rejects anonymous caller, succeeds for signed-in caller, and fails immediately on Revoke!
	authLink, authTok, err := svc.Create(ctxOwner, sharelink.CreateRequest{
		ResourceType:   "report",
		ResourceID:     "rep-9",
		AllowedActions: []string{"read"},
		AllowAnonymous: false,
		TTL:            time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(context.Background(), authTok, "read"); !errors.Is(err, sharelink.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for anonymous redeem, got %v", err)
	}
	if g, err := svc.Redeem(tenantCtx(t, "t2", "bob"), authTok, "read"); err != nil || g.ResourceID != "rep-9" || g.RemainingUses != -1 {
		t.Fatalf("expected authenticated redeem to succeed, got %+v err=%v", g, err)
	}
	// Cross-tenant revoke denied (ErrNotFound for t2).
	if err := svc.Revoke(tenantCtx(t, "t2", "bob"), authLink.ID); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("cross-tenant revoke should fail with ErrNotFound, got %v", err)
	}
	// Owner revokes -> immediate ErrRevoked!
	if err := svc.Revoke(ctxOwner, authLink.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(tenantCtx(t, "t2", "bob"), authTok, "read"); !errors.Is(err, sharelink.ErrRevoked) {
		t.Fatalf("expected ErrRevoked immediately after Revoke, got %v", err)
	}

	// 3. Expiration check.
	_, expTok, err := svc.Create(ctxOwner, sharelink.CreateRequest{
		ResourceType: "doc", ResourceID: "d-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	if _, err := svc.Redeem(context.Background(), expTok, "read"); !errors.Is(err, sharelink.ErrExpired) {
		t.Fatalf("expected ErrExpired after TTL, got %v", err)
	}

	// Verify audit trail recorded create, redeem, and revoke events.
	if !strings.Contains(auditBuf.String(), "sharelink.create") ||
		!strings.Contains(auditBuf.String(), "sharelink.redeem") ||
		!strings.Contains(auditBuf.String(), "sharelink.revoke") {
		t.Fatalf("missing expected audit events: %s", auditBuf.String())
	}

	// 4. HTTP handler create/list/redeem/revoke flow.
	h, err := shhttp.NewHandler(svc, allowAuth{})
	if err != nil {
		t.Fatal(err)
	}
	recCreate := httptest.NewRecorder()
	h.ServeHTTP(recCreate, httptest.NewRequest(http.MethodPost, "/share-links", bytes.NewBufferString(`{"resource_type":"doc","resource_id":"d-2","allowed_actions":["read"],"allow_anonymous":true,"max_uses":1,"ttl_seconds":300}`)).WithContext(ctxOwner))
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("HTTP create: %d %s", recCreate.Code, recCreate.Body.String())
	}
	var created struct {
		Link  sharelink.Link `json:"link"`
		Token string         `json:"token"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &created)

	recList := httptest.NewRecorder()
	h.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/share-links?resource_type=doc", nil).WithContext(ctxOwner))
	if recList.Code != http.StatusOK {
		t.Fatalf("HTTP list: %d", recList.Code)
	}
	recRedeem := httptest.NewRecorder()
	h.ServeHTTP(recRedeem, httptest.NewRequest(http.MethodPost, "/share-links/redeem", bytes.NewBufferString(`{"token":"`+created.Token+`","action":"read"}`)))
	if recRedeem.Code != http.StatusOK {
		t.Fatalf("HTTP anonymous redeem: %d %s", recRedeem.Code, recRedeem.Body.String())
	}
	recRevoke := httptest.NewRecorder()
	h.ServeHTTP(recRevoke, httptest.NewRequest(http.MethodDelete, "/share-links/"+created.Link.ID, nil).WithContext(ctxOwner))
	if recRevoke.Code != http.StatusNoContent {
		t.Fatalf("HTTP revoke: %d", recRevoke.Code)
	}
}
