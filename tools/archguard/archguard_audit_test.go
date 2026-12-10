package archguard_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestPGL004AndPGL005SemanticAndSoftDeleteRegressions(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	// PGL-004: aliased sql import, function value, unrelated Pool()/BeginTx(), escape hatch missing reason.
	write("modules/orders/repo.go", `package orders
import dbsql "database/sql"

type WorkerPool struct{}
func (WorkerPool) Pool() int { return 4 }

type CustomTx struct{}
func (CustomTx) BeginTx() error { return nil }

func cases(db *dbsql.DB, wp WorkerPool, ct CustomTx) {
	_, _ = dbsql.Open("sqlite", ":memory:") // MUST flag UOW_NO_RAW_DB_OPEN
	openFn := dbsql.Open                    // MUST flag UOW_NO_RAW_DB_OPEN (function value)
	_, _ = openFn("sqlite", ":memory:")
	_ = wp.Pool()                           // MUST NOT flag (unrelated type)
	_ = ct.BeginTx()                        // MUST NOT flag (unrelated type)
	//archguard:allow-raw-sql
	_, _ = db.BeginTx(nil, nil)             // MUST flag (missing reason=)
}
`)

	// PGL-005: SELECT column deleted_at without WHERE predicate, SQL comment bypass, schema-qualified table.
	write("modules/catalog/queries.go", `package catalog
type E interface{ Query(string) }

func badQueries(e E) {
	e.Query("SELECT id, deleted_at FROM books WHERE tenant_id = $1")                  // MUST flag (projection only, no WHERE predicate)
	e.Query("SELECT id FROM books /* deleted_at IS NULL */ WHERE tenant_id = $1")     // MUST flag (comment only)
	e.Query("SELECT id FROM app.books WHERE tenant_id = $1")                          // MUST flag (schema-qualified table)
	e.Query("SELECT id FROM books b WHERE b.tenant_id = $1 AND b.deleted_at IS NULL") // MUST PASS
}
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:          root,
		ModulePath:       "example.com/app",
		SoftDeleteTables: []string{"books"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}

	rules := map[string]int{}
	for _, v := range violations {
		rules[v.Rule]++
	}
	if rules["UOW_NO_RAW_DB_OPEN"] != 2 {
		t.Fatalf("PGL-004 REPRODUCED: expected 2 UOW_NO_RAW_DB_OPEN (alias + func value), got %d (%v)", rules["UOW_NO_RAW_DB_OPEN"], violations)
	}
	if rules["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("PGL-004 REPRODUCED: expected exactly 1 UOW_NO_BYPASS (db.BeginTx without reason; no false positives on WorkerPool/CustomTx), got %d (%v)", rules["UOW_NO_BYPASS"], violations)
	}
	if rules["DATAFILTER_SOFT_DELETE_ESCAPE"] != 3 {
		t.Fatalf("PGL-005 REPRODUCED: expected 3 DATAFILTER_SOFT_DELETE_ESCAPE (projection, comment, schema-qualified), got %d (%v)", rules["DATAFILTER_SOFT_DELETE_ESCAPE"], violations)
	}
}

// --- Regression tests for v0.5.1 audit fixes (AG-1..AG-5) ---

func TestArchguardV051AuditRegressions(t *testing.T) {
	write := func(t *testing.T, root, rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	t.Run("AG-1_AG-2_AG-3_AG-5_ModuleContractsExportsReachabilityAndGoModAutoDetect", func(t *testing.T) {
		root := t.TempDir()
		// AG-5: go.mod auto-detection when Config.ModulePath is empty!
		write(t, root, "go.mod", "module example.com/shop // main module\n\ngo 1.24\n")

		// AG-1: Embedded module.Base (value) with aliased import + multi-module package (metaTypes).
		write(t, root, "modules/multi/module.go", `package multi
import kmod "github.com/pangolin-framework/pangolin/kernel/module"
type Primary struct { kmod.Base }
type Secondary struct { *kmod.Base }
`)
		// AG-1: Embedded *module.Base with allow-unregistered-module directive.
		write(t, root, "modules/optbase/module.go", `package optbase
import "github.com/pangolin-framework/pangolin/kernel/module"
//archguard:allow-unregistered-module reason=optional feature module
type OptModule struct { *module.Base }
`)

		// AG-2: Subpackage wire + AddAndExport* + generic repos + token vars + mismatched pkg/dir name + unrelated .Export().
		write(t, root, "modules/orders/infrastructure/repo.go", `package infra
import "github.com/pangolin-framework/pangolin/kernel/module"
type DBStore struct{}
type GenericStore[T any] struct{}
type MultiStore[K any, V any] struct{}
func WireSelf(s module.Services) error {
	return module.AddAndExportSingleton[DBStore](s, nil) // #1 unqualified inside infrastructure/
}
`)
		write(t, root, "modules/orders/wire/wire.go", `package wire
import (
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/orders/infrastructure"
)
type OrderRepository[T any, ID any] interface{}
type ReportExporter struct{}
func (ReportExporter) Export(any) {}
func helper[T any]() any { return nil }

var pkgTok = module.Contract[infra.DBStore]()
var pkgSvc module.Services

func Bind(s module.Services, reg di.Registry) error {
	_ = module.AddAndExportSingleton[infra.GenericStore[string]](s, nil)       // #2 generic single param
	_ = module.AddAndExportTransient[*infra.MultiStore[string, int]](s, nil)   // #3 generic multi param + star
	_ = module.AddAndExportOperation[OrderRepository[string, int]](s, nil)     // #4 generic *Repository
	localTok := module.Service[*OrderRepository[string, int]]()
	aliasTok := localTok
	var varTok = localTok
	r := module.Register(s).Singleton(nil)
	_ = r.Export(pkgTok, aliasTok)                                             // #5, #6 tracked pkg & local tokens
	_ = pkgSvc.Export(varTok)                                                  // #7 pkg var recv + local var token
	_ = reg.Export(di.Interface[infra.DBStore]())                              // #8 di.Registry + di.Interface
	// Unrelated .Export(...) must NOT false-positive!
	var re ReportExporter
	re.Export(helper[OrderRepository[string, int]]())
	return nil
}
`)
		write(t, root, "modules/orders/module.go", `package orders
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func New() *Module { return &Module{} }
func (m *Module) DependsOn() []module.Ref { return nil }
`)

		// Transitive dependency: orders2 -> billing (reachable via cmd/api/main.go).
		write(t, root, "modules/billing/module.go", `package billing
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func NewBilling() *Module { return &Module{} }
`)
		write(t, root, "modules/orders2/module.go", `package orders2
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/billing"
)
type Module struct { module.Base }
func (m *Module) DependsOn() []module.Ref { return []module.Ref{module.Of[billing.Module]()} }
`)

		// Constructor variable ref + new(pkg.Module) + StartRoot param variable.
		write(t, root, "modules/ctorref/module.go", `package ctorref
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func New() *Module { return &Module{} }
`)
		write(t, root, "modules/newbuiltin/module.go", `package newbuiltin
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
`)
		write(t, root, "modules/parammod/module.go", `package parammod
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
`)

		// AG-3: Dead cycle deadA <-> deadB (neither reachable from non-module entrypoint!).
		write(t, root, "modules/deada/module.go", `package deada
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/deadb"
)
type Module struct { module.Base }
func (m *Module) DependsOn() []module.Ref { return []module.Ref{module.Of[deadb.Module]()} }
`)
		write(t, root, "modules/deadb/module.go", `package deadb
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/deada"
)
type Module struct { module.Base }
func (m *Module) DependsOn() []module.Ref { return []module.Ref{module.Of[deada.Module]()} }
`)

		// AG-3: Fake Of[...] (not kernel/module), Of[NotAModule], and StartRoot args 0/1 must NOT register deadc!
		write(t, root, "modules/deadc/module.go", `package deadc
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
type NotAModule struct{}
func FakeCtx() any { return nil }
func FakeHost() any { return nil }
`)
		write(t, root, "internal/fakeof/fake.go", `package fakeof
