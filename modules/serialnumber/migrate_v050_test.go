package serialnumber_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
)

func TestV050CounterDetectionAndMigrationContinuity(t *testing.T) {
	ctx := scopedCtx(t, "t1")
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sn_v050.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
		"sequence": sequence.MigrationsFor(d.Engine),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{
		{Module: "settings", Directory: "settings"},
		{Module: "sequence", Directory: "sequence"},
	}); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	setStore, _ := settingsdb.NewStore(res.Pool(), d, nil)
	seqStore := sequence.NewStore(d)
	sources := serialnumber.NewValueSourceRegistry()
	_ = sources.RegisterCodeSet("branch", "Branch", []serialnumber.CodeSetMember{
		{Code: "TPE", DisplayName: "Taipei"},
	})
	svc, _ := serialnumber.NewService(setStore, seqStore, sources)

	defPlain := serialnumber.Definition{
		Name: "order",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	}
	defKeyed := serialnumber.Definition{
		Name: "branch_ord",
		Segments: []serialnumber.Segment{
			serialnumber.FieldSegment("branch", true),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	}
	if _, err := svc.SaveDispenser(ctx, defPlain, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDispenser(ctx, defKeyed, false); err != nil {
		t.Fatal(err)
	}

	ctPlain, _ := serialnumber.Compile(defPlain, sources)
	ctKeyed, _ := serialnumber.Compile(defKeyed, sources)

	if serialnumber.LegacyV050CounterKey(nil, nil) != "" {
		t.Fatal("nil CompiledTemplate must return empty legacy key")
	}
	oldPlainKey := serialnumber.LegacyV050CounterKey(ctPlain, nil)
	oldKeyedKey := serialnumber.LegacyV050CounterKey(ctKeyed, map[string]string{"branch": "TPE"})
	newPlainKey := ctPlain.CounterKey(nil)

	// Pre-seed legacy v0.5.0 rows (value=100 for plain, value=42 for keyed) plus one unmapped legacy row and a lower existing new row (value=5).
	for _, seed := range []struct {
		name  string
		value int64
	}{
		{oldPlainKey, 100},
		{newPlainKey, 5}, // Existing lower new key -> migration must keep MAX(100, 5) = 100!
		{oldKeyedKey, 42},
		{"sn:unknown:deadbeef", 7},
	} {
		if _, err := res.Pool().ExecContext(ctx,
			`INSERT INTO pangolin_sequence_sequences (tenant_id, name, period, value) VALUES (?, ?, ?, ?)`,
			"t1", seed.name, "", seed.value,
		); err != nil {
			t.Fatal(err)
		}
	}

	// DetectLegacyV050Counters finds all 3 legacy 8-hex rows (ignores 24-hex newPlainKey).
	found, err := serialnumber.DetectLegacyV050Counters(ctx, res.Pool(), d)
	if err != nil || len(found) != 3 {
		t.Fatalf("DetectLegacyV050Counters = (%+v, %v), want 3 legacy rows", found, err)
	}

	// Validation guards on nil args and invalid definitions.
	if _, err := serialnumber.DetectLegacyV050Counters(nil, res.Pool(), d); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("nil ctx Detect = %v", err)
	}
	if _, err := serialnumber.MigrateV050Counters(ctx, nil, d, nil, sources, nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("nil db Migrate = %v", err)
	}
	if _, err := serialnumber.MigrateV050Counters(ctx, res.Pool(), d, []serialnumber.Definition{{Name: "bad"}}, sources, nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("invalid def Migrate = %v", err)
	}

	rep, err := serialnumber.MigrateV050Counters(
		ctx, res.Pool(), d,
		[]serialnumber.Definition{defPlain, defKeyed},
		sources,
		map[string][]map[string]string{
			"branch_ord": {{"branch": "TPE"}},
		},
	)
	if err != nil || rep.Migrated != 2 || rep.Skipped != 1 || rep.RemainingLegacy != 1 {
		t.Fatalf("MigrateV050Counters = (%+v, %v), want Migrated=2 Skipped=1 RemainingLegacy=1", rep, err)
	}

	// Next() on both migrated dispensers MUST continue seamlessly from 0100 and TPE-42!
	var nextPlain, nextKeyed string
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		var err error
		nextPlain, err = svc.Next(uctx, "order", nil)
		if err != nil {
			return err
		}
		nextKeyed, err = svc.Next(uctx, "branch_ord", map[string]string{"branch": "TPE"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if nextPlain != "0100" || nextKeyed != "TPE-42" {
		t.Fatalf("post-migration Next = (%q, %q), want (\"0100\", \"TPE-42\")", nextPlain, nextKeyed)
	}

	// Exercise MySQL/Postgres dialect branches without error on empty legacy set.
	_, _ = serialnumber.MigrateV050Counters(ctx, res.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL}, nil, sources, nil)
	_, _ = serialnumber.MigrateV050Counters(ctx, res.Pool(), dbport.Dialect{Engine: dbport.EnginePostgres}, nil, sources, nil)
}
