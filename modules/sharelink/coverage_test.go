package sharelink_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestShareLinkCoverageEdges(t *testing.T) {
	// Error interface methods.
	if sharelink.ErrRevoked.Code() != "SHARELINK_REVOKED" || sharelink.ErrRevoked.HTTPStatus() != http.StatusForbidden || sharelink.ErrRevoked.Error() != "SHARELINK_REVOKED" {
		t.Fatal("linkErr methods")
	}
	if err := sharelink.RegisterPermissions(nil); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sharelink.NewService(nil); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	// SecurityLogAudit nil log & long resource truncation.
	if err := (sharelink.SecurityLogAudit{}).RecordShareLinkAudit(context.Background(), sharelink.AuditEvent{}); err != nil {
		t.Fatal(err)
	}
	var abuf bytes.Buffer
	sl, _ := audit.NewSecurityLog(&abuf)
	_ = (sharelink.SecurityLogAudit{Log: sl}).RecordShareLinkAudit(context.Background(), sharelink.AuditEvent{
		Action: "sharelink.create", LinkID: "l1", ResourceType: "doc", ResourceID: strings.Repeat("a", 200), Result: "ok",
	})

	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "shcov.db"), MaxOpen: 2})
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"sh": shdb.MigrationsFor(d.Engine)}), 4700007, 5000000)
	ctx := context.Background()
	_ = r.Apply(ctx, []migration.ModuleMigrations{{Module: "sh", Directory: "sh"}})
	st, _ := shdb.NewStore(res.Pool(), d)

	svc, _ := sharelink.NewService(st, sharelink.WithIdentityReader(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "id-reader-user"}, "t1", true
	}))
	tCtx := tenantCtx(t, "t1", "alice")

	// Validation & unbound errors.
	if _, _, err := svc.Create(ctx, sharelink.CreateRequest{ResourceType: "d", ResourceID: "1", AllowedActions: []string{"r"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.Create(tCtx, sharelink.CreateRequest{}); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.Create(tCtx, sharelink.CreateRequest{ResourceType: "d", ResourceID: "1", AllowedActions: []string{" "}}); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(ctx, "", "r"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(ctx, "unknown-token", "r"); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.Revoke(ctx, "id"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.Revoke(tCtx, ""); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.List(nil, "", ""); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.List(ctx, "", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	// Redeem via IdentityReader without scope binding!
	_, tok, err := svc.Create(tCtx, sharelink.CreateRequest{
		ResourceType: "doc", ResourceID: "1", AllowedActions: []string{"read", "read"}, AllowAnonymous: false, TTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if g, err := svc.Redeem(ctx, tok, "read"); err != nil || g.ResourceID != "1" {
		t.Fatalf("redeem via IdentityReader failed: %+v %v", g, err)
	}

	// Verify Redeem audit result labels distinguish revoked / expired / exhausted / not_found / error!
	for _, tc := range []struct {
		err  error
		want string
	}{
		{sharelink.ErrUsageExhausted, "exhausted"},
		{sharelink.ErrRevoked, "revoked"},
		{sharelink.ErrExpired, "expired"},
		{sharelink.ErrNotFound, "not_found"},
		{errors.New("db transient"), "error"},
	} {
		var gotResult string
		stubS := consumeErrStore{
			link: sharelink.Link{
				ID: "l-aud", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
				ResourceType: "doc", ResourceID: "1", AllowedActions: []string{"read"},
				AllowAnonymous: true,
			},
			consumeErr: tc.err,
		}
		audSvc, _ := sharelink.NewService(stubS, sharelink.WithAudit(auditCaptureFunc(func(_ context.Context, ev sharelink.AuditEvent) error {
			gotResult = ev.Result
			return nil
		})))
		if _, err := audSvc.Redeem(ctx, "tok", "read"); !errors.Is(err, tc.err) {
			t.Fatalf("expected %v, got %v", tc.err, err)
		}
		if gotResult != tc.want {
			t.Fatalf("audit result for %v = %q, want %q", tc.err, gotResult, tc.want)
		}
	}
}

type auditCaptureFunc func(context.Context, sharelink.AuditEvent) error

func (f auditCaptureFunc) RecordShareLinkAudit(ctx context.Context, ev sharelink.AuditEvent) error {
	return f(ctx, ev)
}

type consumeErrStore struct {
	link       sharelink.Link
	consumeErr error
}

func (c consumeErrStore) Insert(context.Context, sharelink.Link) error { return nil }
func (c consumeErrStore) GetByTokenHash(context.Context, string) (sharelink.Link, bool, error) {
	return c.link, true, nil
}
func (c consumeErrStore) ConsumeUse(context.Context, string, time.Time) (sharelink.Link, error) {
	return sharelink.Link{}, c.consumeErr
}
func (c consumeErrStore) Revoke(context.Context, string, string, string, string, time.Time) error {
	return nil
}
func (c consumeErrStore) ListByOwner(context.Context, string, string, string, string, string) ([]sharelink.Link, error) {
	return nil, nil
}