func Of[T any]() any { return nil }
`)

		// Non-module entrypoint wiring valid modules (plus importing orders/infrastructure to prove AG-5 auto go.mod detects MODULE_PRIVATE_IMPORT!).
		write(t, root, "cmd/api/main.go", `package main
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"example.com/shop/internal/fakeof"
	"example.com/shop/modules/ctorref"
	"example.com/shop/modules/deadc"
	"example.com/shop/modules/multi"
	"example.com/shop/modules/newbuiltin"
	"example.com/shop/modules/orders"
	_ "example.com/shop/modules/orders/infrastructure"
	"example.com/shop/modules/orders2"
	"example.com/shop/modules/parammod"
)
var globalCtor = ctorref.New
func boot(pm *parammod.Module) {
	_ = module.Of[multi.Secondary]()
	_ = module.Of[orders2.Module]()
	_ = orders.New()
	_ = new(newbuiltin.Module)
	c := globalCtor
	_ = c()
	_ = runtime.StartRoot(deadc.FakeCtx(), deadc.FakeHost(), pm)
	// Must NOT register deadc:
	_ = fakeof.Of[deadc.Module]()
	_ = module.Of[deadc.NotAModule]()
}
`)

		violations, err := archguard.Check(archguard.Config{
			RootDir:                root,
			EnforceModuleContracts: true, // ModulePath intentionally empty -> auto-read from go.mod!
		})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		counts := map[string]int{}
		unreg := map[string]bool{}
		for _, v := range violations {
			counts[v.Rule]++
			if v.Rule == "MODULE_UNREGISTERED" {
				unreg[v.File] = true
			}
		}
		if counts["MODULE_CONTRACT_MISSING"] != 0 {
			t.Fatalf("embedded module.Base should satisfy contract: %v", violations)
		}
		if counts["MODULE_PRIVATE_PORT_EXPORT"] != 8 {
			t.Fatalf("expected 8 MODULE_PRIVATE_PORT_EXPORT (subpackages + AddAndExport* + generics + token vars + mismatched pkg name; no false positive on ReportExporter), got %d (%v)", counts["MODULE_PRIVATE_PORT_EXPORT"], violations)
		}
		if counts["MODULE_PRIVATE_IMPORT"] != 1 {
			t.Fatalf("expected 1 MODULE_PRIVATE_IMPORT via auto-read go.mod, got %d (%v)", counts["MODULE_PRIVATE_IMPORT"], violations)
		}
		if len(unreg) != 3 || !unreg["modules/deada/module.go"] || !unreg["modules/deadb/module.go"] || !unreg["modules/deadc/module.go"] {
			t.Fatalf("expected MODULE_UNREGISTERED for deada, deadb, deadc only, got %v (%v)", unreg, violations)
		}
	})

	t.Run("AG-4_BridgeIsolationAllowlistAndReverseDirection", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "go.mod", "module \"example.com/bridge\"\n")

		// Allowed bridge imports:
		write(t, root, "modules/objecttags/sharelink/ok.go", `package sharelink
