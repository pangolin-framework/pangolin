package migration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

type migrationDigest struct {
	version  int64
	filename string
	sha256   string
}

func checksumTableName(engine database.Engine) string {
	if engine == database.EnginePostgres {
		return "pangolin.migration_checksums"
	}
	return "pangolin_migration_checksums"
}

func checksumsForBundle(files *bundleFS) (map[int64]migrationDigest, error) {
	out := make(map[int64]migrationDigest, len(files.files))
	for name, raw := range files.files {
		prefix, _, ok := strings.Cut(name, "_")
		version, err := strconv.ParseInt(prefix, 10, 64)
		if !ok || err != nil || version <= 0 {
			return nil, fmt.Errorf("invalid migration filename %s", name)
		}
		normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		sum := sha256.Sum256(normalized)
		out[version] = migrationDigest{
			version:  version,
			filename: name,
			sha256:   hex.EncodeToString(sum[:]),
		}
	}
	return out, nil
}

func ensureChecksumTable(ctx context.Context, db *sql.DB, d database.Dialect, table string) error {
	query := fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (version_id BIGINT PRIMARY KEY, filename VARCHAR(255) NOT NULL, sha256 VARCHAR(64) NOT NULL, rls_posture VARCHAR(16) NOT NULL DEFAULT 'enforced')",
		table,
	)
	if _, err := db.ExecContext(ctx, query); err != nil {
		return err
	}
	hasCol, err := hasRLSPostureColumn(ctx, db, d, table)
	if err != nil {
		return err
	}
	if !hasCol {
		alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN rls_posture VARCHAR(16) NOT NULL DEFAULT 'enforced'", table)
		if _, err := db.ExecContext(ctx, alter); err != nil {
			return err
		}
	}
	return nil
}

// hasRLSPostureColumn performs a read-only metadata probe so CheckCompatibility
// works safely on pre-v0.10.0 databases and read-only application roles.
func hasRLSPostureColumn(ctx context.Context, db *sql.DB, d database.Dialect, table string) (bool, error) {
	switch d.Effective().Engine {
	case database.EnginePostgres:
		schema, tbl := "public", table
		if s, t, ok := strings.Cut(table, "."); ok {
			schema, tbl = s, t
		}
		var count int
		if err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = 'rls_posture'",
			schema, tbl,
		).Scan(&count); err != nil {
			return false, err
		}
		return count > 0, nil
	case database.EngineMySQL:
		var count int
		if err := db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'rls_posture'",
			table,
		).Scan(&count); err != nil {
			return false, err
		}
		return count > 0, nil
	default:
		rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, colType string
			var notNull int
			var dflt sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				return false, err
			}
			if strings.EqualFold(name, "rls_posture") {
				return true, nil
			}
		}
		return false, rows.Err()
	}
}

func checkRLSPostureEnforced(ctx context.Context, db *sql.DB, table string) error {
	var version int64
	var filename, posture string
	q := fmt.Sprintf("SELECT version_id, filename, rls_posture FROM %s WHERE rls_posture <> 'enforced' ORDER BY version_id ASC LIMIT 1", table)
	err := db.QueryRowContext(ctx, q).Scan(&version, &filename, &posture)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf(
		"%w: migration %d (%s) was applied with rls_posture=%q; run 'pangolin migrate reconcile-rls --mode=enforced' or set database.postgres.rls_mode=app_only",
		ErrIncompatible, version, filename, posture,
	)
}

func verifyRecordedChecksums(ctx context.Context, db *sql.DB, table string, expected map[int64]migrationDigest) (map[int64]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT version_id, sha256 FROM "+table+" ORDER BY version_id ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	recorded := make(map[int64]string)
	for rows.Next() {
		var version int64
		var sum string
		if err := rows.Scan(&version, &sum); err != nil {
			return nil, err
		}
		recorded[version] = sum
		if want, ok := expected[version]; ok && want.sha256 != sum {
			return nil, fmt.Errorf(
				"%w: migration %d (%s) checksum mismatch (recorded %s, got %s)",
				ErrIncompatible, version, want.filename, sum, want.sha256,
			)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return recorded, nil
}

// appliedVersions reads the set of applied (positive) versions; it only reads.
func appliedVersions(ctx context.Context, db *sql.DB, d database.Dialect, versionTable string) (map[int64]struct{}, error) {
	query := fmt.Sprintf("SELECT version_id FROM %s WHERE is_applied = 1 AND version_id > 0", versionTable)
	if d.Engine == database.EnginePostgres {
		query = fmt.Sprintf("SELECT version_id FROM %s WHERE is_applied AND version_id > 0", versionTable)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	out := map[int64]struct{}{}
	for rows.Next() {
		var ver int64
		if err := rows.Scan(&ver); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[ver] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func recordAppliedChecksums(
	ctx context.Context,
	db *sql.DB,
	d database.Dialect,
	versionTable, checksumTable string,
	expected map[int64]migrationDigest,
	recorded map[int64]string,
	posture string,
) error {
	set, err := appliedVersions(ctx, db, d, versionTable)
	if err != nil {
		return err
	}
	applied := make([]int64, 0, len(set))
	for ver := range set {
		applied = append(applied, ver)
	}
	sort.Slice(applied, func(i, j int) bool { return applied[i] < applied[j] })

	if posture == "" {
		posture = string(database.RLSEnforced)
	}
	insertSQL := d.InsertIgnoreSQL(checksumTable, []string{"version_id", "filename", "sha256", "rls_posture"})
	for _, ver := range applied {
		if _, already := recorded[ver]; already {
			continue
		}
		want, ok := expected[ver]
		if !ok {
			continue
		}
		if _, err := db.ExecContext(ctx, insertSQL, want.version, want.filename, want.sha256, posture); err != nil {
			return err
		}
		recorded[ver] = want.sha256
	}
	return nil
}
