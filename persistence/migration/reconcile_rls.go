package migration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

// ReconcileResult summarizes a bidirectional PostgreSQL RLS posture reconciliation.
type ReconcileResult struct {
	Mode               database.RLSMode
	ReconciledVersions int
	TablesProcessed    int
}

// ReconcilePostgresRLS transitions an already-migrated PostgreSQL database
// bidirectionally between database.RLSAppOnly and database.RLSEnforced without
// wiping data or changing recorded source migration SHA-256 checksums.
func ReconcilePostgresRLS(
	ctx context.Context,
	db *sql.DB,
	source fs.FS,
	modules []ModuleMigrations,
	targetMode database.RLSMode,
	opts ...Option,
) (result ReconcileResult, returned error) {
	if ctx == nil || db == nil || source == nil {
		return ReconcileResult{}, errors.New("reconcile RLS requires context, db, and source")
	}
	if !targetMode.Valid() {
		return ReconcileResult{}, fmt.Errorf("%w: %q", database.ErrInvalidRLSMode, targetMode)
	}
	o, err := resolveOptions(database.EnginePostgres, opts)
	if err != nil {
		return ReconcileResult{}, err
	}
	files, err := collect(source, modules)
	if err != nil {
		return ReconcileResult{}, err
	}
	digests, err := checksumsForBundle(files)
	if err != nil {
		return ReconcileResult{}, err
	}

	owned, err := AcquireDeploymentLock(ctx, db, database.PostgresDialect, o.lockKey)
	if err != nil {
		return ReconcileResult{}, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		returned = errors.Join(returned, owned.Release(cleanup))
	}()

	if err := ensureChecksumTable(ctx, db, database.PostgresDialect, o.checksumTable); err != nil {
		return ReconcileResult{}, err
	}
	if _, err := verifyRecordedChecksums(ctx, db, o.checksumTable, digests); err != nil {
		return ReconcileResult{}, err
	}
	applied, err := appliedVersions(ctx, db, database.PostgresDialect, o.versionTable)
	if err != nil {
		return ReconcileResult{}, err
	}

	var versions []int64
	for ver := range digests {
		if _, ok := applied[ver]; ok {
			versions = append(versions, ver)
		}
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })

	parsedByVer := make(map[int64]parsedPostgresRLS, len(versions))
	allTables := map[string]struct{}{}
	forceTables := map[string]struct{}{}
	for _, ver := range versions {
		d := digests[ver]
		parsed, err := parsePostgresRLS(files.files[d.filename])
		if err != nil {
			return ReconcileResult{}, fmt.Errorf("parse RLS in %s: %w", d.filename, err)
		}
		parsedByVer[ver] = parsed
		for _, t := range parsed.RLSTables {
			allTables[t] = struct{}{}
		}
		for _, t := range parsed.ForceRLSTables {
			forceTables[t] = struct{}{}
		}
	}

	if targetMode == database.RLSEnforced {
		for _, ver := range versions {
			parsed := parsedByVer[ver]
			if len(parsed.RLSStatements) == 0 {
				continue
			}
			// Drop matched policy names before replay so re-running reconcile-rls
			// against partially configured databases stays idempotent.
			for _, ref := range parsed.PolicyRefs {
				exists, err := pgTableExists(ctx, db, ref.Table)
				if err != nil {
					return ReconcileResult{}, err
				}
				if !exists {
					continue
				}
				dropSQL := fmt.Sprintf("DROP POLICY IF EXISTS %s ON %s",
					quoteQualifiedIdent(ref.Name), quoteQualifiedIdent(ref.Table))
				if _, err := db.ExecContext(ctx, dropSQL); err != nil {
					return ReconcileResult{}, fmt.Errorf("drop policy %s on %s (version %d): %w", ref.Name, ref.Table, ver, err)
				}
			}
			for _, rawStmt := range parsed.RLSStatements {
				execSQL := unwrapGooseBlock(rawStmt)
				if strings.TrimSpace(execSQL) == "" {
					continue
				}
				if _, err := db.ExecContext(ctx, execSQL); err != nil {
					return ReconcileResult{}, fmt.Errorf("replay RLS statement (version %d): %w", ver, err)
				}
			}
		}
		for _, tbl := range sortedKeys(forceTables) {
			schema, name := splitSchemaTable(tbl)
			var rlsEnabled, forceRLS bool
			err := db.QueryRowContext(ctx,
				`SELECT c.relrowsecurity, c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r','p')`,
				schema, name,
			).Scan(&rlsEnabled, &forceRLS)
			if err != nil {
				return ReconcileResult{}, fmt.Errorf("verify FORCE RLS on %s: %w", tbl, err)
			}
			if !rlsEnabled || !forceRLS {
				return ReconcileResult{}, fmt.Errorf("%w: table %s.%s missing FORCE ROW LEVEL SECURITY after reconcile (rls=%v force=%v)", ErrIncompatible, schema, name, rlsEnabled, forceRLS)
			}
		}
		result = ReconcileResult{
			Mode:               database.RLSEnforced,
			ReconciledVersions: len(versions),
			TablesProcessed:    len(forceTables),
		}
	} else {
		tables := sortedKeys(allTables)
		processed := 0
		for _, tbl := range tables {
			exists, err := pgTableExists(ctx, db, tbl)
			if err != nil {
				return ReconcileResult{}, err
			}
			if !exists {
				continue
			}
			schema, name := splitSchemaTable(tbl)
			policies, err := listPGPolicies(ctx, db, schema, name)
			if err != nil {
				return ReconcileResult{}, err
			}
			qualified := quoteQualifiedIdent(tbl)
			for _, pol := range policies {
				if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP POLICY IF EXISTS %s ON %s", quoteIdent(pol), qualified)); err != nil {
					return ReconcileResult{}, fmt.Errorf("drop policy %s on %s: %w", pol, tbl, err)
				}
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s NO FORCE ROW LEVEL SECURITY", qualified)); err != nil {
				return ReconcileResult{}, fmt.Errorf("no force RLS on %s: %w", tbl, err)
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s DISABLE ROW LEVEL SECURITY", qualified)); err != nil {
				return ReconcileResult{}, fmt.Errorf("disable RLS on %s: %w", tbl, err)
			}
			processed++
		}
		result = ReconcileResult{
			Mode:               database.RLSAppOnly,
			ReconciledVersions: len(versions),
			TablesProcessed:    processed,
		}
	}

	updateSQL := fmt.Sprintf("UPDATE %s SET rls_posture = $1 WHERE version_id = $2", o.checksumTable)
	for _, ver := range versions {
		if _, err := db.ExecContext(ctx, updateSQL, string(targetMode), ver); err != nil {
			return ReconcileResult{}, fmt.Errorf("update rls_posture for version %d: %w", ver, err)
		}
	}
	return result, nil
}

func unwrapGooseBlock(raw string) string {
	lines := strings.Split(raw, "\n")
	var out []string
	for _, line := range lines {
		if m := reGooseDirective.FindStringSubmatch(line); len(m) == 2 {
			d := strings.ToLower(m[1])
			if d == "statementbegin" || d == "statementend" {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func splitSchemaTable(tbl string) (schema, table string) {
	if s, t, ok := strings.Cut(tbl, "."); ok {
		return s, t
	}
	return "public", tbl
}

func quoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func quoteQualifiedIdent(tbl string) string {
	parts := strings.Split(tbl, ".")
	for i := range parts {
		parts[i] = quoteIdent(strings.TrimSpace(strings.Trim(parts[i], `"`)))
	}
	return strings.Join(parts, ".")
}

func pgTableExists(ctx context.Context, db *sql.DB, tbl string) (bool, error) {
	var name sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT to_regclass($1)::text", quoteQualifiedIdent(tbl)).Scan(&name); err != nil {
		return false, err
	}
	return name.Valid, nil
}

func listPGPolicies(ctx context.Context, db *sql.DB, schema, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT policyname FROM pg_policies WHERE schemaname = $1 AND tablename = $2 ORDER BY policyname ASC`,
		schema, table,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
