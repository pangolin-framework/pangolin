package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestSQLiteIdentityListAccountsPage(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "idpage.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(d.Engine),
	}), 4400001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}
	store, err := iddb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		id    string
		state modid.AccountState
		at    time.Time
		tid   string
	}{
		{"a1", modid.StateActive, base, "t1"},
		{"a2", modid.StateActive, base, "t1"},
		{"a3", modid.StatePending, base.Add(time.Minute), "t1"},
		{"a4", modid.StateActive, base.Add(2 * time.Minute), "t1"},
		{"a_other", modid.StateActive, base, "t2"},
	} {
		if err := store.CreateAccount(ctx, modid.Account{
			ID: tc.id, TenantID: tc.tid, Username: tc.id, Email: tc.id + "@example.com",
			State: tc.state, Revision: 1, CreatedAt: tc.at, UpdatedAt: tc.at,
		}, tc.tid); err != nil {
			t.Fatal(err)
		}
	}

	// Invalid queries fail closed.
	for _, q := range []modid.AccountPageQuery{
		{TenantID: "", Limit: 1},
		{TenantID: "t1", Limit: 0},
		{TenantID: "t1", Limit: 1, Offset: -1},
	} {
		if _, _, err := store.ListAccountsPage(ctx, q); !errors.Is(err, modid.ErrInvalid) {
			t.Fatalf("invalid query %+v: got %v", q, err)
		}
	}

	// Keyset cursor with timestamp tie-breaking.
	p1, total, err := store.ListAccountsPage(ctx, modid.AccountPageQuery{TenantID: "t1", State: modid.StateActive, Limit: 2})
	if err != nil || total != 3 || len(p1) != 2 || p1[0].ID != "a1" || p1[1].ID != "a2" {
		t.Fatalf("p1: %+v total=%d err=%v", p1, total, err)
	}
	p2, total, err := store.ListAccountsPage(ctx, modid.AccountPageQuery{
		TenantID: "t1", State: modid.StateActive, Limit: 2,
		After: &modid.AccountCursor{CreatedAt: p1[1].CreatedAt, ID: p1[1].ID},
	})
	if err != nil || total != 3 || len(p2) != 1 || p2[0].ID != "a4" {
		t.Fatalf("p2: %+v total=%d err=%v", p2, total, err)
	}

	// Offset without state filter includes pending.
	pOff, total, err := store.ListAccountsPage(ctx, modid.AccountPageQuery{TenantID: "t1", Limit: 2, Offset: 2})
	if err != nil || total != 4 || len(pOff) != 2 || pOff[0].ID != "a3" || pOff[1].ID != "a4" {
		t.Fatalf("pOff: %+v total=%d err=%v", pOff, total, err)
	}
}