import _ "example.com/bridge/modules/sharelink"
`)
		write(t, root, "modules/objectversioning/blob/ok.go", `package blob
import _ "example.com/bridge/platform/blob"
`)
		// Forbidden cross-bridge imports:
		write(t, root, "modules/objecttags/sharelink/bad.go", `package sharelink
import (
	_ "example.com/bridge/modules/objectversioning"
	_ "example.com/bridge/platform/blob"
)
`)
		write(t, root, "modules/objectversioning/blob/bad.go", `package blob
import (
	_ "example.com/bridge/modules/objecttags"
	_ "example.com/bridge/modules/sharelink"
)
`)
		// Reverse direction violations on sharelink and platform/blob:
		write(t, root, "modules/sharelink/bad.go", `package sharelink
import (
	_ "example.com/bridge/modules/objecttags"
	_ "example.com/bridge/modules/objectversioning"
	_ "example.com/bridge/platform/blob"
)
`)
		write(t, root, "platform/blob/bad.go", `package blob
import (
	_ "example.com/bridge/modules/objectversioning"
	_ "example.com/bridge/modules/objecttags"
	_ "example.com/bridge/modules/sharelink"
)
`)

		violations, err := archguard.Check(archguard.Config{RootDir: root})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		bridgeCount := 0
		for _, v := range violations {
			if v.Rule == "MODULE_BRIDGE_ISOLATION" {
				bridgeCount++
				if strings.HasSuffix(v.File, "/ok.go") {
					t.Fatalf("false positive on allowed bridge file: %v", v)
				}
			}
		}
		if bridgeCount != 10 {
			t.Fatalf("expected 10 MODULE_BRIDGE_ISOLATION violations (2+2+3+3), got %d (%v)", bridgeCount, violations)
		}
	})

	t.Run("CoverageEdges_ConstructorsExprRefsExportHelpersAndLayers", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "go.mod", "module example.com/cov\n")

		// Module constructors returning *Module, any, and module.MetadataProvider.
		write(t, root, "modules/m1/module.go", `package m1
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func New() any { return &Module{} }
`)
		write(t, root, "modules/m2/module.go", `package m2
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func NewProvider() module.MetadataProvider { return &Module{} }
`)
		write(t, root, "modules/m3/module.go", `package m3
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
func New() *Module { return &Module{} }
`)
		write(t, root, "modules/m4/module.go", `package m4
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
`)
		write(t, root, "modules/m5/module.go", `package m5
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct { module.Base }
`)
		// Exercise b.Services().Export(customToken[...]) + paren expr + pkg-level var Export.
		write(t, root, "modules/m1/infrastructure/store.go", `package infrastructure
