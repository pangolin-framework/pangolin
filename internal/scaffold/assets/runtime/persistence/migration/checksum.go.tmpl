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
		if want, ok := expected[version]; ok && want.sha256 != sum && !knownCronUpgrade(want, sum, expected[4960016]) {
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

// 4960013 had multiple embedded versions during 0.11 development. Keep the
// original SQL and ledger immutable. Recognize only the exact historical pairs
// when the corresponding compensating migration is also in the bundle.
// A change to either SQL file or any other recorded digest still fails closed.
func knownCronUpgrade(base migrationDigest, recorded string, repair migrationDigest) bool {
	if base.filename != "4960013_jobs_cron_owner_controls.sql" || repair.filename != "4960016_jobs_cron_backfill.sql" {
		return false
	}
	switch base.sha256 {
	case "5794ef592c9b6faac0c827a327e01083933259b184aea1c3157a62f8d4b8e642": // sqlite
		return repair.sha256 == "c974af4024b53af0a9c1ca9e69e1a25484950b106d441c3bab5f18d07465c609" && (recorded == "2067959e2faf00c7f5aa49fa85cf0f1832f31b09d60d6fd6852e3444531dc7bb")
	case "fac506d9b4b1bf9d6c28a0da7f7b60bf373240ffbb1b3143e05ce3f66a654383": // postgres
		return repair.sha256 == "76a0f770f26c3878b9a418b3e33d50225da324285e076e45b5b0492475d68e0f" && (recorded == "18a683b2f2aed8698e45836c5f15bd6185f6bed42d8efec331fa2143a27a2e8f")
	case "a4226e72188d4717d5b67b3946bbb3144c23714c39404ec5c058a62588c23498": // mysql
		return repair.sha256 == "e95be57956b29d2408cd63630f3a80ba04def8f822ca5ad8ba3e2d5c1b264137" && (recorded == "5bbdcbc64ca2aeb1a880f5e720847703166664f18a297da3e3a6f06828de2acf" ||
			recorded == "42b3168701b0e21e3eebde20e335d1b046d7c992ba3863d719fe90ca2ac91d02")
	}
	return false
}
