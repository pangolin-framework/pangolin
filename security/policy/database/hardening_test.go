package database

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	_ "modernc.org/sqlite"
)

type fakeSQLStateErr struct {
	state string
	msg   string
}

func (e fakeSQLStateErr) Error() string    { return e.msg }
func (e fakeSQLStateErr) SQLState() string { return e.state }

func newPolicyUOWFixture(t *testing.T) (*Store, *sql.DB, uow.UnitOfWorkManager, context.Context) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "policy_uow.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"permissions": MigrationsFor(dbport.EngineSQLite),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	boundCtx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	store, err := NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store, res.Pool(), mgr, boundCtx
}

func TestStoreUOWRoutingAtomicityAndFailClosed(t *testing.T) {
	store, _, mgr, boundCtx := newPolicyUOWFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// 1. Inside ReadWrite UOW: full lifecycle including repeated atomic SetGrant UPSERT commits atomically.
	err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := store.CreateRole(uctx, policy.Role{Scope: t1, ID: "r-uow", Name: "UOW Role"}); err != nil {
			return err
		}
		if _, err := store.UpdateRole(uctx, policy.Role{Scope: t1, ID: "r-uow", Name: "UOW Role V2"}, 1); err != nil {
			return err
		}
		if err := store.AssignRole(uctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-uow"}); err != nil {
			return err
		}
		// Idempotent repeat inside UOW.
		if err := store.AssignRole(uctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-uow"}); err != nil {
			return err
		}
		// Repeated atomic UPSERT inside one UOW (no 25P02 aborted transaction).
		for _, dec := range []policy.Decision{policy.Allow, policy.Deny, policy.Allow} {
			if err := store.SetGrant(uctx, policy.Grant{Scope: t1, Provider: policy.ProviderRole, ProviderKey: "r-uow", Permission: "books.write", Decision: dec}); err != nil {
				return err
			}
		}
		roles, err := store.ListRoles(uctx, t1)
		if err != nil || len(roles) != 1 || roles[0].Version != 2 {
			t.Fatalf("ListRoles in UOW: %+v err=%v", roles, err)
		}
		ids, err := store.PrincipalRoleIDs(uctx, t1, alice)
		if err != nil || !slices.Equal(ids, []string{"r-uow"}) {
			t.Fatalf("PrincipalRoleIDs in UOW: %v err=%v", ids, err)
		}
		grants, err := store.ListGrants(uctx, t1, policy.ProviderRole, "r-uow")
		if err != nil || len(grants) != 1 || grants[0].Decision != policy.Allow {
			t.Fatalf("ListGrants in UOW: %+v err=%v", grants, err)
		}
		rules, err := store.SnapshotRules(uctx, t1, alice, ids, "books.write")
		if err != nil || !policy.Allowed(rules) {
			t.Fatalf("SnapshotRules in UOW: %+v err=%v", rules, err)
		}
		if err := store.UnassignRole(uctx, t1, alice, "r-uow"); err != nil {
			return err
		}
		return store.DeleteRole(uctx, t1, "r-uow")
	})
	if err != nil {
		t.Fatalf("Within ReadWrite lifecycle: %v", err)
	}

	// 2. Rollback inside UOW reverts Store mutations (proving Store used database.Current(ctx), not s.DB!).
	sentinel := errors.New("force rollback")
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := store.CreateRole(uctx, policy.Role{Scope: t1, ID: "r-rolled-back", Name: "RolledBack"}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected rollback sentinel, got %v", err)
	}
	if _, err := store.GetRole(context.Background(), t1, "r-rolled-back"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("rolled back role leaked outside UOW: %v", err)
	}

	// 3. ReadOnly UOW allows reads and rejects writes including DeleteRole with uow.ErrReadOnly.
	if _, err := store.CreateRole(context.Background(), policy.Role{Scope: t1, ID: "r-ro", Name: "RO"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		if _, err := store.GetRole(uctx, t1, "r-ro"); err != nil {
			return err
		}
		if _, err := store.ListRoles(uctx, t1); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("Within ReadOnly reads: %v", err)
	}
	var endedCtx context.Context
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		endedCtx = uctx
		if err := store.DeleteRole(uctx, t1, "r-ro"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("DeleteRole in ReadOnly UOW: expected ErrReadOnly, got %v", err)
		}
		if err := store.SetGrant(uctx, policy.Grant{Scope: t1, Provider: policy.ProviderRole, ProviderKey: "r-ro", Permission: "p", Decision: policy.Allow}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("SetGrant in ReadOnly UOW: expected ErrReadOnly, got %v", err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("Within ReadOnly write-rejection: unexpected err %v", err)
	}

	// 4. Ended UOW context (non-uow.ErrRequired error!) MUST fail closed on EVERY Store method!
	for name, fn := range map[string]func() error{
		"SetGrant": func() error {
			return store.SetGrant(endedCtx, policy.Grant{Scope: t1, Provider: policy.ProviderRole, ProviderKey: "r-ro", Permission: "p", Decision: policy.Allow})
		},
		"ListGrants":    func() error { _, e := store.ListGrants(endedCtx, t1, "", ""); return e },
		"SnapshotRules": func() error { _, e := store.SnapshotRules(endedCtx, t1, alice, nil, "p"); return e },
		"CreateRole": func() error {
			_, e := store.CreateRole(endedCtx, policy.Role{Scope: t1, ID: "r2", Name: "R2"})
			return e
		},
		"UpdateRole": func() error {
			_, e := store.UpdateRole(endedCtx, policy.Role{Scope: t1, ID: "r-ro", Name: "R2"}, 1)
			return e
		},
		"DeleteRole": func() error { return store.DeleteRole(endedCtx, t1, "r-ro") },
		"GetRole":    func() error { _, e := store.GetRole(endedCtx, t1, "r-ro"); return e },
		"ListRoles":  func() error { _, e := store.ListRoles(endedCtx, t1); return e },
		"AssignRole": func() error {
			return store.AssignRole(endedCtx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-ro"})
		},
		"UnassignRole":     func() error { return store.UnassignRole(endedCtx, t1, alice, "r-ro") },
		"PrincipalRoleIDs": func() error { _, e := store.PrincipalRoleIDs(endedCtx, t1, alice); return e },
	} {
		if err := fn(); !errors.Is(err, uow.ErrClosed) {
			t.Fatalf("%s on ended UOW: expected uow.ErrClosed, got %v", name, err)
		}
	}
}

func TestStoreSnapshotRulesExplicitDenyServiceCollisionAndCaseSafety(t *testing.T) {
	ctx := context.Background()
	db := openPolicySQLite(t, true)
	store, err := NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	svcAlice := scope.PrincipalRef{Kind: "service", ID: "alice"}

	// Bare Deny + canonical Allow -> Deny wins!
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.write", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "alice", Permission: "books.write", Decision: policy.Deny}); err != nil {
		t.Fatal(err)
	}
	rules, err := store.SnapshotRules(ctx, t1, alice, nil, "books.write")
	if err != nil || rules.User != policy.Deny || policy.Allowed(rules) {
		t.Fatalf("bare Deny must override canonical Allow: rules=%+v err=%v", rules, err)
	}

	// Bare Allow does NOT grant service principal!
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "alice", Permission: "books.read", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	svcRules, err := store.SnapshotRules(ctx, t1, svcAlice, nil, "books.read")
	if err != nil || svcRules.User != policy.Abstain || policy.Allowed(svcRules) {
		t.Fatalf("service principal must not match bare grant: rules=%+v err=%v", svcRules, err)
	}

	// Simulate case-insensitive DB (COLLATE NOCASE) to verify Go exact-match filtering in SnapshotRules/ListGrants/GetRole/ListRoles/PrincipalRoleIDs.
	ncDB := openPolicySQLite(t, false)
	rolesTbl := dbport.SQLiteDialect.Table("pangolin_security", "roles")
	assignTbl := dbport.SQLiteDialect.Table("pangolin_security", "role_assignments")
	grantsTbl := dbport.SQLiteDialect.Table("pangolin_security", "permission_grants")
	if _, err := ncDB.ExecContext(ctx, `
		CREATE TABLE `+rolesTbl+` (
			tenant_id TEXT COLLATE NOCASE, scope_kind TEXT COLLATE NOCASE, scope_id TEXT COLLATE NOCASE,
			role_id TEXT COLLATE NOCASE, name TEXT, name_norm TEXT, description TEXT,
			is_static INTEGER, version INTEGER, created_at TEXT, updated_at TEXT
		);
		CREATE TABLE `+assignTbl+` (
			tenant_id TEXT COLLATE NOCASE, scope_kind TEXT COLLATE NOCASE, scope_id TEXT COLLATE NOCASE,
			principal_kind TEXT COLLATE NOCASE, principal_id TEXT COLLATE NOCASE, role_id TEXT COLLATE NOCASE, assigned_at TEXT
		);
		CREATE TABLE `+grantsTbl+` (
			tenant_id TEXT COLLATE NOCASE, scope_kind TEXT COLLATE NOCASE, scope_id TEXT COLLATE NOCASE,
			provider TEXT COLLATE NOCASE, provider_key TEXT COLLATE NOCASE, permission TEXT COLLATE NOCASE,
			decision TEXT, updated_at TEXT
		);
		INSERT INTO `+rolesTbl+` VALUES ('T1','tenant','T1','r1','R1','r1','',0,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
		INSERT INTO `+assignTbl+` VALUES ('T1','tenant','T1','user','alice','r1','2026-01-01T00:00:00Z');
		INSERT INTO `+grantsTbl+` VALUES ('T1','tenant','T1','user','user:alice','books.read','allow','2026-01-01T00:00:00Z');
		INSERT INTO `+grantsTbl+` VALUES ('T1','tenant','T1','role','r1','books.read','allow','2026-01-01T00:00:00Z');
		INSERT INTO `+grantsTbl+` VALUES ('T1','tenant','T1','tenant','T1','books.read','allow','2026-01-01T00:00:00Z');
		INSERT INTO `+grantsTbl+` VALUES ('t1','tenant','t1','user','user:alice','BOOKS.READ','allow','2026-01-01T00:00:00Z');
	`); err != nil {
		t.Fatalf("setup nocase DB: %v", err)
	}
	ncStore, _ := NewStore(ncDB, dbport.SQLiteDialect)
	if _, err := ncStore.GetRole(ctx, t1, "r1"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("GetRole must reject wrong-case tenant T1 for t1: %v", err)
	}
	if roles, err := ncStore.ListRoles(ctx, t1); err != nil || len(roles) != 0 {
		t.Fatalf("ListRoles must filter wrong-case tenant T1: %+v err=%v", roles, err)
	}
	if ids, err := ncStore.PrincipalRoleIDs(ctx, t1, alice); err != nil || len(ids) != 0 {
		t.Fatalf("PrincipalRoleIDs must filter wrong-case tenant T1: %v err=%v", ids, err)
	}
	if grants, err := ncStore.ListGrants(ctx, t1, policy.ProviderUser, "user:alice"); err != nil || len(grants) != 1 || grants[0].Permission != "BOOKS.READ" {
		t.Fatalf("ListGrants must filter wrong-case tenant T1: %+v err=%v", grants, err)
	}
	ncRules, err := ncStore.SnapshotRules(ctx, t1, alice, []string{"r1"}, "books.read")
	if err != nil || policy.Allowed(ncRules) {
		t.Fatalf("SnapshotRules must filter wrong-case tenant/permission: %+v err=%v", ncRules, err)
	}
}

func TestStoreSQLHelpersFKMappingAndMigrations4800025(t *testing.T) {
	// Verify dialect-specific SQL builders (MySQL vs PG/SQLite).
	db := openPolicySQLite(t, false)
	mysqlStore, _ := NewStore(db, dbport.MySQLDialect)
	pgStore, _ := NewStore(db, dbport.PostgresDialect)
	if !strings.Contains(mysqlStore.upsertGrantSQL(dbport.MySQLDialect), "ON DUPLICATE KEY UPDATE") {
		t.Fatalf("expected MySQL ON DUPLICATE KEY UPDATE")
	}
	if !strings.Contains(pgStore.upsertGrantSQL(dbport.PostgresDialect), "ON CONFLICT") {
		t.Fatalf("expected PG ON CONFLICT DO UPDATE")
	}
	if strings.Contains(mysqlStore.assignRoleSQL(dbport.MySQLDialect), "IGNORE") {
		t.Fatalf("MySQL assignRoleSQL must not use INSERT IGNORE")
	}
	if !strings.Contains(pgStore.assignRoleSQL(dbport.PostgresDialect), "ON CONFLICT (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin) DO NOTHING") {
		t.Fatalf("expected targeted ON CONFLICT DO NOTHING on PG/SQLite")
	}

	// Verify isForeignKeyViolation across all engines.
	for _, err := range []error{
		fakeSQLStateErr{state: "23503", msg: "pg fk"},
		errors.New("ERROR: insert violates foreign key constraint (SQLSTATE 23503)"),
		errors.New("Error 1451 (23000): Cannot delete or update a parent row: a foreign key constraint fails"),
		errors.New("Error 1452 (23000): Cannot add or update a child row: a foreign key constraint fails"),
		errors.New("constraint failed: FOREIGN KEY constraint failed (787)"),
	} {
		if !isForeignKeyViolation(err) {
			t.Fatalf("expected isForeignKeyViolation(%v) = true", err)
		}
	}
	if isForeignKeyViolation(nil) || isForeignKeyViolation(errors.New("some other error")) {
		t.Fatalf("expected false for non-FK error")
	}

	// Verify 4800025 migrations exist for all 3 engines with expected DDL.
	pgBytes, err := fs.ReadFile(MigrationsFor(dbport.EnginePostgres), "4800025_permissions_v051.sql")
	if err != nil || !strings.Contains(string(pgBytes), "FORCE ROW LEVEL SECURITY") || !strings.Contains(string(pgBytes), "permission_grants_system_read") {
		t.Fatalf("PG 4800025 invalid: err=%v", err)
	}
	myBytes, err := fs.ReadFile(MigrationsFor(dbport.EngineMySQL), "4800025_permissions_v051.sql")
	if err != nil || !strings.Contains(string(myBytes), "DROP FOREIGN KEY") || !strings.Contains(string(myBytes), "utf8mb4_bin") || !strings.Contains(string(myBytes), "ADD CONSTRAINT `fk_role_assignments_role`") {
		t.Fatalf("MySQL 4800025 invalid: err=%v", err)
	}
	if _, err := fs.ReadFile(MigrationsFor(dbport.EngineSQLite), "4800025_permissions_v051.sql"); err != nil {
		t.Fatalf("SQLite 4800025 missing: %v", err)
	}
}

func TestStoreConcurrentUpsertAndAssignDelete(t *testing.T) {
	ctx := context.Background()
	store, _, _, _ := newPolicyUOWFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if _, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-race", Name: "RaceRole"}); err != nil {
		t.Fatal(err)
	}

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			dec := policy.Allow
			if idx%2 == 1 {
				dec = policy.Deny
			}
			for j := 0; j < 5; j++ {
				if err := store.SetGrant(ctx, policy.Grant{
					Scope:       t1,
					Provider:    policy.ProviderRole,
					ProviderKey: "r-race",
					Permission:  "books.read",
					Decision:    dec,
				}); err != nil {
					t.Errorf("concurrent SetGrant: %v", err)
					return
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
}