type Store struct{}
`)
		write(t, root, "modules/m1/wire.go", `package m1
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/cov/modules/m1/infrastructure"
)
func customTok[T any]() any { return nil }
type builder interface{ Services() module.Services }
var pkgSvcVar = module.Register(nil)
var _ = pkgSvcVar.Export(module.Service[*infrastructure.Store]())
func wireExtra(b builder) {
	svcs := b.Services()
	_ = (svcs).Export(customTok[*infrastructure.Store]())
	_ = b.Services().Export(customTok[(infrastructure.Store)]())
}
`)
		// Exercise var/assign exprModuleRef branches (Unary &, Paren, CompositeLit, new(), CallExpr, Ident).
		write(t, root, "cmd/app/main.go", `package main
import (
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"example.com/cov/modules/m1"
	"example.com/cov/modules/m2"
	"example.com/cov/modules/m3"
	"example.com/cov/modules/m4"
	"example.com/cov/modules/m5"
)
var (
	v1 = m1.New()
	v2 = m2.NewProvider()
	v3 = (m3.New())
	v4 = &m4.Module{}
	v5 = new(m5.Module)
	v6 *m5.Module
)
func boot() {
	local1 := &m4.Module{}
	local2 := new(m5.Module)
	local3 := m3.New()
	local4 := (local3)
	var local5 *m5.Module = local2
	var _ = local1
	_ = runtime.StartRoot(nil, nil, v1, v2, v3, v4, v5, v6, local4, local5)
}
`)
		// Layer checks: LAYER_NO_EXAMPLES_IMPORT, domain importing nats, app importing database/sql, pgxpool.New.
		write(t, root, "domain/bad.go", `package domain
import (
	_ "example.com/cov/examples/demo"
	_ "github.com/nats-io/nats.go"
)
`)
		write(t, root, "application/bad.go", `package application
import _ "database/sql"
`)
		write(t, root, "modules/m4/db.go", `package m4
import "github.com/jackc/pgx/v5/pgxpool"
var openPool = pgxpool.New
func usePool() { _, _ = openPool(nil, "") }
`)

		violations, err := archguard.Check(archguard.Config{
			RootDir:                root,
			EnforceModuleContracts: true,
		})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		counts := map[string]int{}
		for _, v := range violations {
			counts[v.Rule]++
		}
		if counts["MODULE_UNREGISTERED"] != 0 {
			t.Fatalf("expected all m1..m5 registered, got %v", violations)
		}
		if counts["MODULE_PRIVATE_PORT_EXPORT"] != 3 {
			t.Fatalf("expected 3 MODULE_PRIVATE_PORT_EXPORT, got %d (%v)", counts["MODULE_PRIVATE_PORT_EXPORT"], violations)
		}
		if counts["LAYER_NO_EXAMPLES_IMPORT"] != 1 || counts["LAYER_DOMAIN_PURITY"] != 1 || counts["LAYER_APPLICATION_BOUNDARY"] != 1 || counts["UOW_NO_RAW_DB_OPEN"] != 1 {
			t.Fatalf("unexpected layer/db counts: %+v (%v)", counts, violations)
		}
	})

	t.Run("R19_QueryRowContextAndIsNotNullSoftDeleteEscape", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "go.mod", "module example.com/sd\n\ngo 1.27\n")
		write(t, root, "repo/orders.go", `package repo
