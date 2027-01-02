package archguard_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchguardDetectsViolationsAndHonorsEscapeHatches(t *testing.T) {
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

	write("domain/book.go", `package domain
import (
	_ "database/sql"
	_ "net/http"
	_ "example.com/app/persistence/postgres"
)
type Book struct{}
`)
	write("application/service.go", `package application
import (
	_ "net/http"
	_ "example.com/app/persistence/mysql"
	_ "github.com/jackc/pgx/v5"
)
type Service struct{}
`)
	write("modules/catalog/repo.go", `package catalog
import "database/sql"
type E interface{ Query(string) }
func bad(e E, db *sql.DB) {
	_, _ = sql.Open("sqlite", ":memory:")
	_, _ = db.BeginTx(nil, nil)
	e.Query("SELECT id FROM books WHERE tenant_id = $1")
}
func allowed(e E) {
	//archguard:allow-soft-delete-escape reason=admin audit report
	e.Query("SELECT id FROM books WHERE tenant_id = $1")
}
`)

	write("modules/catalog/seed.go", `package catalog
type E interface{ Exec(string) }
func badSeed(e E) {
	e.Exec("INSERT INTO categories(code) VALUES ($1) ON CONFLICT DO NOTHING")
}
`)
	write("modules/objecttags/bad.go", `package objecttags
import _ "example.com/app/modules/sharelink"
`)
	write("modules/objecttags/sharelink/ok.go", `package sharelink
import _ "example.com/app/modules/sharelink"
`)
	write("modules/objectversioning/bad.go", `package objectversioning
import _ "example.com/app/platform/blob"
`)
	write("modules/objectversioning/blob/ok.go", `package blob
import _ "example.com/app/platform/blob"
`)
	violations, err := archguard.Check(archguard.Config{
		RootDir:          root,
		ModulePath:       "example.com/app",
		SoftDeleteTables: []string{"books"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}

	gotRules := map[string]int{}
	for _, v := range violations {
		gotRules[v.Rule]++
		if v.String() == "" || v.Remediation == "" {
			t.Fatalf("violation missing string/remediation: %s", v.String())
		}
	}
	if gotRules["LAYER_DOMAIN_PURITY"] != 3 {
		t.Fatalf("expected 3 LAYER_DOMAIN_PURITY, got %+v", gotRules)
	}
	if gotRules["LAYER_APPLICATION_BOUNDARY"] != 2 {
		t.Fatalf("expected 2 LAYER_APPLICATION_BOUNDARY, got %+v", gotRules)
	}
	if gotRules["UOW_NO_RAW_DB_OPEN"] != 1 {
		t.Fatalf("expected 1 UOW_NO_RAW_DB_OPEN, got %+v", gotRules)
	}
	if gotRules["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("expected 1 UOW_NO_BYPASS, got %+v", gotRules)
	}
	if gotRules["DATAFILTER_SOFT_DELETE_ESCAPE"] != 1 {
		t.Fatalf("expected 1 DATAFILTER_SOFT_DELETE_ESCAPE (escape hatch should suppress second), got %+v", gotRules)
	}
	if gotRules["SEED_NO_DIALECT_SQL"] != 1 {
		t.Fatalf("expected 1 SEED_NO_DIALECT_SQL, got %+v", gotRules)
	}
	if gotRules["MODULE_BRIDGE_ISOLATION"] != 2 {
		t.Fatalf("expected 2 MODULE_BRIDGE_ISOLATION, got %+v", gotRules)
	}
}

func TestArchguardEnforcesAIModuleIsolation(t *testing.T) {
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
	write("modules/ai/bad_sdk.go", `package ai
import _ "github.com/openai/openai-go/v4"
`)
	write("modules/ai/bad_tools.go", `package ai
import _ "example.com/app/modules/aitools"
`)
	write("modules/aitools/bad_http.go", `package aitools
import _ "example.com/app/transport/http"
`)
	write("modules/aitools/toolhttp/ok_http.go", `package toolhttp
import _ "example.com/app/transport/http"
`)
	write("modules/aiagent/bad_mcp.go", `package aiagent
import _ "github.com/modelcontextprotocol/go-sdk/mcp"
`)
	write("modules/aiagent/http/ok_http.go", `package http
import _ "example.com/app/transport/http"
`)
	write("transport/http/bad_ai.go", `package http
import _ "example.com/app/modules/aitools"
`)
	violations, err := archguard.Check(archguard.Config{
		RootDir:    root,
		ModulePath: "example.com/app",
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	count := 0
	for _, v := range violations {
		if v.Rule == "AI_MODULE_ISOLATION" {
			count++
		}
	}
	if count != 5 {
		t.Fatalf("expected 5 AI_MODULE_ISOLATION violations, got %d: %+v", count, violations)
	}
}

func TestArchguardEnforcesPagingAndPersistenceBoundaries(t *testing.T) {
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
	write("application/paging/ok.go", `package paging
import (
	"crypto/sha256"
	"encoding/json"
)
var _ = sha256.Size
var _ = json.Marshal
`)
	write("application/paging/bad.go", `package paging
import (
	_ "database/sql"
	_ "database/sql/driver"
	_ "net/http"
	_ "example.com/app/kernel/clock"
	_ "github.com/example/dep"
)
`)
	write("persistence/database/bad.go", `package database
import (
	_ "example.com/app/application"
	_ "example.com/app/application/paging"
)
`)
	write("persistence/database/ok.go", `package database
import _ "strings"
`)
	violations, err := archguard.Check(archguard.Config{
		RootDir:    root,
		ModulePath: "example.com/app",
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	counts := map[string]int{}
	for _, v := range violations {
		counts[v.Rule]++
	}
	if counts["PAGING_CONTRACT_PURITY"] != 5 {
		t.Fatalf("expected 5 PAGING_CONTRACT_PURITY, got %+v (%+v)", counts, violations)
	}
	if counts["PERSISTENCE_NO_APPLICATION_IMPORT"] != 2 {
		t.Fatalf("expected 2 PERSISTENCE_NO_APPLICATION_IMPORT, got %+v (%+v)", counts, violations)
	}
}

func TestFrameworkRepositorySelfCheck(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	violations, err := archguard.Check(archguard.Config{
		RootDir:                    repoRoot,
		ModulePath:                 "github.com/pangolin-framework/pangolin",
		SkipDirs:                   []string{"docs"},
		EnforceClockDiscipline:     true,
		EnforceTestClockDiscipline: true,
		AllowWallClockDirs: []string{
			"examples/bookstore/infrastructure",
			"tests/usecases/internal/ucharness",
		},
		AllowRawSQLDirs: append(archguard.DefaultAllowRawSQLDirs(),
			"examples",
			"events/postgres",
			"modules/organization",
			"modules/realtime",
			"platform/jobs",
			"platform/settings",
			"platform/audit",
			"tests/usecases/internal/ucharness",
		),
	})
	if err != nil {
		t.Fatalf("self-check failed: %v", err)
	}
	if len(violations) > 0 {
		var lines []string
		for _, v := range violations {
			lines = append(lines, v.String())
		}
		t.Fatalf("framework archguard self-check found violations:\n%s", strings.Join(lines, "\n"))
	}

	// Dynamically discover and self-check EVERY nested Go sub-module (no hardcoded list).
	submods, err := archguard.DiscoverNestedGoModules(repoRoot, "examples")
	if err != nil {
		t.Fatalf("DiscoverNestedGoModules: %v", err)
	}
	if len(submods) == 0 {
		t.Fatal("expected at least one nested framework Go sub-module")
	}
	for _, rel := range submods {
		subRoot := filepath.Join(repoRoot, filepath.FromSlash(rel))
		subViolations, err := archguard.Check(archguard.Config{
			RootDir:                    subRoot,
			EnforceClockDiscipline:     true,
			EnforceTestClockDiscipline: true,
			AllowRawSQLDirs:            []string{"."},
		})
		if err != nil {
			t.Fatalf("sub-module archguard %s failed: %v", rel, err)
		}
		if len(subViolations) > 0 {
			var lines []string
			for _, v := range subViolations {
				lines = append(lines, v.String())
			}
			t.Fatalf("sub-module %s archguard self-check found violations:\n%s", rel, strings.Join(lines, "\n"))
		}
	}
}

func TestArchguardSQLCommentsPermissionsI18nAndEdges(t *testing.T) {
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

	write("modules/demo/handler.go", `package demo
import (
	"context"
	"database/sql"
	"example.com/app/security/policy"
)

const (
	permConst = "demo.undef.const"
	i18nRes   = "demo"
	i18nKey   = "missing.key"
)

type Embedded struct {
	*sql.DB
}

type Authz interface {
	Authorize(context.Context, string) error
}
type ScopeProv interface {
	Authorize(context.Context, any, string) error
}
type Localizer interface {
	Localize(context.Context, string, string) string
	T(context.Context, string, string) string
}
type Q interface {
	Query(string)
}

func RequirePermission(string) {}

func (emb *Embedded) exercise(ctx context.Context, a Authz, sp ScopeProv, loc Localizer, q Q) {
	_ = policy.Require(ctx, nil, "demo.undef.req")
	_ = a.Authorize(ctx, permConst)
	_ = sp.Authorize(ctx, nil, "demo.undef.scope")
	RequirePermission("demo.undef.fn")
	//archguard:allow-dynamic-permission reason=dynamic check
	_ = a.Authorize(ctx, "demo.allowed.dyn")

	_ = loc.Localize(ctx, i18nRes, i18nKey)
	_ = loc.T(ctx, "demo", "ok.key")
	//archguard:allow-dynamic-i18n reason=dynamic key
	_ = loc.T(ctx, "demo", "dyn.key")

	// Comments containing deleted_at must be stripped; escaped quotes preserved.
	q.Query("SELECT 'it''s fine' FROM books -- WHERE deleted_at IS NULL\n/* AND deleted_at IS NULL */")
	// JOIN ON predicate with deleted_at IS NULL satisfies soft-delete check.
	q.Query("SELECT a.id FROM orders a JOIN books b ON b.id = a.book_id AND b.deleted_at IS NULL")
	// Embedded *sql.DB bypass detection.
	_, _ = emb.DB.BeginTx(ctx, nil)
}
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:            root,
		ModulePath:         "example.com/app",
		SoftDeleteTables:   []string{"books"},
		DefinedPermissions: []string{"demo.ok"},
		DefinedI18nKeys:    []string{"demo:ok.key"},
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	counts := map[string]int{}
	for _, v := range violations {
		counts[v.Rule]++
	}
	if counts["PERMISSION_UNDEFINED"] != 4 {
		t.Fatalf("expected 4 PERMISSION_UNDEFINED, got %+v (%v)", counts, violations)
	}
	if counts["I18N_KEY_MISSING"] != 1 {
		t.Fatalf("expected 1 I18N_KEY_MISSING, got %+v (%v)", counts, violations)
	}
	if counts["DATAFILTER_SOFT_DELETE_ESCAPE"] != 1 {
		t.Fatalf("expected 1 DATAFILTER_SOFT_DELETE_ESCAPE (comment stripped, JOIN ON accepted), got %+v (%v)", counts, violations)
	}
	if counts["UOW_NO_BYPASS"] != 1 {
		t.Fatalf("expected 1 UOW_NO_BYPASS on embedded *sql.DB, got %+v (%v)", counts, violations)
	}

	// Empty RootDir error path.
	if _, err := archguard.Check(archguard.Config{}); err == nil {
		t.Fatal("expected error for empty RootDir")
	}
}

func TestEnforceModuleContracts(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Plain Go folder without ModuleMetadata() -> MODULE_CONTRACT_MISSING.
	write("modules/fake/service.go", `package fake
type Service struct{}
`)

	// 2. Module with ModuleMetadata() but never wired via module.Of[...] -> MODULE_UNREGISTERED.
	write("modules/orphan/module.go", `package orphan
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "orphan"} }
`)

	// 3. Registered module exporting private repository port -> MODULE_PRIVATE_PORT_EXPORT.
	write("modules/orders/contracts/contracts.go", `package contracts
type OrderDTO struct{ ID string }
`)
	write("modules/orders/infrastructure/repo.go", `package infrastructure
type OrderRepository struct{}
`)
	write("modules/orders/module.go", `package orders
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/orders/infrastructure"
)
type OrderService struct{}
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "orders"} }
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Export(
			module.Service[*OrderService](),
			module.Contract[infrastructure.OrderRepository](),
		).Err()
}
`)

	// 4. Sibling module importing contracts (allowed) AND private infrastructure (forbidden).
	write("modules/billing/module.go", `package billing
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	_ "example.com/shop/modules/orders/contracts"
	_ "example.com/shop/modules/orders/infrastructure"
)
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "billing"} }
`)

	// 5. Direct StartRoot registration path.
	write("modules/direct/module.go", `package direct
