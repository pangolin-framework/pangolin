package migration

import (
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	_ "modernc.org/sqlite"
)

func TestExtractPostgresRLSAcrossEveryEmbeddedMigration(t *testing.T) {
	root := filepath.Join("..", "..")
	var checked int
	reForbidden := regexp.MustCompile(`(?is)\b(?:ENABLE|DISABLE|FORCE|NO\s+FORCE)\s+ROW\s+LEVEL\s+SECURITY\b|\b(?:CREATE|ALTER|DROP)\s+POLICY\b|\bCREATE\s+ROLE\s+pangolin_(?:app|worker|scope_authority|host)\b|\b(?:GRANT|REVOKE)\b[^;]*\b(?:pangolin_app|pangolin_worker|pangolin_scope_authority|pangolin_host)\b`)

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == ".cache" || base == "node_modules" || base == "assets" || base == "artifacts" || base == "docs" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".sql") {
			return nil
		}
		slash := filepath.ToSlash(p)
		if !strings.Contains(slash, "/migrations") || strings.Contains(slash, "mysql") || strings.Contains(slash, "sqlite") {
			return nil
		}
		if strings.Contains(slash, "examples/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !strings.Contains(string(raw), "+goose Up") {
			return nil
		}
		checked++
		origSum := sha256.Sum256([]byte(strings.ReplaceAll(string(raw), "\r\n", "\n")))

		filtered, _, _, err := ExtractPostgresRLS(raw)
		if err != nil {
			t.Fatalf("ExtractPostgresRLS(%s): %v", slash, err)
		}
		upBody, _, _, _ := splitGooseUpDown(string(filtered))
		if m := reForbidden.FindString(stripSQLComments(upBody)); m != "" {
			t.Fatalf("migration %s retained forbidden RLS/role statement after filtering: %q\n--- filtered ---\n%s", slash, m, upBody)
		}
		// Ensure original bytes weren't mutated.
		afterSum := sha256.Sum256([]byte(strings.ReplaceAll(string(raw), "\r\n", "\n")))
		if origSum != afterSum {
			t.Fatalf("migration %s original digest mutated", slash)
		}
		// Spot-check critical preserved functions and empty-after-filter SELECT 1;.
		switch filepath.Base(p) {
		case "3100004_owner_qualification.sql":
			if !strings.Contains(upBody, "CREATE FUNCTION pangolin_organization.tenant_owner_qualification_changed") ||
				!strings.Contains(upBody, "REVOKE ALL ON FUNCTION pangolin_organization.tenant_owner_qualification_changed() FROM PUBLIC") ||
				!strings.Contains(upBody, "CREATE TRIGGER organization_tenant_owner_qualification") {
				t.Fatalf("3100004 lost function/trigger/public revoke:\n%s", upBody)
			}
		case "4920003_blob_upload_lease.sql":
			if !strings.Contains(upBody, "CREATE OR REPLACE FUNCTION pangolin_blob.tenant_usage") ||
				!strings.Contains(upBody, "REVOKE ALL ON FUNCTION pangolin_blob.tenant_usage") {
				t.Fatalf("4920003 lost tenant_usage function:\n%s", upBody)
			}
		case "3100005_authority_reads.sql", "4800025_permissions_v051.sql":
			if strings.TrimSpace(stripSQLComments(upBody)) != "SELECT 1;" {
				t.Fatalf("%s expected SELECT 1; after full strip, got %q", filepath.Base(p), upBody)
			}
		case "3100002_organization.sql":
			_, _, tables, _ := ExtractPostgresRLS(raw)
			if len(tables) != 7 {
				t.Fatalf("3100002 expected 7 extracted RLS tables, got %v", tables)
			}
		case "3000001_tenant_memberships.sql":
			if !strings.Contains(upBody, "CREATE TABLE pangolin_security.tenant_memberships") {
				t.Fatalf("3000001 lost CREATE TABLE:\n%s", upBody)
			}
		}
		// Sanity: verify digest helper stays canonical.
		norm := []byte(strings.ReplaceAll(string(raw), "\r\n", "\n"))
		digs, err := checksumsForBundle(&bundleFS{files: map[string][]byte{filepath.Base(p): norm}})
		if err != nil {
			t.Fatalf("checksumsForBundle(%s): %v", slash, err)
		}
		if len(digs) != 1 {
			t.Fatalf("expected 1 digest for %s", slash)
		}
		for _, d := range digs {
			if d.sha256 != hex.EncodeToString(origSum[:]) {
				t.Fatalf("checksum mismatch for %s", slash)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if checked < 20 {
		t.Fatalf("expected to check >=20 postgres migrations, checked %d", checked)
	}
	t.Logf("verified RLS app_only filter cleanly against %d PostgreSQL migrations", checked)
}

func TestPostgresRLSFilterEdgeCases(t *testing.T) {
	// Nested StatementBegin or unclosed StatementBegin returns error.
	if _, _, _, err := ExtractPostgresRLS([]byte("-- +goose Up\n-- +goose StatementBegin\nSELECT 1;\n")); err == nil {
		t.Fatal("expected error for unclosed StatementBegin")
	}
	if _, _, _, err := ExtractPostgresRLS([]byte("-- +goose Up\n-- +goose StatementEnd\n")); err == nil {
		t.Fatal("expected error for unmatched StatementEnd")
	}
	if _, _, _, err := ExtractPostgresRLS([]byte("-- +goose Up\n-- +goose StatementBegin\n-- +goose StatementBegin\n-- +goose StatementEnd\n-- +goose StatementEnd\n")); err == nil {
		t.Fatal("expected error for nested StatementBegin")
	}
	// Mixed DO block containing CREATE TABLE must NOT be stripped.
	mixed := []byte("-- +goose Up\n-- +goose StatementBegin\nDO $$ BEGIN CREATE TABLE t(id text); ALTER TABLE t ENABLE ROW LEVEL SECURITY; END $$;\n-- +goose StatementEnd\n-- +goose Down\nSELECT 1;\n")
	filtered, rlsStmts, _, err := ExtractPostgresRLS(mixed)
	if err != nil {
		t.Fatalf("mixed DO block: %v", err)
	}
	if len(rlsStmts) != 0 || !strings.Contains(string(filtered), "CREATE TABLE t") {
		t.Fatalf("mixed DO block with CREATE TABLE must be preserved, got rls=%v filtered=%s", rlsStmts, filtered)
	}
	// Unterminated dollar quote fails closed.
	if _, _, _, err := ExtractPostgresRLS([]byte("-- +goose Up\nSELECT $tag$unterminated")); err == nil {
		t.Fatal("expected error for unterminated dollar quote")
	}
	// Options helper.
	o := defaultRunnerOptions()
	if !o.postgresRLS || o.targetPosture() != "enforced" {
		t.Fatalf("default postgresRLS should be true/enforced, got %+v", o)
	}
	if err := WithPostgresRLS(false)(&o); err != nil {
		t.Fatalf("WithPostgresRLS(false): %v", err)
	}
	if o.postgresRLS || o.targetPosture() != "app_only" {
		t.Fatalf("expected app_only after WithPostgresRLS(false), got %+v", o)
	}
	// Empty Up/Down edge and comments/quotes handling.
	sample := []byte("-- +goose Up\n/* block /* nested */ comment */\nCREATE TABLE foo (note text DEFAULT 'a;b''c', \"col;x\" text);\nALTER TABLE foo ENABLE ROW LEVEL SECURITY;\nALTER TABLE foo FORCE ROW LEVEL SECURITY;\nCREATE POLICY foo_p ON foo TO pangolin_app USING (true);\n-- +goose Down\nDROP TABLE foo;\n")
	filtered, stmts, tables, err := ExtractPostgresRLS(sample)
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	if len(stmts) != 3 {
		t.Fatalf("expected 3 RLS statements, got %d: %v", len(stmts), stmts)
	}
	if len(tables) != 1 || tables[0] != "foo" {
		t.Fatalf("expected [foo], got %v", tables)
	}
	if !strings.Contains(string(filtered), "CREATE TABLE foo") || !strings.Contains(string(filtered), "DROP TABLE foo;") {
		t.Fatalf("expected table DDL and Down preserved, got:\n%s", filtered)
	}
	// Helper coverage for unwrapGooseBlock / splitSchemaTable / quoteQualifiedIdent.
	if got := unwrapGooseBlock("-- +goose StatementBegin\nDO $$ BEGIN NULL; END $$;\n-- +goose StatementEnd"); got != "DO $$ BEGIN NULL; END $$;" {
		t.Fatalf("unwrapGooseBlock = %q", got)
	}
	if s, tbl := splitSchemaTable("foo"); s != "public" || tbl != "foo" {
		t.Fatalf("splitSchemaTable bare = %q.%q", s, tbl)
	}
	if got := quoteQualifiedIdent(`"pangolin"."resource_scopes"`); got != `"pangolin"."resource_scopes"` {
		t.Fatalf("quoteQualifiedIdent = %q", got)
	}
	// Verify SQLite legacy 3-column checksum table upgrades cleanly and posture mismatch fails closed.
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE pangolin_migration_checksums (version_id BIGINT PRIMARY KEY, filename VARCHAR(255) NOT NULL, sha256 VARCHAR(64) NOT NULL)`); err != nil {
		t.Fatalf("create legacy checksum table: %v", err)
	}
	if err := ensureChecksumTable(t.Context(), db, database.SQLiteDialect, "pangolin_migration_checksums"); err != nil {
		t.Fatalf("ensureChecksumTable upgrade: %v", err)
	}
	hasCol, err := hasRLSPostureColumn(t.Context(), db, database.SQLiteDialect, "pangolin_migration_checksums")
	if err != nil || !hasCol {
		t.Fatalf("expected rls_posture column added, hasCol=%v err=%v", hasCol, err)
	}
	if _, err := db.Exec(`INSERT INTO pangolin_migration_checksums(version_id, filename, sha256, rls_posture) VALUES (3100001, '3100001_scope_catalog.sql', 'abc', 'app_only')`); err != nil {
		t.Fatalf("insert app_only row: %v", err)
	}
	err = checkRLSPostureEnforced(t.Context(), db, "pangolin_migration_checksums")
	if !errors.Is(err, ErrIncompatible) || !strings.Contains(err.Error(), "reconcile-rls") {
		t.Fatalf("expected ErrIncompatible mentioning reconcile-rls, got %v", err)
	}
	// ReconcilePostgresRLS input guards.
	if _, err := ReconcilePostgresRLS(nil, nil, nil, nil, database.RLSEnforced); err == nil {
		t.Fatal("expected error for nil args")
	}
	if _, err := ReconcilePostgresRLS(t.Context(), db, os.DirFS("."), nil, database.RLSMode("bogus")); !errors.Is(err, database.ErrInvalidRLSMode) {
		t.Fatalf("expected ErrInvalidRLSMode, got %v", err)
	}
}

func FuzzExtractPostgresRLS(f *testing.F) {
	f.Add([]byte("-- +goose Up\nCREATE TABLE t (id text);\nALTER TABLE t ENABLE ROW LEVEL SECURITY;\n-- +goose Down\nDROP TABLE t;\n"))
	f.Add([]byte("-- +goose Up\n-- +goose StatementBegin\nDO $$ BEGIN EXECUTE format('CREATE POLICY p ON %I.%I', 's', 't'); END $$;\n-- +goose StatementEnd\n-- +goose Down\nSELECT 1;\n"))
	f.Add([]byte("/* unclosed comment"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		filtered, _, _, err := ExtractPostgresRLS(raw)
		if err == nil && len(filtered) == 0 && len(raw) > 0 {
			return
		}
	})
}

type rlsFakeConfig struct {
	mu                 sync.Mutex
	lockErr            error
	unlockErr          error
	execErrOn          map[string]error
	queryErrOn         map[string]error
	tableExists        map[string]bool
	defaultTableExists bool
	hasPostureCol      int64
	checksumRows       [][]driver.Value
	postureRow         []driver.Value
	appliedVersions    []int64
	policiesByTable    map[string][]string
	rlsEnabled         bool
	forceRLS           bool
	execLog            []string
}

var (
	rlsFakeMu   sync.Mutex
	rlsFakeCfgs = map[string]*rlsFakeConfig{}
)

type rlsFakeDriver struct{}

func (rlsFakeDriver) Open(name string) (driver.Conn, error) {
	rlsFakeMu.Lock()
	cfg := rlsFakeCfgs[name]
	rlsFakeMu.Unlock()
	if cfg == nil {
		cfg = &rlsFakeConfig{}
	}
	return &rlsFakeConn{cfg: cfg}, nil
}

type rlsFakeConn struct{ cfg *rlsFakeConfig }

func (c *rlsFakeConn) Prepare(q string) (driver.Stmt, error) {
	return &rlsFakeStmt{cfg: c.cfg, q: q}, nil
}
func (c *rlsFakeConn) Close() error              { return nil }
func (c *rlsFakeConn) Begin() (driver.Tx, error) { return rlsFakeTx{}, nil }

type rlsFakeTx struct{}

func (rlsFakeTx) Commit() error   { return nil }
func (rlsFakeTx) Rollback() error { return nil }

type rlsFakeStmt struct {
	cfg *rlsFakeConfig
	q   string
}

func (s *rlsFakeStmt) Close() error  { return nil }
func (s *rlsFakeStmt) NumInput() int { return -1 }

func (s *rlsFakeStmt) matchQueryErr(q string) error {
	for needle, err := range s.cfg.queryErrOn {
		if strings.Contains(q, needle) {
			return err
		}
	}
	return nil
}

func (s *rlsFakeStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.cfg.mu.Lock()
	s.cfg.execLog = append(s.cfg.execLog, s.q)
	s.cfg.mu.Unlock()
	if strings.Contains(s.q, "pg_advisory_lock") && s.cfg.lockErr != nil {
		return nil, s.cfg.lockErr
	}
	if strings.Contains(s.q, "pg_advisory_unlock") && s.cfg.unlockErr != nil {
		return nil, s.cfg.unlockErr
	}
	for needle, err := range s.cfg.execErrOn {
		if strings.Contains(s.q, needle) {
			return nil, err
		}
	}
	return driver.RowsAffected(1), nil
}

func (s *rlsFakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	q := s.q
	if err := s.matchQueryErr(q); err != nil {
		return nil, err
	}
	switch {
	case strings.Contains(q, "pg_try_advisory_lock") || strings.Contains(q, "pg_advisory_lock"):
		if s.cfg.lockErr != nil {
			return nil, s.cfg.lockErr
		}
		return &rlsFakeRows{cols: []string{"ok"}, rows: [][]driver.Value{{true}}}, nil
	case strings.Contains(q, "pg_advisory_unlock"):
		if s.cfg.unlockErr != nil {
			return nil, s.cfg.unlockErr
		}
		return &rlsFakeRows{cols: []string{"ok"}, rows: [][]driver.Value{{true}}}, nil
	case strings.Contains(q, "information_schema.columns"):
		return &rlsFakeRows{cols: []string{"c"}, rows: [][]driver.Value{{s.cfg.hasPostureCol}}}, nil
	case strings.Contains(q, "WHERE rls_posture <> 'enforced'"):
		if s.cfg.postureRow == nil {
			return &rlsFakeRows{cols: []string{"version_id", "filename", "rls_posture"}}, nil
		}
		return &rlsFakeRows{cols: []string{"version_id", "filename", "rls_posture"}, rows: [][]driver.Value{s.cfg.postureRow}}, nil
	case strings.Contains(q, "SELECT version_id, sha256 FROM"):
		return &rlsFakeRows{cols: []string{"version_id", "sha256"}, rows: s.cfg.checksumRows}, nil
	case strings.Contains(q, "SELECT version_id FROM"):
		rows := make([][]driver.Value, 0, len(s.cfg.appliedVersions))
		for _, v := range s.cfg.appliedVersions {
			rows = append(rows, []driver.Value{v})
		}
		return &rlsFakeRows{cols: []string{"version_id"}, rows: rows}, nil
	case strings.Contains(q, "to_regclass"):
		exists := s.cfg.defaultTableExists
		if len(args) > 0 {
			if name, ok := args[0].(string); ok {
				if v, found := s.cfg.tableExists[name]; found {
					exists = v
				} else if v, found := s.cfg.tableExists[strings.ReplaceAll(name, `"`, "")]; found {
					exists = v
				}
			}
		}
		if exists {
			var name any = "exists"
			if len(args) > 0 {
				name = args[0]
			}
			return &rlsFakeRows{cols: []string{"name"}, rows: [][]driver.Value{{name}}}, nil
		}
		return &rlsFakeRows{cols: []string{"name"}, rows: [][]driver.Value{{nil}}}, nil
	case strings.Contains(q, "FROM pg_policies"):
		key := ""
		if len(args) >= 2 {
			sc, _ := args[0].(string)
			tb, _ := args[1].(string)
			key = sc + "." + tb
		}
		pols := s.cfg.policiesByTable[key]
		rows := make([][]driver.Value, 0, len(pols))
		for _, p := range pols {
			rows = append(rows, []driver.Value{p})
		}
		return &rlsFakeRows{cols: []string{"policyname"}, rows: rows}, nil
	case strings.Contains(q, "relforcerowsecurity"):
		return &rlsFakeRows{cols: []string{"relrowsecurity", "relforcerowsecurity"}, rows: [][]driver.Value{{s.cfg.rlsEnabled, s.cfg.forceRLS}}}, nil
	case strings.Contains(q, "max(version_id)") || strings.Contains(q, "MAX(version_id)"):
		return &rlsFakeRows{cols: []string{"v"}, rows: [][]driver.Value{{int64(2)}}}, nil
	default:
		return &rlsFakeRows{cols: []string{"v"}, rows: [][]driver.Value{{int64(1)}}}, nil
	}
}

type rlsFakeRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *rlsFakeRows) Columns() []string { return r.cols }
func (r *rlsFakeRows) Close() error      { return nil }
func (r *rlsFakeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func init() { sql.Register("migration-reconcile-fake", rlsFakeDriver{}) }

func openRLSFakeDB(t *testing.T, name string, cfg *rlsFakeConfig) *sql.DB {
	t.Helper()
	rlsFakeMu.Lock()
	rlsFakeCfgs[name] = cfg
	rlsFakeMu.Unlock()
	t.Cleanup(func() {
		rlsFakeMu.Lock()
		delete(rlsFakeCfgs, name)
		rlsFakeMu.Unlock()
	})
	db, err := sql.Open("migration-reconcile-fake", name)
	if err != nil {
		t.Fatalf("sql.Open rls fake: %v", err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestFilterBundleForAppOnly(t *testing.T) {
	files := &bundleFS{files: map[string][]byte{
		"1_init.sql": []byte("-- +goose Up\nCREATE TABLE app.items (id text);\nALTER TABLE app.items ENABLE ROW LEVEL SECURITY;\nALTER TABLE app.items FORCE ROW LEVEL SECURITY;\nCREATE POLICY items_p ON app.items TO pangolin_app USING (true);\n-- +goose Down\nDROP TABLE app.items;\n"),
		"2_noop.sql": []byte("-- +goose Up\nGRANT SELECT ON app.items TO pangolin_app;\n-- +goose Down\nSELECT 1;\n"),
	}}
	filtered, err := filterBundleForAppOnly(files)
	if err != nil {
		t.Fatalf("filterBundleForAppOnly: %v", err)
	}
	if strings.Contains(string(filtered.files["1_init.sql"]), "ROW LEVEL SECURITY") || !strings.Contains(string(filtered.files["1_init.sql"]), "CREATE TABLE app.items") {
		t.Fatalf("unexpected filtered 1_init.sql:\n%s", filtered.files["1_init.sql"])
	}
	if !strings.Contains(string(filtered.files["2_noop.sql"]), "SELECT 1;") {
		t.Fatalf("expected empty Up replaced with SELECT 1;, got:\n%s", filtered.files["2_noop.sql"])
	}

	bad := &bundleFS{files: map[string][]byte{
		"1_bad.sql": []byte("-- +goose Up\n-- +goose StatementBegin\nSELECT 1;\n"),
	}}
	if _, err := filterBundleForAppOnly(bad); err == nil {
		t.Fatal("expected error for malformed migration in filterBundleForAppOnly")
	}
}

func TestReconcilePostgresRLSEnforcedAndAppOnlyUnit(t *testing.T) {
	source := fstest.MapFS{
		"mod/1_plain.sql": {Data: []byte("-- +goose Up\nCREATE TABLE app.plain (id text);\n-- +goose Down\nDROP TABLE app.plain;\n")},
		"mod/2_items.sql": {Data: []byte("-- +goose Up\nCREATE TABLE app.items (id text);\nALTER TABLE app.items ENABLE ROW LEVEL SECURITY;\nALTER TABLE app.items FORCE ROW LEVEL SECURITY;\nCREATE POLICY items_p ON app.items TO pangolin_app USING (true);\nCREATE POLICY ghost_p ON app.ghost TO pangolin_app USING (true);\n-- +goose StatementBegin\n\n-- +goose StatementEnd\n-- +goose Down\nDROP TABLE app.items;\n")},
	}
	mods := []ModuleMigrations{{Module: "mod", Directory: "mod"}}

	t.Run("enforced happy path skips missing table policy and verifies force RLS", func(t *testing.T) {
		cfg := &rlsFakeConfig{
			hasPostureCol:   1,
			appliedVersions: []int64{1, 2},
			tableExists:     map[string]bool{"app.items": true, "app.ghost": false},
			rlsEnabled:      true,
			forceRLS:        true,
		}
		db := openRLSFakeDB(t, "reconcile-enforced-ok", cfg)
		res, err := ReconcilePostgresRLS(t.Context(), db, source, mods, database.RLSEnforced)
		if err != nil {
			t.Fatalf("ReconcilePostgresRLS enforced: %v", err)
		}
		if res.Mode != database.RLSEnforced || res.ReconciledVersions != 2 || res.TablesProcessed != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("app_only happy path drops policies disables RLS and skips missing tables", func(t *testing.T) {
		cfg := &rlsFakeConfig{
			hasPostureCol:   1,
			appliedVersions: []int64{1, 2},
			tableExists:     map[string]bool{"app.items": true, "app.ghost": false},
			policiesByTable: map[string][]string{"app.items": {"items_p", "extra_p"}},
		}
		db := openRLSFakeDB(t, "reconcile-apponly-ok", cfg)
		res, err := ReconcilePostgresRLS(t.Context(), db, source, mods, database.RLSAppOnly)
		if err != nil {
			t.Fatalf("ReconcilePostgresRLS app_only: %v", err)
		}
		if res.Mode != database.RLSAppOnly || res.ReconciledVersions != 2 || res.TablesProcessed != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
		joined := strings.Join(cfg.execLog, "\n")
		for _, want := range []string{`DROP POLICY IF EXISTS "items_p" ON "app"."items"`, `NO FORCE ROW LEVEL SECURITY`, `DISABLE ROW LEVEL SECURITY`, `UPDATE pangolin.migration_checksums SET rls_posture`} {
			if !strings.Contains(joined, want) {
				t.Fatalf("missing SQL %q in exec log:\n%s", want, joined)
			}
		}
	})

	t.Run("guards and error branches fail closed", func(t *testing.T) {
		dbBase := openRLSFakeDB(t, "reconcile-guards", &rlsFakeConfig{})
		if _, err := ReconcilePostgresRLS(t.Context(), dbBase, source, mods, database.RLSEnforced, WithTableNames("bad name!", "")); err == nil {
			t.Fatal("expected invalid option error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), dbBase, source, nil, database.RLSEnforced); err == nil {
			t.Fatal("expected collect error on nil modules")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-lock-err", &rlsFakeConfig{lockErr: errors.New("lock down")}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected lock error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-ensure-err", &rlsFakeConfig{execErrOn: map[string]error{"CREATE TABLE IF NOT EXISTS": errors.New("ddl err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected ensureChecksumTable error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-chk-err", &rlsFakeConfig{hasPostureCol: 1, checksumRows: [][]driver.Value{{int64(2), "deadbeef"}}}), source, mods, database.RLSEnforced); !errors.Is(err, ErrIncompatible) {
			t.Fatalf("expected checksum mismatch ErrIncompatible, got %v", err)
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-applied-err", &rlsFakeConfig{hasPostureCol: 1, queryErrOn: map[string]error{"SELECT version_id FROM": errors.New("query err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected appliedVersions error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-enf-exists-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, queryErrOn: map[string]error{"to_regclass": errors.New("regclass err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected pgTableExists error in enforced")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-enf-drop-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, execErrOn: map[string]error{"DROP POLICY": errors.New("drop err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected drop policy error in enforced")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-enf-replay-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, execErrOn: map[string]error{"CREATE POLICY": errors.New("replay err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected replay statement error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-enf-verify-qerr", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, queryErrOn: map[string]error{"relforcerowsecurity": errors.New("pg_class err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected pg_class query error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-enf-missing-force", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, rlsEnabled: true, forceRLS: false}), source, mods, database.RLSEnforced); !errors.Is(err, ErrIncompatible) {
			t.Fatalf("expected ErrIncompatible when forceRLS is false, got %v", err)
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-app-exists-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, queryErrOn: map[string]error{"to_regclass": errors.New("regclass err")}}), source, mods, database.RLSAppOnly); err == nil {
			t.Fatal("expected pgTableExists error in app_only")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-app-pol-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, queryErrOn: map[string]error{"pg_policies": errors.New("pol err")}}), source, mods, database.RLSAppOnly); err == nil {
			t.Fatal("expected listPGPolicies error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-app-drop-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, policiesByTable: map[string][]string{"app.items": {"p1"}}, execErrOn: map[string]error{"DROP POLICY": errors.New("drop err")}}), source, mods, database.RLSAppOnly); err == nil {
			t.Fatal("expected drop policy error in app_only")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-app-noforce-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, execErrOn: map[string]error{"NO FORCE": errors.New("noforce err")}}), source, mods, database.RLSAppOnly); err == nil {
			t.Fatal("expected NO FORCE error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-app-disable-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, execErrOn: map[string]error{"DISABLE ROW LEVEL SECURITY": errors.New("disable err")}}), source, mods, database.RLSAppOnly); err == nil {
			t.Fatal("expected DISABLE RLS error")
		}
		if _, err := ReconcilePostgresRLS(t.Context(), openRLSFakeDB(t, "reconcile-update-err", &rlsFakeConfig{hasPostureCol: 1, appliedVersions: []int64{2}, tableExists: map[string]bool{"app.items": true}, rlsEnabled: true, forceRLS: true, execErrOn: map[string]error{"UPDATE pangolin.migration_checksums": errors.New("update err")}}), source, mods, database.RLSEnforced); err == nil {
			t.Fatal("expected rls_posture update error")
		}
	})
}

func TestCheckPostgresRLSPostureAndColumnsUnit(t *testing.T) {
	source := fstest.MapFS{"mod/1_init.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")}}

	// non-postgres / app_only no-op
	sqlR, err := New(openRLSFakeDB(t, "posture-mysql-noop", &rlsFakeConfig{}), database.MySQLDialect, source, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlR.checkPostgresRLSPosture(t.Context()); err != nil {
		t.Fatalf("mysql checkPostgresRLSPosture should be no-op: %v", err)
	}
	pgAppOnly, _ := New(openRLSFakeDB(t, "posture-pg-apponly", &rlsFakeConfig{}), database.PostgresDialect, source, 1, 2, WithPostgresRLS(false))
	if err := pgAppOnly.checkPostgresRLSPosture(t.Context()); err != nil {
		t.Fatalf("app_only checkPostgresRLSPosture should be no-op: %v", err)
	}

	// missing checksum table -> ok
	missingTbl, _ := New(openRLSFakeDB(t, "posture-missing-tbl", &rlsFakeConfig{defaultTableExists: false}), database.PostgresDialect, source, 1, 2)
	if err := missingTbl.checkPostgresRLSPosture(t.Context()); err != nil {
		t.Fatalf("missing checksum table should be ok: %v", err)
	}
	// tableExists error -> ErrIncompatible
	tblErr, _ := New(openRLSFakeDB(t, "posture-tbl-err", &rlsFakeConfig{queryErrOn: map[string]error{"to_regclass": errors.New("boom")}}), database.PostgresDialect, source, 1, 2)
	if err := tblErr.checkPostgresRLSPosture(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on tableExists error, got %v", err)
	}
	// legacy missing rls_posture column -> ok
	legacyCol, _ := New(openRLSFakeDB(t, "posture-legacy-col", &rlsFakeConfig{defaultTableExists: true, hasPostureCol: 0}), database.PostgresDialect, source, 1, 2)
	if err := legacyCol.checkPostgresRLSPosture(t.Context()); err != nil {
		t.Fatalf("legacy checksum table without rls_posture should be ok: %v", err)
	}
	// column check error -> ErrIncompatible
	colErr, _ := New(openRLSFakeDB(t, "posture-col-err", &rlsFakeConfig{defaultTableExists: true, queryErrOn: map[string]error{"information_schema.columns": errors.New("col boom")}}), database.PostgresDialect, source, 1, 2)
	if err := colErr.checkPostgresRLSPosture(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on column probe error, got %v", err)
	}
	// posture row mismatch -> ErrIncompatible
	mismatch, _ := New(openRLSFakeDB(t, "posture-mismatch", &rlsFakeConfig{defaultTableExists: true, hasPostureCol: 1, postureRow: []driver.Value{int64(3100001), "3100001_scope.sql", "app_only"}}), database.PostgresDialect, source, 1, 2)
	if err := mismatch.checkPostgresRLSPosture(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on posture mismatch, got %v", err)
	}
	// posture query error -> ErrIncompatible
	postureErr, _ := New(openRLSFakeDB(t, "posture-qerr", &rlsFakeConfig{defaultTableExists: true, hasPostureCol: 1, queryErrOn: map[string]error{"rls_posture <>": errors.New("qerr")}}), database.PostgresDialect, source, 1, 2)
	if err := postureErr.checkPostgresRLSPosture(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("expected ErrIncompatible on posture query error, got %v", err)
	}
	// all enforced -> ok
	okR, _ := New(openRLSFakeDB(t, "posture-ok", &rlsFakeConfig{defaultTableExists: true, hasPostureCol: 1}), database.PostgresDialect, source, 1, 2)
	if err := okR.checkPostgresRLSPosture(t.Context()); err != nil {
		t.Fatalf("enforced posture check failed: %v", err)
	}

	// MySQL hasRLSPostureColumn true/false/error + ensureChecksumTable ALTER path
	myDB := openRLSFakeDB(t, "col-mysql", &rlsFakeConfig{hasPostureCol: 1})
	if ok, err := hasRLSPostureColumn(t.Context(), myDB, database.MySQLDialect, "pangolin_migration_checksums"); err != nil || !ok {
		t.Fatalf("mysql hasRLSPostureColumn = %v, %v", ok, err)
	}
	myErrDB := openRLSFakeDB(t, "col-mysql-err", &rlsFakeConfig{queryErrOn: map[string]error{"information_schema.columns": errors.New("mysql err")}})
	if _, err := hasRLSPostureColumn(t.Context(), myErrDB, database.MySQLDialect, "pangolin_migration_checksums"); err == nil {
		t.Fatal("expected mysql column probe error")
	}
	alterCfg := &rlsFakeConfig{hasPostureCol: 0}
	if err := ensureChecksumTable(t.Context(), openRLSFakeDB(t, "ensure-alter", alterCfg), database.PostgresDialect, "pangolin.migration_checksums"); err != nil {
		t.Fatalf("ensureChecksumTable alter path: %v", err)
	}
	if !strings.Contains(strings.Join(alterCfg.execLog, "\n"), "ADD COLUMN rls_posture") {
		t.Fatalf("expected ADD COLUMN rls_posture in execLog: %v", alterCfg.execLog)
	}
}
