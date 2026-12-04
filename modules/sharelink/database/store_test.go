package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestSQLiteShareLinkStore(t *testing.T) {
	if _, err := shdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sh.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"sh": shdb.MigrationsFor(d.Engine)}), 4700007, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "sh", Directory: "sh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := shdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	link := sharelink.Link{
		ID: "l1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", CreatedBy: "u1",
		ResourceType: "doc", ResourceID: "d1", AllowedActions: []string{"read"},
		TokenHash: sharelink.HashToken("tok1"), AllowAnonymous: true, MaxUses: 1,
		ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.Insert(ctx, link); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetByTokenHash(ctx, link.TokenHash)
	if err != nil || !ok || got.ID != "l1" {
		t.Fatalf("GetByTokenHash: %+v %v %v", got, ok, err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); !errors.Is(err, sharelink.ErrUsageExhausted) {
		t.Fatalf("expected ErrUsageExhausted, got %v", err)
	}
	if list, err := st.ListByOwner(ctx, "t1", "tenant", "t1", "doc", "d1"); err != nil || len(list) != 1 {
		t.Fatalf("ListByOwner: %+v %v", list, err)
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "l1", now); err != nil {
		t.Fatal(err)
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "missing", now); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(shdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
	// ConsumeUse on missing, revoked, and expired links.
	if _, err := st.ConsumeUse(ctx, "missing", now); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); !errors.Is(err, sharelink.ErrRevoked) {
		t.Fatal(err)
	}
	expLink := link
	expLink.ID = "l-exp"
	expLink.TokenHash = sharelink.HashToken("tok-exp")
	past := now.Add(-time.Minute)
	expLink.ExpiresAt = &past
	_ = st.Insert(ctx, expLink)
	if _, err := st.ConsumeUse(ctx, "l-exp", now); !errors.Is(err, sharelink.ErrExpired) {
		t.Fatal(err)
	}
	if _, ok, err := st.GetByTokenHash(ctx, "no-such-hash"); err != nil || ok {
		t.Fatal(ok, err)
	}
	// Closed DB errors.
	_ = res.Pool().Close()
	if _, _, err := st.GetByTokenHash(ctx, "x"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); err == nil {
		t.Fatal("expected error")
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "l1", now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListByOwner(ctx, "t1", "tenant", "t1", "", ""); err == nil {
		t.Fatal("expected error")
	}
}