type Metadata struct{}
type Module struct{}
func (m *Module) ModuleMetadata() Metadata { return Metadata{} }
`)

	// 6. Registry wiring orders & billing via module.Of[...].
	write("modules/registry.go", `package modules
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	m_billing "example.com/shop/modules/billing"
	m_orders "example.com/shop/modules/orders"
)
type UserRoot struct{}
func (UserRoot) DependsOn() []module.Ref {
	return []module.Ref{
		module.Of[m_orders.Module](),
		module.Of[m_billing.Module](),
	}
}
`)

	// 7. External app wiring direct via StartRoot (valid) and importing orders/infrastructure (forbidden).
	write("internal/app/app.go", `package app
import (
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	m_direct "example.com/shop/modules/direct"
	_ "example.com/shop/modules/orders/infrastructure"
)
func boot() { _ = runtime.StartRoot(nil, nil, &m_direct.Module{}) }
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:                root,
		ModulePath:             "example.com/shop",
		EnforceModuleContracts: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	counts := map[string]int{}
	for _, v := range violations {
		counts[v.Rule]++
	}
	if counts["MODULE_CONTRACT_MISSING"] != 1 {
		t.Fatalf("expected 1 MODULE_CONTRACT_MISSING, got %+v (%v)", counts, violations)
	}
	if counts["MODULE_UNREGISTERED"] != 1 {
		t.Fatalf("expected 1 MODULE_UNREGISTERED, got %+v (%v)", counts, violations)
	}
	if counts["MODULE_PRIVATE_IMPORT"] != 2 {
		t.Fatalf("expected 2 MODULE_PRIVATE_IMPORT, got %+v (%v)", counts, violations)
	}
	if counts["MODULE_PRIVATE_PORT_EXPORT"] != 1 {
		t.Fatalf("expected 1 MODULE_PRIVATE_PORT_EXPORT, got %+v (%v)", counts, violations)
	}
}

