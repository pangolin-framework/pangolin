package database_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAppOnlySkipsSetConfigAndStandaloneReadTx(t *testing.T) {
	rec := &blobCaptureRec{}
	db := sql.OpenDB(&blobCaptureConnector{rec: rec, execAff: 0})
	t.Cleanup(func() { _ = db.Close() })

	store, err := blobdb.NewStore(db, dbport.PostgresDialect.WithRLSMode(dbport.RLSAppOnly))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	sr, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, blobScopeProv{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ctx, err := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	_, _, _ = store.Get(ctx, "id1", "docs", "t1", "tenant", "t1")
	qs, _, opts := rec.snapshot()
	if len(opts) != 0 {
		t.Fatalf("app_only standalone read should not open BeginTx, got %d", len(opts))
	}
	for _, q := range qs {
		if strings.Contains(q, "set_config") {
			t.Fatalf("app_only blob Get must not execute set_config, saw %q", q)
		}
	}

	rec.reset()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	_ = store.RenewUploadLease(ctx, "up-1", "tok-1", now, now.Add(time.Minute))
	qs, _, opts = rec.snapshot()
	if len(opts) != 1 || opts[0].ReadOnly {
		t.Fatalf("expected 1 read-write tx for RenewUploadLease, got %+v", opts)
	}
	for _, q := range qs {
		if strings.Contains(q, "set_config") {
			t.Fatalf("app_only blob RenewUploadLease must not execute set_config, saw %q", q)
		}
	}
}
