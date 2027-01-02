// Package main demonstrates app.StartupChecks rejecting an unmigrated database
// before any module Start hook runs, then succeeding after migration.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

var booksMigrationFS = fstest.MapFS{
	"books/5000001_books.sql": &fstest.MapFile{
		Data: []byte(`-- +goose Up
CREATE TABLE books (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  id TEXT NOT NULL,
  title TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);
-- +goose Down
SELECT 1;
`),
	},
}

type storageModule struct {
	dbPath string
}

func (m *storageModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "storage", Version: "0.1.0"}
}

func (m *storageModule) Configure(b module.RootBuilder) error {
	path := m.dbPath
	return module.Register(b.Services()).
		Singleton(func() (*sqlite.Resource, func(context.Context) error, error) {
			res, err := sqlite.Open(sqlite.Config{Path: path, MaxOpen: 2})
			if err != nil {
				return nil, nil, err
			}
			return res, func(context.Context) error { return res.Pool().Close() }, nil
		}).
		Export(module.Service[*sqlite.Resource]()).
		Err()
}

type apiModule struct {
	started bool
}

func (m *apiModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "api", Version: "0.1.0"}
}

func (m *apiModule) DependsOn() []module.Ref {
	return []module.Ref{module.Of[storageModule]()}
}

func (m *apiModule) Start(context.Context, module.Runtime) error {
	m.started = true
	return nil
}

func checkSchema(ctx context.Context, rt module.Runtime) error {
	db, err := module.Resolve[*sqlite.Resource](ctx, rt.Services())
	if err != nil {
		return err
	}
	runner, err := migration.New(db.Pool(), database.SQLiteDialect, booksMigrationFS, 5000001, 5000001)
	if err != nil {
		return err
	}
	return runner.CheckCompatibility(ctx)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	tmpDir, err := os.MkdirTemp("", "pangolin-startup-checks-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	dbPath := filepath.Join(tmpDir, "demo.db")

	// Run 1: Unmigrated database must fail StartupChecks before apiModule.Start runs.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	api1 := &apiModule{}
	storage1 := &storageModule{dbPath: dbPath}
	err1 := app.Run(ctx1, api1, app.Roots(storage1), app.StartupChecks(checkSchema), app.OnReady(cancel1))
	incompatibleRejected := errors.Is(err1, migration.ErrIncompatible)

	// Apply the schema migration before starting Run 2.
	db, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: 2})
	if err != nil {
		return err
	}
	runner, err := migration.New(db.Pool(), database.SQLiteDialect, booksMigrationFS, 5000001, 5000001)
	if err != nil {
		_ = db.Pool().Close()
		return err
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "books", Directory: "books"}}); err != nil {
		_ = db.Pool().Close()
		return err
	}
	if err := db.Pool().Close(); err != nil {
		return err
	}

	// Run 2: Migrated database passes StartupChecks, runs apiModule.Start, and enters Ready.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	api2 := &apiModule{}
	storage2 := &storageModule{dbPath: dbPath}
	err2 := app.Run(ctx2, api2, app.Roots(storage2), app.StartupChecks(checkSchema), app.OnReady(cancel2))
	if err2 != nil {
		return err2
	}

	fmt.Printf("incompatible_rejected=%v started_before_migration=%v\n", incompatibleRejected, api1.started)
	fmt.Printf("compatible_started=%v started_after_migration=%v\n", err2 == nil, api2.started)
	return nil
}