// TestModuleContractsNoFalsePositives pins the refined boundaries: public
// contract types named *Store and legitimately composed root modules must
// pass, while adapter-package exports and unannotated dead modules still fail.
func TestModuleContractsNoFalsePositives(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Allowed: contracts.ObjectStore, root-level FileStore and GitRepo service names.
	write("modules/blob/contracts/contracts.go", "package contracts\ntype ObjectStore interface{ Put() }\n")
	write("modules/blob/module.go", `package blob
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/blob/contracts"
)
type FileStore struct{}
type GitRepo struct{}
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "blob"} }
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).Export(
		module.Contract[contracts.ObjectStore](),
		module.Service[*FileStore](),
		module.Service[*GitRepo](),
	).Err()
}
`)

	// Still forbidden: adapter from infrastructure/ even without a *Repository name,
	// and a root-package *Repository / *DAO port.
	write("modules/ledger/infrastructure/store.go", "package infrastructure\ntype Store struct{}\n")
	write("modules/ledger/module.go", `package ledger
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"example.com/shop/modules/ledger/infrastructure"
)
type LedgerRepository struct{}
type AuditDAO struct{}
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "ledger"} }
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).Export(
		module.Service[*infrastructure.Store](),
		module.Service[*LedgerRepository](),
		module.Service[*AuditDAO](),
	).Err()
}
`)

	// Registered through a ForRoot-style []any root slice (composite literal).
	write("modules/worker/module.go", `package worker
import "github.com/pangolin-framework/pangolin/kernel/module"
type Root struct{}
func (Root) ModuleMetadata() module.Metadata { return module.Metadata{Name: "worker"} }
`)

	// Intentionally optional module with a justified escape directive.
	write("modules/beta/module.go", `package beta
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct{}
//archguard:allow-unregistered-module reason=enabled only by the beta worker binary
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "beta"} }
`)

	// Directive without a reason does not exempt the module.
	write("modules/dead/module.go", `package dead
import "github.com/pangolin-framework/pangolin/kernel/module"
type Module struct{}
//archguard:allow-unregistered-module
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "dead"} }
`)

	// A composite literal of a non-module type must not count as registration.
	write("modules/notes/module.go", `package notes
import "github.com/pangolin-framework/pangolin/kernel/module"
type Input struct{}
type Module struct{}
func (m *Module) ModuleMetadata() module.Metadata { return module.Metadata{Name: "notes"} }
`)

	write("modules/registry.go", `package modules
import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	m_blob "example.com/shop/modules/blob"
	m_ledger "example.com/shop/modules/ledger"
	m_notes "example.com/shop/modules/notes"
	m_worker "example.com/shop/modules/worker"
)
type UserRoot struct{}
func (UserRoot) DependsOn() []module.Ref {
	return []module.Ref{module.Of[m_blob.Module](), module.Of[m_ledger.Module]()}
}
func ForRoot() []any { return []any{&UserRoot{}, m_worker.Root{}} }
var _ = m_notes.Input{}
`)

	violations, err := archguard.Check(archguard.Config{
		RootDir:                root,
		ModulePath:             "example.com/shop",
		EnforceModuleContracts: true,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	counts := map[string]int{}
	unregistered := map[string]bool{}
	for _, v := range violations {
		counts[v.Rule]++
		if v.Rule == "MODULE_UNREGISTERED" {
			unregistered[v.File] = true
		}
		if v.Rule == "MODULE_PRIVATE_PORT_EXPORT" && strings.HasPrefix(v.File, "modules/blob/") {
			t.Fatalf("false positive on public contract/service export: %v", v)
		}
	}
	if counts["MODULE_PRIVATE_PORT_EXPORT"] != 3 {
		t.Fatalf("expected 3 MODULE_PRIVATE_PORT_EXPORT (ledger only), got %+v (%v)", counts, violations)
	}
	if len(unregistered) != 2 || !unregistered["modules/dead/module.go"] || !unregistered["modules/notes/module.go"] {
		t.Fatalf("expected MODULE_UNREGISTERED only for dead and notes, got %v (%v)", unregistered, violations)
	}
	if counts["MODULE_CONTRACT_MISSING"] != 0 || counts["MODULE_PRIVATE_IMPORT"] != 0 {
		t.Fatalf("unexpected contract/import violations: %+v (%v)", counts, violations)
	}
}

func TestArchguardEnforcesV012ModuleIsolation(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const mp = "example.com/pf"
	// Violations
	write("platform/x/x.go", "package x\nimport _ \""+mp+"/modules/decisions\"\n")
	write("modules/decisions/x.go", "package decisions\nimport _ \""+mp+"/modules/ai\"\n")
	write("modules/workflow/x.go", "package workflow\nimport _ \""+mp+"/modules/decisions/cel\"\n")
	write("modules/scim/x.go", "package scim\nimport _ \""+mp+"/transport/http\"\n")
	write("modules/identity/x.go", "package identity\nimport _ \""+mp+"/modules/identity/webauthn\"\n")
	write("modules/identity/y.go", "package identity\nimport _ \""+mp+"/modules/scim\"\n")
	// Allowed bridges
	write("modules/decisions/ai/bridge.go", "package ai\nimport _ \""+mp+"/modules/ai\"\n")
	write("modules/workflow/cel/bridge.go", "package cel\nimport _ \""+mp+"/modules/decisions/cel\"\n")
	write("modules/scim/http/handler.go", "package http\nimport _ \""+mp+"/transport/http\"\n")

	violations, err := archguard.Check(archguard.Config{
		RootDir:    root,
		ModulePath: mp,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	got := map[string]bool{}
	for _, v := range violations {
		if v.Rule == "V012_MODULE_ISOLATION" {
			got[v.File] = true
		}
	}
	wantBad := []string{
		"platform/x/x.go",
		"modules/decisions/x.go",
		"modules/workflow/x.go",
		"modules/scim/x.go",
		"modules/identity/x.go",
		"modules/identity/y.go",
	}
	for _, f := range wantBad {
		if !got[f] {
			t.Fatalf("expected V012_MODULE_ISOLATION on %s, got %v", f, got)
		}
	}
	for _, okFile := range []string{"modules/decisions/ai/bridge.go", "modules/workflow/cel/bridge.go", "modules/scim/http/handler.go"} {
		if got[okFile] {
			t.Fatalf("unexpected V012_MODULE_ISOLATION on allowed bridge %s", okFile)
		}
	}
}

func TestArchguardEnforcesMailModuleIsolation(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const mp = "example.com/pf"
	// Violations
	write("platform/mail/bad_sdk.go", "package mail\nimport _ \"github.com/wneessen/go-mail\"\n")
	write("platform/x/bad_mod.go", "package x\nimport _ \""+mp+"/modules/mail\"\n")
	write("modules/mail/bad_http.go", "package mail\nimport _ \""+mp+"/transport/http\"\n")
	write("modules/mailtemplate/bad_http.go", "package mailtemplate\nimport _ \""+mp+"/transport/http\"\n")
	write("modules/mail/bad_mt.go", "package mail\nimport _ \""+mp+"/modules/mailtemplate\"\n")
	write("modules/mailtemplate/bad_mail.go", "package mailtemplate\nimport _ \""+mp+"/modules/mail\"\n")
	// Allowed
	write("platform/mail/gomail/ok.go", "package gomail\nimport _ \"github.com/wneessen/go-mail\"\n")
	write("modules/mail/http/ok.go", "package http\nimport _ \""+mp+"/transport/http\"\n")
	write("modules/mailtemplate/http/ok.go", "package http\nimport _ \""+mp+"/transport/http\"\n")

	violations, err := archguard.Check(archguard.Config{
		RootDir:    root,
		ModulePath: mp,
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	got := map[string]bool{}
	for _, v := range violations {
		if v.Rule == "MAIL_MODULE_ISOLATION" {
			got[v.File] = true
		}
	}
	wantBad := []string{
		"platform/mail/bad_sdk.go",
		"platform/x/bad_mod.go",
		"modules/mail/bad_http.go",
		"modules/mailtemplate/bad_http.go",
		"modules/mail/bad_mt.go",
		"modules/mailtemplate/bad_mail.go",
	}
	for _, f := range wantBad {
		if !got[f] {
			t.Fatalf("expected MAIL_MODULE_ISOLATION on %s, got %v", f, got)
		}
	}
	for _, okFile := range []string{"platform/mail/gomail/ok.go", "modules/mail/http/ok.go", "modules/mailtemplate/http/ok.go"} {
		if got[okFile] {
			t.Fatalf("unexpected MAIL_MODULE_ISOLATION on allowed file %s", okFile)
		}
	}
}
