package serialnumber

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

// LegacyV050Counter describes one unmigrated v0.5.0 sequence counter row in
// pangolin_sequence.sequences using the pre-v0.5.1 8-hex-character structure
// hash format (`sn:{name}:{hash8}[:{keyHash32}]`).
type LegacyV050Counter struct {
	TenantID string
	Name     string
	Period   string
	Value    int64
}

// V050MigrationReport summarizes an explicit v0.5.0 -> v0.5.1+ counter key migration.
type V050MigrationReport struct {
	Migrated        int
	Skipped         int
	RemainingLegacy int
}

var legacyV050CounterKeyRE = regexp.MustCompile(`^sn:[A-Za-z0-9_-]{1,64}:[0-9a-f]{8}(?::[0-9a-f]{32})?$`)

// LegacyV050CounterKey computes the exact pre-v0.5.1 counter key format
// (`sn:{name}:{hash8}[:{keyHash32}]` with `\x1f`-delimited KeyFields) for ct.
// It is intended solely for explicit one-time migration from v0.5.0 databases;
// runtime Next/NextBatch always uses the v0.5.1+ 24-char hash + length-prefixed key.
func LegacyV050CounterKey(ct *CompiledTemplate, keyValues map[string]string) string {
	if ct == nil {
		return ""
	}
	legacyHash := ct.structureHash
	if len(legacyHash) > 8 {
		legacyHash = legacyHash[:8]
	}
	base := "sn:" + ct.Def.Name + ":" + legacyHash
	if len(ct.keyFields) == 0 {
		return base
	}
	parts := make([]string, len(ct.keyFields))
	for i, kf := range ct.keyFields {
		parts[i] = kf + "=" + keyValues[kf]
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return base + ":" + hex.EncodeToString(sum[:16])
}

// DetectLegacyV050Counters scans pangolin_sequence.sequences for counter rows
// still using the v0.5.0 8-hex-character hash format. Run during upgrade
// pre-flight checks when upgrading a database originally created on v0.5.0.
//
// PostgreSQL note: pangolin_sequence.sequences enables FORCE ROW LEVEL SECURITY,
// so db MUST connect using pangolin_worker or a migration role with BYPASSRLS;
// running as pangolin_app without tenant session context silently returns 0 rows.
func DetectLegacyV050Counters(ctx context.Context, db *sql.DB, dialect dbport.Dialect) ([]LegacyV050Counter, error) {
	if ctx == nil || db == nil {
		return nil, ErrInvalid
	}
	d := dialect.Effective()
	tbl := d.Table("pangolin_sequence", "sequences")
	q := fmt.Sprintf("SELECT tenant_id, name, period, value FROM %s WHERE name LIKE %s ORDER BY tenant_id, name, period", tbl, d.Placeholder(1))
	//archguard:allow-raw-sql reason=explicit administrative v0.5.0 sequence counter detection helper outside business UOW
	rows, err := db.QueryContext(ctx, q, "sn:%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LegacyV050Counter
	for rows.Next() {
		var row LegacyV050Counter
		if err := rows.Scan(&row.TenantID, &row.Name, &row.Period, &row.Value); err != nil {
			return nil, err
		}
		if legacyV050CounterKeyRE.MatchString(row.Name) {
			out = append(out, row)
		}
	}
	return out, rows.Err()
}

// MigrateV050Counters atomically carries high-water counter values from v0.5.0
// counter keys (`sn:{name}:{hash8}[:{keyHash32}]`) to their current v0.5.1+
// keys (`sn:{name}:{hash24}[:{lenPrefixKeyHash32}]`) inside a single database
// transaction, preserving MAX(legacy_value, existing_new_value) and removing
// each migrated legacy row.
//
// Operators upgrading from v0.5.0 MUST pause serialnumber writers before
// running MigrateV050Counters. For definitions with InKey=true fields, pass all
// historical key-value combinations in knownKeyValues[def.Name] because the
// legacy `\x1f` SHA-256 key hash is non-invertible.
//
// PostgreSQL note: pangolin_sequence.sequences enables FORCE ROW LEVEL SECURITY,
// so db MUST connect using pangolin_worker or a migration role with BYPASSRLS;
// running as pangolin_app without tenant session context silently sees 0 rows.
func MigrateV050Counters(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	defs []Definition,
	sources *ValueSourceRegistry,
	knownKeyValues map[string][]map[string]string,
) (V050MigrationReport, error) {
	if ctx == nil || db == nil {
		return V050MigrationReport{}, ErrInvalid
	}

	// Build exact legacyKey -> newKey mapping from compiled definitions.
	keyMap := make(map[string]string, len(defs))
	for _, def := range defs {
		ct, rep := Compile(def, sources)
		if !rep.Valid {
			return V050MigrationReport{}, fmt.Errorf("%w: cannot migrate invalid definition %q: %s", ErrInvalid, def.Name, rep.Errors[0].Message)
		}
		if len(ct.keyFields) == 0 {
			oldK := LegacyV050CounterKey(ct, nil)
			newK := ct.CounterKey(nil)
			if prev, exists := keyMap[oldK]; exists && prev != newK {
				return V050MigrationReport{}, fmt.Errorf("%w: ambiguous legacy key %q maps to multiple targets", ErrInvalid, oldK)
			}
			keyMap[oldK] = newK
			continue
		}
		for _, kv := range knownKeyValues[def.Name] {
			oldK := LegacyV050CounterKey(ct, kv)
			newK := ct.CounterKey(kv)
			if prev, exists := keyMap[oldK]; exists && prev != newK {
				return V050MigrationReport{}, fmt.Errorf("%w: ambiguous legacy key %q maps to multiple targets", ErrInvalid, oldK)
			}
			keyMap[oldK] = newK
		}
	}

	d := dialect.Effective()
	tbl := d.Table("pangolin_sequence", "sequences")

	//archguard:allow-raw-sql reason=explicit administrative v0.5.0 sequence counter migration transaction outside business UOW
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return V050MigrationReport{}, err
	}
	defer func() { _ = tx.Rollback() }()

	selQ := fmt.Sprintf("SELECT tenant_id, name, period, value FROM %s WHERE name LIKE %s ORDER BY tenant_id, name, period", tbl, d.Placeholder(1))
	rows, err := tx.QueryContext(ctx, selQ, "sn:%")
	if err != nil {
		return V050MigrationReport{}, err
	}
	var legacyRows []LegacyV050Counter
	for rows.Next() {
		var row LegacyV050Counter
		if err := rows.Scan(&row.TenantID, &row.Name, &row.Period, &row.Value); err != nil {
			_ = rows.Close()
			return V050MigrationReport{}, err
		}
		if legacyV050CounterKeyRE.MatchString(row.Name) {
			legacyRows = append(legacyRows, row)
		}
	}
	if err := rows.Close(); err != nil {
		return V050MigrationReport{}, err
	}
	if err := rows.Err(); err != nil {
		return V050MigrationReport{}, err
	}

	var upsertSQL string
	switch d.Engine {
	case dbport.EngineMySQL:
		upsertSQL = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, name, period, value) VALUES (?, ?, ?, ?) "+
				"ON DUPLICATE KEY UPDATE value = GREATEST(value, VALUES(value))",
			tbl,
		)
	case dbport.EngineSQLite:
		upsertSQL = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, name, period, value) VALUES (?, ?, ?, ?) "+
				"ON CONFLICT (tenant_id, name, period) DO UPDATE SET value = MAX(value, excluded.value)",
			tbl,
		)
	default:
		upsertSQL = fmt.Sprintf(
			"INSERT INTO %s AS s (tenant_id, name, period, value) VALUES ($1, $2, $3, $4) "+
				"ON CONFLICT (tenant_id, name, period) DO UPDATE SET value = GREATEST(s.value, EXCLUDED.value)",
			tbl,
		)
	}
	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND name = %s AND period = %s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)

	var rep V050MigrationReport
	for _, row := range legacyRows {
		newKey, ok := keyMap[row.Name]
		if !ok {
			rep.Skipped++
			rep.RemainingLegacy++
			continue
		}
		if _, err := tx.ExecContext(ctx, upsertSQL, row.TenantID, newKey, row.Period, row.Value); err != nil {
			return V050MigrationReport{}, err
		}
		if _, err := tx.ExecContext(ctx, delSQL, row.TenantID, row.Name, row.Period); err != nil {
			return V050MigrationReport{}, err
		}
		rep.Migrated++
	}
	if err := tx.Commit(); err != nil {
		return V050MigrationReport{}, err
	}
	return rep, nil
}
