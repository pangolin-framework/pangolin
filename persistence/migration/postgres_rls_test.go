package migration

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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
