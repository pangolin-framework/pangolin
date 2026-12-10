package serialnumber_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/sequence"
)

// D-05: MigrateV050CountersStrict enforces DryRun preview, Strict fail-closed
// rollback when unrecognized legacy counters remain, AllowSkippedNames
// explicit opt-out, and PostgreSQL BYPASSRLS privilege preflight.
func TestAuditD05MigrateV050CountersStrictAndPreflight(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sn_d05.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"seq": sequence.MigrationsFor(d.Engine),
	}), 4700001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "seq", Directory: "seq"}}); err != nil {
		t.Fatal(err)
	}

	def := serialnumber.Definition{
		Name:     "ord",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}
	ct, compileRep := serialnumber.Compile(def, nil)
	if !compileRep.Valid {
		t.Fatalf("compile failed: %+v", compileRep)
	}
	knownLegacy := serialnumber.LegacyV050CounterKey(ct, nil)
	unknownLegacy := "sn:retired:deadbeef"

	tbl := d.Table("pangolin_sequence", "sequences")
	if _, err := res.Pool().ExecContext(ctx, "INSERT INTO "+tbl+"(tenant_id, name, period, value) VALUES ('t1', ?, '', 42), ('t1', ?, '', 7)", knownLegacy, unknownLegacy); err != nil {
		t.Fatal(err)
	}

	// 1. DryRun + Strict reports Unmigrated and fails closed without mutating DB!
	repDry, err := serialnumber.MigrateV050CountersStrict(ctx, res.Pool(), d, []serialnumber.Definition{def}, nil, nil, serialnumber.V050MigrationOptions{
		DryRun: true,
		Strict: true,
	})
	if !errors.Is(err, serialnumber.ErrUnmigratedLegacyCounters) || !repDry.DryRun || repDry.Migrated != 1 || repDry.RemainingLegacy != 1 || len(repDry.Unmigrated) != 1 {
		t.Fatalf("DryRun+Strict = (%+v, %v)", repDry, err)
	}
	// Verify DB was NOT modified.
	stillLegacy, err := serialnumber.DetectLegacyV050Counters(ctx, res.Pool(), d)
	if err != nil || len(stillLegacy) != 2 {
		t.Fatalf("DryRun mutated DB: %+v err=%v", stillLegacy, err)
	}

	// 2. Strict without AllowSkippedNames fails closed and rolls back knownLegacy migration too!
	repStrict, err := serialnumber.MigrateV050CountersStrict(ctx, res.Pool(), d, []serialnumber.Definition{def}, nil, nil, serialnumber.V050MigrationOptions{
		Strict: true,
	})
	if !errors.Is(err, serialnumber.ErrUnmigratedLegacyCounters) || repStrict.RemainingLegacy != 1 {
		t.Fatalf("Strict without allowlist = (%+v, %v)", repStrict, err)
	}
	stillLegacy, _ = serialnumber.DetectLegacyV050Counters(ctx, res.Pool(), d)
	if len(stillLegacy) != 2 {
		t.Fatalf("Strict rollback failed, remaining=%d want 2", len(stillLegacy))
	}

	// 3. Explicitly acknowledging retired key in AllowSkippedNames allows Strict migration to commit!
	repOK, err := serialnumber.MigrateV050CountersStrict(ctx, res.Pool(), d, []serialnumber.Definition{def}, nil, nil, serialnumber.V050MigrationOptions{
		Strict:            true,
		AllowSkippedNames: []string{unknownLegacy},
	})
	if err != nil || repOK.Migrated != 1 || repOK.Skipped != 1 || repOK.RemainingLegacy != 1 {
		t.Fatalf("Strict with AllowSkippedNames = (%+v, %v)", repOK, err)
	}
	afterLegacy, _ := serialnumber.DetectLegacyV050Counters(ctx, res.Pool(), d)
	if len(afterLegacy) != 1 || afterLegacy[0].Name != unknownLegacy {
		t.Fatalf("expected only acknowledged retired key left, got %+v", afterLegacy)
	}

	// 4. PostgreSQL dialect preflight rejects connection without pg_roles/BYPASSRLS!
	if _, err := serialnumber.DetectLegacyV050Counters(ctx, res.Pool(), dbport.PostgresDialect); !errors.Is(err, serialnumber.ErrInsufficientMigrationPrivilege) {
		t.Fatalf("PG preflight DetectLegacyV050Counters = %v, want ErrInsufficientMigrationPrivilege", err)
	}
	if _, err := serialnumber.MigrateV050CountersStrict(ctx, res.Pool(), dbport.PostgresDialect, []serialnumber.Definition{def}, nil, nil, serialnumber.V050MigrationOptions{}); !errors.Is(err, serialnumber.ErrInsufficientMigrationPrivilege) {
		t.Fatalf("PG preflight MigrateV050CountersStrict = %v, want ErrInsufficientMigrationPrivilege", err)
	}
}
