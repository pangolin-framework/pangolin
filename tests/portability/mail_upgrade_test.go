package portability_test

import (
	"errors"
	"io/fs"
	"testing"

	maildb "github.com/pangolin-framework/pangolin/modules/mail/database"
	mtdb "github.com/pangolin-framework/pangolin/modules/mailtemplate/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func TestMailAndMailTemplateUpgradeSQLite4990001And4990002(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	mods := []migration.ModuleMigrations{
		{Module: "mail", Directory: "mail"},
		{Module: "mailtemplate", Directory: "mailtemplate"},
	}
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"mail":         maildb.MigrationsFor(d.Engine),
		"mailtemplate": mtdb.MigrationsFor(d.Engine),
	}), 4990001, 4990002)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.CheckModulesCompatibility(ctx, mods); !errors.Is(err, migration.ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible before migrations, got %v", err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("idempotent re-apply failed: %v", err)
	}
	if err := runner.CheckModulesCompatibility(ctx, mods); err != nil {
		t.Fatalf("compatibility check failed after upgrade: %v", err)
	}
	for _, tc := range []struct {
		name  string
		fsys  fs.FS
		file  string
		count int
	}{
		{"4990001", maildb.MigrationsFor(dbport.EnginePostgres), "4990001_mail.sql", 1},
		{"4990002", mtdb.MigrationsFor(dbport.EnginePostgres), "4990002_mailtemplate.sql", 1},
	} {
		raw, err := fs.ReadFile(tc.fsys, tc.file)
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		if _, _, tables, err := migration.ExtractPostgresRLS(raw); err != nil || len(tables) != tc.count {
			t.Fatalf("ExtractPostgresRLS(%s) tables=%v err=%v", tc.name, tables, err)
		}
	}
}
