package scaffold

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	eventpg "github.com/pangolin-framework/pangolin/events/postgres"
	"github.com/pangolin-framework/pangolin/modules/organization"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/platform/audit"
	tenantpg "github.com/pangolin-framework/pangolin/tenancy/postgres"
)

func subMigrations(f fs.FS, dir string) (fs.FS, error) {
	return fs.Sub(f, dir)
}

func (c CLI) collectProjectPostgresMigrations(p Project) (fs.FS, []migration.ModuleMigrations, error) {
	tenantFS, err := subMigrations(tenantpg.Migrations, "migrations")
	if err != nil {
		return nil, nil, err
	}
	auditFS, err := subMigrations(audit.Migrations, "migrations")
	if err != nil {
		return nil, nil, err
	}
	scopeFS, err := subMigrations(migration.ScopeMigrations, "migrations")
	if err != nil {
		return nil, nil, err
	}
	eventsFS, err := subMigrations(eventpg.Migrations, "migrations")
	if err != nil {
		return nil, nil, err
	}
	capacityFS, err := subMigrations(eventpg.CapacityMigrations, "capacity_migrations")
	if err != nil {
		return nil, nil, err
	}
	idemFS, err := subMigrations(idempotency.Migrations, "migrations")
	if err != nil {
		return nil, nil, err
	}

	sources := map[string]fs.FS{
		"tenant":      tenantFS,
		"audit":       auditFS,
		"scope":       scopeFS,
		"events":      eventsFS,
		"capacity":    capacityFS,
		"idempotency": idemFS,
	}
	modules := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "audit", Directory: "audit"},
		{Module: "scope", Directory: "scope"},
		{Module: "events", Directory: "events"},
		{Module: "capacity", Directory: "capacity", DependsOn: []string{"events"}},
		{Module: "idempotency", Directory: "idempotency"},
	}

	if p.Profile == "organization-enabled" {
		sources["organization"] = organization.Migrations()
		modules = append(modules, migration.ModuleMigrations{
			Module:    "organization",
			Directory: "organization",
			DependsOn: []string{"scope", "tenant"},
		})
	}

	// Include starter app migrations (internal/app/migrations) when present.
	appMigDir := filepath.Join(c.Dir, "internal", "app", "migrations")
	hasBookstore := false
	if entries, err := os.ReadDir(appMigDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".sql" {
				hasBookstore = true
				break
			}
		}
	}
	if hasBookstore {
		sources["bookstore"] = os.DirFS(appMigDir)
		modules = append(modules, migration.ModuleMigrations{
			Module:    "bookstore",
			Directory: "bookstore",
			DependsOn: []string{"scope", "events", "idempotency"},
		})
	}

	// Include project user module migrations (modules/<name>/migrations).
	userNames := make([]string, 0, len(p.Modules))
	hasUserMig := map[string]bool{}
	for name := range p.Modules {
		migDir := filepath.Join(c.Dir, "modules", name, "migrations")
		if entries, err := os.ReadDir(migDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && filepath.Ext(e.Name()) == ".sql" {
					hasUserMig[name] = true
					userNames = append(userNames, name)
					break
				}
			}
		}
	}
	if len(userNames) > 0 {
		sort.Strings(userNames)
		sources["user"] = os.DirFS(filepath.Join(c.Dir, "modules"))
		for _, name := range userNames {
			deps := []string{}
			if hasBookstore {
				deps = append(deps, "bookstore")
			} else {
				deps = append(deps, "scope", "events", "idempotency")
			}
			for _, dep := range p.Modules[name] {
				if hasUserMig[dep] {
					deps = append(deps, "user-"+dep)
				}
			}
			modules = append(modules, migration.ModuleMigrations{
				Module:    "user-" + name,
				Directory: "user/" + name + "/migrations",
				DependsOn: deps,
			})
		}
	}

	return migration.JoinFS(sources), modules, nil
}

var reconcilePostgresRLSFunc = func(ctx context.Context, db *sql.DB, source fs.FS, modules []migration.ModuleMigrations, mode dbport.RLSMode) (migration.ReconcileResult, error) {
	return migration.ReconcilePostgresRLS(ctx, db, source, modules, mode)
}

func (c CLI) reconcileRLS(ctx context.Context, args []string) error {
	var modeRaw, dsn string
	f, err := c.flags("migrate reconcile-rls", args, func(f *flag.FlagSet) {
		f.StringVar(&modeRaw, "mode", "", "target PostgreSQL RLS posture: enforced or app_only")
		f.StringVar(&dsn, "dsn", "", "PostgreSQL migration DSN (defaults to PANGOLIN_MIGRATION_DSN)")
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	mode, err := dbport.ParseRLSMode(modeRaw)
	if err != nil {
		return commandError{"invalid --mode; expected enforced or app_only", err}
	}
	p, err := c.project()
	if err != nil {
		return err
	}
	if dsn == "" {
		dsn = os.Getenv("PANGOLIN_MIGRATION_DSN")
	}
	if dsn == "" {
		return errors.New("PANGOLIN_MIGRATION_DSN or --dsn required")
	}
	driverName, _, _ := scaffoldSQLSpec(dsn)
	if driverName != "pgx" {
		return fmt.Errorf("migrate reconcile-rls only supports PostgreSQL (detected driver %q)", driverName)
	}
	source, modules, err := c.collectProjectPostgresMigrations(p)
	if err != nil {
		return err
	}
	db, err := openScaffoldSQL(dsn)
	if err != nil {
		return commandError{"invalid migration connection", err}
	}
	defer db.Close()
	if db.Stats().MaxOpenConnections == 1 {
		db.SetMaxOpenConns(2)
	}
	res, err := reconcilePostgresRLSFunc(ctx, db, source, modules, mode)
	if err != nil {
		return commandError{"reconcile-rls failed", err}
	}
	fmt.Fprintf(c.Out, "reconciled PostgreSQL RLS mode=%s versions=%d tables=%d\n", res.Mode, res.ReconciledVersions, res.TablesProcessed)
	return nil
}