import (
	"context"
	"database/sql"
)
func missingOnQueryRowContext(ctx context.Context, db *sql.DB, id string) {
	_ = db.QueryRowContext(ctx, "SELECT id FROM orders WHERE id = $1", id)
}
func deletedOnlyWithoutEscape(ctx context.Context, db *sql.DB) {
	_, _ = db.QueryContext(ctx, "SELECT id FROM orders WHERE deleted_at IS NOT NULL")
}
func deletedOnlyWithEscape(ctx context.Context, db *sql.DB) {
	//archguard:allow-soft-delete-escape reason=admin recycle bin inspection
	_, _ = db.QueryContext(ctx, "SELECT id FROM orders WHERE deleted_at IS NOT NULL")
}
func safeQueryRowContext(ctx context.Context, db *sql.DB, id string) {
	_ = db.QueryRowContext(ctx, "SELECT id FROM orders WHERE id = $1 AND deleted_at IS NULL", id)
}
`)
		violations, err := archguard.Check(archguard.Config{
			RootDir:          root,
			SoftDeleteTables: []string{"orders"},
			SoftDeleteColumn: "deleted_at",
		})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		sdCount := 0
		for _, v := range violations {
			if v.Rule == "DATAFILTER_SOFT_DELETE_ESCAPE" {
				sdCount++
			}
		}
		if sdCount != 2 {
			t.Fatalf("R-19 expected 2 DATAFILTER_SOFT_DELETE_ESCAPE (QueryRowContext + IS NOT NULL), got %d (%v)", sdCount, violations)
		}
	})

	t.Run("R20_DirectBeginBypassOnSQLAndPgxHandles", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "go.mod", "module example.com/begin\n\ngo 1.27\n")
		write(t, root, "repo/bypass.go", `package repo
import (
	"context"
	"database/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)
type svc struct {
	db   *sql.DB
	pool *pgxpool.Pool
}
type workflow struct{}
func (workflow) Begin() {}

func badCalls(ctx context.Context, s *svc, raw *sql.DB, cfg *pgx.ConnConfig) {
	_, _ = raw.Begin()
	_, _ = s.db.Begin()
	_, _ = s.pool.Begin(ctx)
	_ = raw.Begin
	c1, _ := raw.Conn(ctx)
	_, _ = c1.BeginTx(ctx, nil)
	c2, _ := s.pool.Acquire(ctx)
	_, _ = c2.Begin(ctx)
	_, _ = pgx.Connect(ctx, "postgres://localhost/db")
	_, _ = pgx.ConnectConfig(ctx, cfg)
}

func allowedAndUnrelated(ctx context.Context, raw *sql.DB, wf workflow) {
	wf.Begin()
	//archguard:allow-raw-sql reason=explicit bootstrap smoke
	_, _ = raw.Begin()
}
`)
		violations, err := archguard.Check(archguard.Config{RootDir: root})
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		bypassCount := 0
		openCount := 0
		for _, v := range violations {
			switch v.Rule {
			case "UOW_NO_BYPASS":
				bypassCount++
			case "UOW_NO_RAW_DB_OPEN":
				openCount++
			}
		}
		if bypassCount != 6 {
			t.Fatalf("R-20 expected 6 UOW_NO_BYPASS violations (Begin/BeginTx incl. Conn/Acquire), got %d (%v)", bypassCount, violations)
		}
		if openCount != 2 {
			t.Fatalf("R-20 expected 2 UOW_NO_RAW_DB_OPEN violations (pgx.Connect/ConnectConfig), got %d (%v)", openCount, violations)
		}
	})
}
