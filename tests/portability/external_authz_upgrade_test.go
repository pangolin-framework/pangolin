package portability_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	ecdb "github.com/pangolin-framework/pangolin/modules/externalcred/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
)

func TestExternalAuthzUpgradeSQLite4980001And4980002(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	// Apply pre-4980001 policy migrations first.
	polFull := policydb.MigrationsFor(d.Engine)
	polOld := fstest.MapFS{}
	entries, err := fs.ReadDir(polFull, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "4980001_") {
			continue
		}
		data, rerr := fs.ReadFile(polFull, ent.Name())
		if rerr != nil {
			t.Fatal(rerr)
		}
		polOld[ent.Name()] = &fstest.MapFile{Data: data}
	}
	oldRunner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"permissions": polOld}), 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := oldRunner.Apply(ctx, []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
		t.Fatal(err)
	}

	// Forward upgrade to 4980001 + 4980002.
	mods := []migration.ModuleMigrations{
		{Module: "permissions", Directory: "permissions"},
		{Module: "externalcred", Directory: "externalcred"},
	}
	curRunner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"permissions":  polFull,
		"externalcred": ecdb.MigrationsFor(d.Engine),
	}), 4980002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := curRunner.CheckModulesCompatibility(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible before applying 4980001/4980002, got %v", err)
	}
	if err := curRunner.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	if err := curRunner.Apply(ctx, mods); err != nil {
		t.Fatalf("idempotent re-apply failed: %v", err)
	}
	if err := curRunner.CheckModulesCompatibility(ctx, mods); err != nil {
		t.Fatalf("compatibility check failed after upgrade: %v", err)
	}
	// Verify Postgres RLS filter compatibility for both additive migrations.
	for _, tc := range []struct {
		name string
		fsys fs.FS
		file string
	}{
		{"4980001", policydb.MigrationsFor(dbport.EnginePostgres), "4980001_policy_role_templates.sql"},
		{"4980002", ecdb.MigrationsFor(dbport.EnginePostgres), "4980002_externalcred.sql"},
	} {
		raw, err := fs.ReadFile(tc.fsys, tc.file)
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		if _, _, tables, err := migration.ExtractPostgresRLS(raw); err != nil || len(tables) != 2 {
			t.Fatalf("ExtractPostgresRLS(%s) tables=%v err=%v", tc.name, tables, err)
		}
	}
}
