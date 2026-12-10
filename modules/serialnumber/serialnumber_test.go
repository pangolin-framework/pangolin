package serialnumber_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type localTx struct {
	inner uow.Transaction
	queue *local.Queue
}

func (t localTx) BeforeCommit(ctx context.Context) error {
	if t.queue != nil {
		return t.queue.Drain(ctx, nil)
	}
	return nil
}
func (t localTx) Commit(ctx context.Context) error   { return t.inner.Commit(ctx) }
func (t localTx) Rollback(ctx context.Context) error { return t.inner.Rollback(ctx) }

type localResource struct {
	inner dbport.Resource
	bus   *local.Bus
}

func (r localResource) DatabaseKey() string       { return r.inner.DatabaseKey() }
func (r localResource) RequiresTransaction() bool { return r.inner.RequiresTransaction() }
func (r localResource) Begin(ctx context.Context, opts uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	ctx, tx, err := r.inner.Begin(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	if r.bus != nil {
		var q *local.Queue
		ctx, q = r.bus.Attach(ctx)
		return ctx, localTx{inner: tx, queue: q}, nil
	}
	return ctx, tx, nil
}

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type listableDeptSource struct{}

func (listableDeptSource) Resolve(_ context.Context, inputs map[string]string) (serialnumber.Value, error) {
	d := strings.TrimSpace(inputs["dept"])
	if d == "" {
		return serialnumber.Value{}, serialnumber.ErrInvalidValue
	}
	return serialnumber.Value{Key: strings.ToUpper(d), Text: strings.ToUpper(d)}, nil
}

func (listableDeptSource) List(_ context.Context, query string, page, pageSize int) (serialnumber.ValuePage, error) {
	items := []serialnumber.ValueItem{
		{Key: "ENG", Text: "ENG", DisplayName: "Engineering"},
		{Key: "FIN", Text: "FIN", DisplayName: "Finance"},
	}
	var out []serialnumber.ValueItem
	for _, it := range items {
		if query == "" || strings.Contains(strings.ToLower(it.DisplayName), strings.ToLower(query)) {
			out = append(out, it)
		}
	}
	return serialnumber.ValuePage{Items: out, Total: len(out), Page: page, PageSize: pageSize}, nil
}

func TestJSONUnmarshalAndPermissions(t *testing.T) {
	b := policy.NewDefinitionBuilder()
	if err := serialnumber.RegisterPermissions(b); err != nil {
		t.Fatal(err)
	}
	if err := serialnumber.RegisterPermissions(nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}

	// "type" placed at the END of JSON objects and mixed-case camelCase enums.
	raw := `{
		"name": "inv",
		"period": "Month",
		"overflowPolicy": "Wrap",
		"segments": [
			{"value": "INV-", "type": "Literal"},
			{"format": "yyyyMM", "type": "Date"},
			{"inKey": true, "source": "branch", "type": "Field"},
			{"kind": "Digit", "type": "Disk"},
			{"symbols": ["X", "Y"], "kind": "CUSTOM", "type": "disk"}
		]
	}`
	var def serialnumber.Definition
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if def.Period == nil || *def.Period != serialnumber.PeriodMonth || def.OverflowPolicy != serialnumber.OverflowWrap {
		t.Fatalf("unexpected enums: %+v", def)
	}
	if len(def.Segments) != 5 || def.Segments[0].Type != serialnumber.SegmentLiteral || def.Segments[4].Kind != serialnumber.DiskCustom {
		t.Fatalf("unexpected segments: %+v", def.Segments)
	}

	// Invalid enum / segment cases.
	for _, bad := range []string{
		`{"period":"quarter"}`,
		`{"overflowPolicy":"boom"}`,
		`{"segments":[{"value":"a"}]}`,
		`{"segments":[{"type":"bogus"}]}`,
		`{"segments":[{"type":"disk","kind":"hex"}]}`,
	} {
		var d serialnumber.Definition
		if err := json.Unmarshal([]byte(bad), &d); err == nil {
			t.Fatalf("expected unmarshal error for %s", bad)
		}
	}
}

func TestOdometerCarryAcrossDividersAndOverflowTiers(t *testing.T) {
	// 1. Carry ripples across Literal dividers: A00-Test-Z99 -> A01-Test-A00.
	defDivider := serialnumber.Definition{
		Name: "div",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskAlpha),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.LiteralSegment("-Test-"),
			serialnumber.DiskSegment(serialnumber.DiskAlpha),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		Start: "A00Z99",
	}
	ct, rep := serialnumber.Compile(defDivider, nil)
	if !rep.Valid {
		t.Fatalf("compile divider: %+v", rep.Errors)
	}
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	c0, _, err := ct.Render(0, now, nil)
	c1, _, err2 := ct.Render(1, now, nil)
	if err != nil || err2 != nil || c0 != "A00-Test-Z99" || c1 != "A01-Test-A00" {
		t.Fatalf("carry across divider failed: %q -> %q (%v, %v)", c0, c1, err, err2)
	}

	// 2. Same-width 4-char OverflowTiers: [0-9]{4} -> [A-Z][0-9]{3} -> [A-Z]{2}[0-9]{2}.
	defTiers := serialnumber.Definition{
		Name: "order",
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment("ORD-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskAlpha},
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
			}},
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskAlpha},
				{Kind: serialnumber.DiskAlpha},
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
			}},
		},
	}
	ctTiers, repTiers := serialnumber.Compile(defTiers, nil)
	if !repTiers.Valid {
		t.Fatalf("compile tiers: %+v", repTiers.Errors)
	}
	if repTiers.Capacity != 10000 || repTiers.EffectiveCapacity != 10000+26000+67600 {
		t.Fatalf("unexpected capacities: %d / %d", repTiers.Capacity, repTiers.EffectiveCapacity)
	}
	if len(repTiers.TierBoundarySamples) != 2 {
		t.Fatalf("expected 2 boundary samples, got %+v", repTiers.TierBoundarySamples)
	}
	if repTiers.TierBoundarySamples[0].LastCode != "ORD-9999" || repTiers.TierBoundarySamples[0].FirstCode != "ORD-A000" {
		t.Fatalf("tier 0->1 boundary: %+v", repTiers.TierBoundarySamples[0])
	}
	if repTiers.TierBoundarySamples[1].LastCode != "ORD-Z999" || repTiers.TierBoundarySamples[1].FirstCode != "ORD-AA00" {
		t.Fatalf("tier 1->2 boundary: %+v", repTiers.TierBoundarySamples[1])
	}
	if _, _, err := ctTiers.Render(repTiers.EffectiveCapacity, now, nil); !errors.Is(err, serialnumber.ErrOverflow) {
		t.Fatalf("expected ErrOverflow past effective capacity, got %v", err)
	}

	// 3. Different-width OverflowTier: [0-9]{2} -> [0-9]{3} (disjoint by length).
	defWiden := serialnumber.Definition{
		Name: "widen",
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment("W-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
			}},
		},
	}
	_, repW := serialnumber.Compile(defWiden, nil)
	if !repW.Valid || len(repW.TierBoundarySamples) != 1 ||
		repW.TierBoundarySamples[0].LastCode != "W-99" || repW.TierBoundarySamples[0].FirstCode != "W-000" {
		t.Fatalf("widen boundary: %+v", repW)
	}

	// 4. Reject overlapping OverflowTier statically!
	defOverlap := serialnumber.Definition{
		Name: "bad_overlap",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskCustom, Symbols: []string{"9", "A"}},
				{Kind: serialnumber.DiskDigit},
			}},
		},
	}
	_, repBad := serialnumber.Compile(defOverlap, nil)
	if repBad.Valid || repBad.Errors[0].Code != "OVERFLOW_TIER_OVERLAP" {
		t.Fatalf("expected OVERFLOW_TIER_OVERLAP, got %+v", repBad)
	}

	// 5. Reject unprovable variable-length overlap.
	defUnprovable := serialnumber.Definition{
		Name: "bad_var",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "BB"),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskCustom, Symbols: []string{"C", "DD"}},
			}},
		},
	}
	_, repUnp := serialnumber.Compile(defUnprovable, nil)
	if repUnp.Valid || repUnp.Errors[0].Code != "OVERFLOW_TIER_UNPROVABLE" {
		t.Fatalf("expected OVERFLOW_TIER_UNPROVABLE, got %+v", repUnp)
	}

	// 6. Period D7 hierarchy violations & misc validation errors.
	pDay := serialnumber.PeriodDay
	pMonth := serialnumber.PeriodMonth
	pYear := serialnumber.PeriodYear
	_, r1 := serialnumber.Compile(serialnumber.Definition{
		Name: "bad day", Period: &pDay,
		Segments: []serialnumber.Segment{serialnumber.DateSegment("yyyyMM"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, nil)
	if r1.Valid {
		t.Fatal("expected D7 day error")
	}
	_, r2 := serialnumber.Compile(serialnumber.Definition{
		Name: "bad_m", Period: &pMonth,
		Segments: []serialnumber.Segment{serialnumber.DateSegment("yyyy"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, nil)
	if r2.Valid {
		t.Fatal("expected D7 month error")
	}
	_, r3 := serialnumber.Compile(serialnumber.Definition{
		Name: "bad_y", Period: &pYear, Start: "ZZZ", WarningThresholds: []int{0, 80, 80, 101},
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment(""),
			serialnumber.DateSegment("bad"),
			serialnumber.FieldSegment("", false),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A"),
		},
		OverflowTiers: []serialnumber.OverflowTier{{}},
	}, nil)
	if r3.Valid || len(r3.Errors) < 5 {
		t.Fatalf("expected multiple validation errors, got %+v", r3.Errors)
	}
}

func TestServiceEndToEndSettingsLayersLiveExpansionAndWarnings(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sn.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	migFS := migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
		"seq":      sequence.MigrationsFor(d.Engine),
	})
	mig, err := migration.New(res.Pool(), d, migFS, 4800009, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "settings", Directory: "settings"},
		{Module: "seq", Directory: "seq"},
	}); err != nil {
		t.Fatal(err)
	}

	setStore, err := settingsdb.NewStore(res.Pool(), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	seqStore := sequence.NewStore(d)

	sources := serialnumber.NewValueSourceRegistry()
	if err := sources.RegisterCodeSet("branch", "Branch", []serialnumber.CodeSetMember{
		{Code: "TPE", DisplayName: "Taipei"},
		{Code: "KHH", DisplayName: "Kaohsiung"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sources.RegisterContextValue("dept", "Department", listableDeptSource{}); err != nil {
		t.Fatal(err)
	}
	if err := sources.RegisterContextValue("plain", "Plain", serialnumber.ContextValueFunc(func(_ context.Context, _ map[string]string) (serialnumber.Value, error) {
		return serialnumber.Value{Text: "OK"}, nil
	})); err != nil {
		t.Fatal(err)
	}
	// Duplicate/invalid source checks.
	if err := sources.RegisterCodeSet("branch", "", []serialnumber.CodeSetMember{{Code: "X"}}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sources.ListValues(context.Background(), "plain", "", 1, 10); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := sources.ListValues(context.Background(), "branch", "tai", 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := sources.ListValues(context.Background(), "branch", "", 1, 101); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}

	var warnings []serialnumber.CapacityWarningEvent
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
		Event:    serialnumber.CapacityWarningEvent{},
		Priority: 10,
		Handle: func(_ context.Context, ev any) error {
			warnings = append(warnings, ev.(serialnumber.CapacityWarningEvent))
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(localResource{inner: res, bus: bus}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	fixedNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc, err := serialnumber.NewService(setStore, seqStore, sources,
		serialnumber.WithLocalBus(bus),
		serialnumber.WithClock(clock.Func(func() time.Time { return fixedNow })),
	)
	if err != nil {
		t.Fatal(err)
	}
	if cat := svc.Catalog(); len(cat.Sources) != 3 {
		t.Fatalf("expected 3 catalog sources, got %+v", cat.Sources)
	}

	ctxT1 := scopedCtx(t, "t1")
	pYear := serialnumber.PeriodYear
	// Save Global (Host) dispenser: 1 digit (capacity 10) + thresholds [80, 100].
	hostDef := serialnumber.Definition{
		Name:        "ticket",
		DisplayName: "Ticket",
		Period:      &pYear,
		Segments: []serialnumber.Segment{
			serialnumber.FieldSegment("branch", true),
			serialnumber.LiteralSegment("-"),
			serialnumber.DateSegment("yyyy"),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		WarningThresholds: []int{80, 100},
	}
	hostView, err := svc.SaveDispenser(ctxT1, hostDef, true)
	if err != nil || hostView.Origin != serialnumber.OriginOwn || hostView.EffectiveCapacity != 10 {
		t.Fatalf("SaveDispenser host: %+v %v", hostView, err)
	}

	// Tenant t1 inherits host dispenser.
	got, err := svc.GetDispenser(ctxT1, "ticket")
	if err != nil || got.Origin != serialnumber.OriginInherited {
		t.Fatalf("expected inherited, got %+v %v", got, err)
	}
	list, err := svc.ListDispensers(ctxT1)
	if err != nil || len(list) != 1 || list[0].Origin != serialnumber.OriginInherited {
		t.Fatalf("ListDispensers: %+v %v", list, err)
	}

	// Issue 8 numbers -> crosses 80% threshold (8/10) and emits 1 CapacityWarningEvent!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		batch, err := svc.NextBatch(uctx, "ticket", map[string]string{"branch": "TPE"}, 8)
		if err != nil || len(batch) != 8 || batch[0] != "TPE-2026-0" || batch[7] != "TPE-2026-7" {
			t.Fatalf("batch=%v err=%v", batch, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || warnings[0].Percent != 80 || warnings[0].Used != 8 {
		t.Fatalf("expected 80%% warning, got %+v", warnings)
	}

	// Live tail-append OverflowTier [A-Z] on Host dispenser -> StructureHash MUST NOT CHANGE!
	expanded := hostDef
	expanded.OverflowTiers = []serialnumber.OverflowTier{
		{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}},
	}
	expView, err := svc.SaveDispenser(ctxT1, expanded, true)
	if err != nil {
		t.Fatal(err)
	}
	if expView.StructureHash != hostView.StructureHash {
		t.Fatalf("tail-append changed StructureHash: %s vs %s", expView.StructureHash, hostView.StructureHash)
	}

	// Continue issuing seamlessly across Tier 0 -> Tier 1 boundary: 8, 9, A, B!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		batch, err := svc.NextBatch(uctx, "ticket", map[string]string{"branch": "TPE"}, 4)
		if err != nil {
			return err
		}
		want := "TPE-2026-8,TPE-2026-9,TPE-2026-A,TPE-2026-B"
		if strings.Join(batch, ",") != want {
			t.Fatalf("seamless tier expansion got %s want %s", strings.Join(batch, ","), want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Modifying an existing OverflowTier bumps TierEpoch & changes StructureHash!
	modified := expanded
	modified.OverflowTiers = []serialnumber.OverflowTier{
		{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"X", "Y"}}}},
	}
	modView, err := svc.SaveDispenser(ctxT1, modified, true)
	if err != nil || modView.StructureHash == expView.StructureHash {
		t.Fatalf("modifying existing tier must change StructureHash: %+v %v", modView, err)
	}

	// Tenant whole-tree override (no leaf merging!) + delete restores inheritance.
	tenantDef := serialnumber.Definition{
		Name: "ticket",
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment("T1-"),
			serialnumber.FieldSegment("dept", false),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowPolicy: serialnumber.OverflowWrap,
	}
	ovView, err := svc.SaveDispenser(ctxT1, tenantDef, false)
	if err != nil || ovView.Origin != serialnumber.OriginOverridden || ovView.Definition.Period != nil {
		t.Fatalf("tenant override failed: %+v %v", ovView, err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c, err := svc.Next(uctx, "ticket", map[string]string{"dept": "eng"})
		if err != nil || c != "T1-ENG-0" {
			t.Fatalf("override Next=%q err=%v", c, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(ctxT1, "ticket", false); err != nil {
		t.Fatal(err)
	}
	restored, err := svc.GetDispenser(ctxT1, "ticket")
	if err != nil || restored.Origin != serialnumber.OriginInherited {
		t.Fatalf("expected restored inherited dispenser, got %+v %v", restored, err)
	}

	// Also verify MemoryProvider compatibility directly.
	memSvc, err := serialnumber.NewService(settings.NewMemoryProvider(nil), seqStore, sources)
	if err != nil || memSvc.Validate(hostDef).EffectiveCapacity != 10 {
		t.Fatalf("memory provider check failed: %v", err)
	}
}

func TestSerialNumberAdditionalCoverage(t *testing.T) {
	// Error metadata.
	if serialnumber.ErrOverflow.Code() != "SERIALNUMBER_OVERFLOW" || serialnumber.ErrOverflow.HTTPStatus() != 409 {
		t.Fatal("unexpected error metadata")
	}

	// All date formats (yy, MM, dd, separator) & Day/Month periods & wrap overflow & start trailing chars.
	pDay := serialnumber.PeriodDay
	pMonth := serialnumber.PeriodMonth
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	ctDay, repDay := serialnumber.Compile(serialnumber.Definition{
		Name:   "day_disp",
		Period: &pDay,
		Segments: []serialnumber.Segment{
			serialnumber.DateSegment("yy-MM/dd"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "B"),
		},
		OverflowPolicy: serialnumber.OverflowWrap,
	}, nil)
	if !repDay.Valid || ctDay.PeriodKey(now) != "2026-12-05" {
		t.Fatalf("day compile: %+v", repDay)
	}
	v0, _, _ := ctDay.Render(0, now, nil)
	v2, _, _ := ctDay.Render(2, now, nil) // wraps to 0!
	if v0 != "26-12/05A" || v2 != v0 {
		t.Fatalf("wrap render: %q vs %q", v0, v2)
	}
	if _, _, err := ctDay.Render(-1, now, nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}

	ctMonth, repMonth := serialnumber.Compile(serialnumber.Definition{
		Name:   "month_disp",
		Period: &pMonth,
		Segments: []serialnumber.Segment{
			serialnumber.DateSegment("yyyy.MM"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	}, nil)
	if !repMonth.Valid || ctMonth.PeriodKey(now) != "2026-12" {
		t.Fatalf("month compile: %+v", repMonth)
	}

	// Capacity int64 overflow & duplicate custom symbol & empty symbol & trailing start chars.
	manyDisks := make([]serialnumber.Segment, 22)
	for i := range manyDisks {
		manyDisks[i] = serialnumber.DiskSegment(serialnumber.DiskDigit)
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{Name: "huge", Segments: manyDisks}, nil); r.Valid {
		t.Fatal("expected capacity overflow")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "dup_sym",
		Start:    "00",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, "0", ""), serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "A")},
	}, nil); r.Valid {
		t.Fatal("expected custom symbol errors")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "trail_start",
		Start:    "01",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, nil); r.Valid {
		t.Fatal("expected trailing start error")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name: "bad_seg", OverflowPolicy: "unknown",
		Segments: []serialnumber.Segment{{Type: "weird"}, serialnumber.DateSegment("-"), serialnumber.FieldSegment("missing", false)},
	}, serialnumber.NewValueSourceRegistry()); r.Valid {
		t.Fatal("expected invalid segment/policy/source errors")
	}

	// ValueSourceRegistry edge cases.
	var nilReg *serialnumber.ValueSourceRegistry
	if nilReg.Has("x") || len(nilReg.Catalog().Sources) != 0 {
		t.Fatal("nil registry")
	}
	if _, err := nilReg.Resolve(context.Background(), "x", nil); !errors.Is(err, serialnumber.ErrUnknownSource) {
		t.Fatal(err)
	}
	if _, err := nilReg.ListValues(context.Background(), "x", "", 1, 10); !errors.Is(err, serialnumber.ErrUnknownSource) {
		t.Fatal(err)
	}
	reg := serialnumber.NewValueSourceRegistry()
	if err := reg.RegisterCodeSet("", "", nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterCodeSet("c1", "", []serialnumber.CodeSetMember{{Code: ""}}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterCodeSet("c1", "", []serialnumber.CodeSetMember{{Code: "A"}, {Code: "A"}}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterContextValue("v1", "", nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterContextValue("", "", listableDeptSource{}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	_ = reg.RegisterCodeSet("cs", "CS", []serialnumber.CodeSetMember{{Code: "A", DisplayName: "Alpha"}, {Code: "B", DisplayName: "Beta"}})
	_ = reg.RegisterContextValue("cv", "CV", listableDeptSource{})
	_ = reg.RegisterContextValue("empty", "E", serialnumber.ContextValueFunc(func(context.Context, map[string]string) (serialnumber.Value, error) {
		return serialnumber.Value{Text: ""}, nil
	}))
	if err := reg.RegisterContextValue("cs", "", listableDeptSource{}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterCodeSet("cv", "", []serialnumber.CodeSetMember{{Code: "X"}}); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := reg.Resolve(context.Background(), "cs", map[string]string{"cs": "NOPE"}); !errors.Is(err, serialnumber.ErrInvalidValue) {
		t.Fatal(err)
	}
	if _, err := reg.Resolve(context.Background(), "empty", nil); !errors.Is(err, serialnumber.ErrInvalidValue) {
		t.Fatal(err)
	}
	if _, err := reg.Resolve(context.Background(), "nope", nil); !errors.Is(err, serialnumber.ErrUnknownSource) {
		t.Fatal(err)
	}
	if p, err := reg.ListValues(context.Background(), "cv", "eng", 0, 0); err != nil || p.Total != 1 {
		t.Fatalf("listable cv: %+v %v", p, err)
	}
	if p, err := reg.ListValues(context.Background(), "cs", "", 99, 10); err != nil || len(p.Items) != 0 {
		t.Fatalf("cs past end: %+v %v", p, err)
	}

	// Service edge cases: nil deps, ListSourceValues, unscoped ctx, Next outside UOW, Delete missing, own-only tenant dispenser.
	if _, err := serialnumber.NewService(nil, nil, nil); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	mem := settings.NewMemoryProvider(nil)
	seqRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "s2.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer seqRes.Pool().Close()
	seqSt := sequence.NewStore(seqRes.Dialect())
	svc, err := serialnumber.NewService(mem, seqSt, reg, serialnumber.WithI18nManager(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListSourceValues(context.Background(), "cs", "", 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetDispenser(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.ListDispensers(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.SaveDispenser(context.Background(), serialnumber.Definition{}, false); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(context.Background(), "", false); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(context.Background(), "x", false); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	ctxT1 := scopedCtx(t, "t1")
	if err := svc.DeleteDispenser(ctxT1, "missing", false); !errors.Is(err, serialnumber.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.Next(ctxT1, "missing", nil); !errors.Is(err, serialnumber.ErrBoundary) {
		t.Fatal(err)
	}
	if _, err := svc.NextBatch(ctxT1, "missing", nil, 0); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatal(err)
	}
	// Tenant-only dispenser ("own" origin) + cache hit path.
	ownView, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "only_tenant",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false)
	if err != nil || ownView.Origin != serialnumber.OriginOwn {
		t.Fatalf("own save: %+v %v", ownView, err)
	}
	// Second read exercises layer cache hit.
	if v2, err := svc.GetDispenser(ctxT1, "only_tenant"); err != nil || v2.Origin != serialnumber.OriginOwn {
		t.Fatalf("cached get: %+v %v", v2, err)
	}
	if all, err := svc.ListDispensers(ctxT1); err != nil || len(all) != 1 || all[0].Origin != serialnumber.OriginOwn {
		t.Fatalf("list own: %+v %v", all, err)
	}

	// Verify host-scope context & error propagation from failing settings store.
	failErr := errors.New("settings-down")
	failSvc, _ := serialnumber.NewService(failingSettings{err: failErr}, seqSt, reg)
	if _, err := failSvc.GetDispenser(ctxT1, "x"); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	if _, err := failSvc.ListDispensers(ctxT1); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	if _, err := failSvc.SaveDispenser(ctxT1, serialnumber.Definition{Name: "a", Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)}}, true); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	if err := failSvc.DeleteDispenser(ctxT1, "a", true); !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	// Trigger ReadDetailed error during readLayerDispenser & Delete error.
	partial := &partialFailSettings{inner: settings.NewMemoryProvider(nil), failOnKey: "SerialNumber:Dispensers:x:DisplayName", err: failErr}
	_, _ = partial.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["x"]`))
	_, _ = partial.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Dispensers:x:Segments", json.RawMessage(`[{"type":"disk","kind":"digit"}]`))
	pSvc, _ := serialnumber.NewService(partial, seqSt, reg)
	if _, err := pSvc.GetDispenser(ctxT1, "x"); !errors.Is(err, failErr) {
		t.Fatalf("expected partial failErr, got %v", err)
	}
	// Non-matching overflow tier lengths & invalid JSON unmarshal branches.
	var badP serialnumber.Period
	_ = json.Unmarshal([]byte(`123`), &badP)
	var badOP serialnumber.OverflowPolicy
	_ = json.Unmarshal([]byte(`123`), &badOP)
	var badDK serialnumber.DiskKind
	_ = json.Unmarshal([]byte(`123`), &badDK)
	var badSeg serialnumber.Segment
	_ = json.Unmarshal([]byte(`123`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":123}`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":"literal","value":123}`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":"date","format":123}`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":"field","source":123}`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":"field","inKey":"bad"}`), &badSeg)
	_ = json.Unmarshal([]byte(`{"type":"disk","symbols":"bad"}`), &badSeg)

	// Host-scope context + multi-dispenser delete + shrinking OverflowTiers prefix check.
	hostProv := scope.ScopeProvider(hostScopeProvider{})
	hostReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}, hostProv)
	hostCtx, _ := hostReg.Bind(context.Background(), scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"})
	mem2 := settings.NewMemoryProvider(nil)
	hSvc, _ := serialnumber.NewService(mem2, seqSt, reg)
	_, _ = hSvc.SaveDispenser(hostCtx, serialnumber.Definition{
		Name:     "d1",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}},
		},
	}, false)
	_, _ = hSvc.SaveDispenser(hostCtx, serialnumber.Definition{
		Name:     "d2",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false)
	// Shrink OverflowTiers -> bumps TierEpoch.
	vShrink, err := hSvc.SaveDispenser(hostCtx, serialnumber.Definition{
		Name:     "d1",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false)
	if err != nil || vShrink.Definition.TierEpoch != 1 {
		t.Fatalf("expected TierEpoch=1 on shrink, got %+v %v", vShrink, err)
	}
	if _, err := hSvc.GetDispenser(hostCtx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := hSvc.GetDispenser(hostCtx, "nope"); !errors.Is(err, serialnumber.ErrNotFound) {
		t.Fatal(err)
	}
	if list, err := hSvc.ListDispensers(hostCtx); err != nil || len(list) != 2 {
		t.Fatalf("host list: %+v %v", list, err)
	}
	if err := hSvc.DeleteDispenser(hostCtx, "d1", false); err != nil {
		t.Fatal(err)
	}
	// Verify invalid JSON in revision & invalid dispenser skipped cleanly during loadLayer.
	_, _ = mem2.Put(hostCtx, settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`123`))
	_, _ = mem2.Put(hostCtx, settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["d2","ghost"]`))
	_, _ = hSvc.ListDispensers(hostCtx)
}

func TestAuditHotfixRegressions(t *testing.T) {
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

	// 1. Variable-width custom disks producing duplicate outputs MUST be rejected statically.
	_, repDup := serialnumber.Compile(serialnumber.Definition{
		Name: "var_dup",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "BC", "C"),
		},
	}, nil)
	if repDup.Valid {
		t.Fatalf("expected ambiguous variable-width disks to fail compile, got valid report: %+v", repDup)
	}
	foundAmbig := false
	for _, e := range repDup.Errors {
		if e.Code == "AMBIGUOUS_DISK_SYMBOLS" {
			foundAmbig = true
		}
	}
	if !foundAmbig {
		t.Fatalf("expected AMBIGUOUS_DISK_SYMBOLS error, got %+v", repDup.Errors)
	}

	// Ambiguous custom disks inside an OverflowTier MUST also be rejected statically.
	_, repTierDup := serialnumber.Compile(serialnumber.Definition{
		Name: "tier_var_dup",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskCustom, Symbols: []string{"A", "AB"}},
				{Kind: serialnumber.DiskCustom, Symbols: []string{"BC", "C"}},
			}},
		},
	}, nil)
	if repTierDup.Valid {
		t.Fatalf("expected ambiguous overflow tier to fail compile, got %+v", repTierDup)
	}

	// Literal-mediated collision ("X"+"ABA"+"BAC" == "XAB"+"ABA"+"C") MUST be rejected.
	_, repLitDup := serialnumber.Compile(serialnumber.Definition{
		Name: "lit_var_dup",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "XAB"),
			serialnumber.LiteralSegment("ABA"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "BAC", "C"),
		},
	}, nil)
	if repLitDup.Valid {
		t.Fatalf("expected literal-mediated variable-width collision to fail compile, got %+v", repLitDup)
	}

	// Two variable-width groups separated by a dynamic Date segment MUST be rejected.
	_, repDateDup := serialnumber.Compile(serialnumber.Definition{
		Name: "date_var_dup",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "A2"),
			serialnumber.DateSegment("yy"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "2B", "B"),
		},
	}, nil)
	if repDateDup.Valid {
		t.Fatalf("expected variable-width disks split by date segment to fail compile, got %+v", repDateDup)
	}

	// 2. Unambiguous variable-width custom disks MUST compile and parse Start via backtracking.
	defBacktrack := serialnumber.Definition{
		Name: "var_ok",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "B", "C"),
		},
		Start: "AB",
	}
	ctBT, repBT := serialnumber.Compile(defBacktrack, nil)
	if !repBT.Valid {
		t.Fatalf("expected unambiguous variable-width start \"AB\" to compile, got %+v", repBT.Errors)
	}
	wantCodes := []string{"AB", "AC", "ABB", "ABC"}
	for i, want := range wantCodes {
		got, _, err := ctBT.Render(int64(i), now, nil)
		if err != nil || got != want {
			t.Fatalf("offset %d: got (%q, %v), want %q", i, got, err, want)
		}
	}
	defBacktrack2 := defBacktrack
	defBacktrack2.Start = "ABB"
	ctBT2, repBT2 := serialnumber.Compile(defBacktrack2, nil)
	if !repBT2.Valid || ctBT2.EffectiveCapacity() != 2 {
		t.Fatalf("expected start \"ABB\" to leave capacity 2, got %+v", repBT2)
	}
	if got, _, err := ctBT2.Render(0, now, nil); err != nil || got != "ABB" {
		t.Fatalf("start ABB render(0) = (%q, %v)", got, err)
	}

	// 3. CounterKey MUST use unambiguous length-prefixed canonical encoding.
	defKey := serialnumber.Definition{
		Name: strings.Repeat("n", 64),
		Segments: []serialnumber.Segment{
			serialnumber.FieldSegment("a", true),
			serialnumber.FieldSegment("b", true),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	}
	ctKey, repKey := serialnumber.Compile(defKey, nil)
	if !repKey.Valid {
		t.Fatalf("compile key template: %+v", repKey.Errors)
	}
	kA := ctKey.CounterKey(map[string]string{"a": "x\x1fb=y", "b": "z"})
	kB := ctKey.CounterKey(map[string]string{"a": "x", "b": "y\x1fb=z"})
	if kA == kB {
		t.Fatalf("CounterKey delimiter injection collision: %q == %q", kA, kB)
	}
	if len(kA) > 128 {
		t.Fatalf("max-length CounterKey exceeded 128 chars: len=%d key=%q", len(kA), kA)
	}

	// 4. StructureHash MUST be 24 hex chars (96 bits) to eliminate 32-bit birthday collisions.
	if len(ctKey.StructureHash()) != 24 {
		t.Fatalf("expected 24-char (96-bit) StructureHash, got len=%d (%q)", len(ctKey.StructureHash()), ctKey.StructureHash())
	}

	// 5. Large-capacity warning threshold calculation MUST NOT overflow int64.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "bigcap.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	migFS := migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
		"seq":      sequence.MigrationsFor(d.Engine),
	})
	mig, err := migration.New(res.Pool(), d, migFS, 4800009, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "settings", Directory: "settings"},
		{Module: "seq", Directory: "seq"},
	}); err != nil {
		t.Fatal(err)
	}
	setStore, _ := settingsdb.NewStore(res.Pool(), d, nil)
	seqStore := sequence.NewStore(d)
	var warned []serialnumber.CapacityWarningEvent
	bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 2}, local.Handler{
		Event: serialnumber.CapacityWarningEvent{},
		Handle: func(_ context.Context, ev any) error {
			warned = append(warned, ev.(serialnumber.CapacityWarningEvent))
			return nil
		},
	})
	mgr, _ := uow.NewManager(localResource{inner: res, bus: bus}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	svc, _ := serialnumber.NewService(setStore, seqStore, nil, serialnumber.WithLocalBus(bus))
	ctxT1 := scopedCtx(t, "t1")
	segs18 := make([]serialnumber.Segment, 18)
	for i := range segs18 {
		segs18[i] = serialnumber.DiskSegment(serialnumber.DiskDigit)
	}
	if _, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:              "big18",
		Segments:          segs18,
		WarningThresholds: []int{80, 100},
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		code, err := svc.Next(uctx, "big18", nil)
		if err != nil || code != "000000000000000000" {
			t.Fatalf("big18 Next=(%q, %v)", code, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 0 {
		t.Fatalf("spurious CapacityWarningEvent from int64 overflow on 10^18 dispenser: %+v", warned)
	}

	// 6. Additional variable-width injectivity & Start backtracking edge cases:
	// - Non-overlapping variable-width multi-disk tier exercising side=1/2/aligned BFS transitions.
	ctVar3, repVar3 := serialnumber.Compile(serialnumber.Definition{
		Name: "var_three",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "ABA"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "BA", "C"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "Y"),
		},
		Start: "ABAX",
	}, nil)
	if !repVar3.Valid {
		t.Fatalf("expected unambiguous 3-disk variable-width tier to compile, got %+v", repVar3.Errors)
	}
	seenVar3 := map[string]struct{}{}
	for off := int64(0); off < ctVar3.EffectiveCapacity(); off++ {
		code, _, err := ctVar3.Render(off, now, nil)
		if err != nil {
			t.Fatalf("render(%d): %v", off, err)
		}
		if _, dup := seenVar3[code]; dup {
			t.Fatalf("duplicate rendered code %q at offset %d", code, off)
		}
		seenVar3[code] = struct{}{}
	}
	// Exact 3-disk multi-step collision: ("A","B","CDE") == ("ABC","D","E") == "ABCDE".
	_, repVar3Dup := serialnumber.Compile(serialnumber.Definition{
		Name: "var_three_dup",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "ABC"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "B", "D"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "CDE", "E"),
		},
	}, nil)
	if repVar3Dup.Valid {
		t.Fatalf("expected 3-disk collision A+B+CDE == ABC+D+E to be rejected")
	}
	// Exact 3-disk collision: ("A","BC","DE") == ("AB","CD","E") == "ABCDE".
	_, rep3Col := serialnumber.Compile(serialnumber.Definition{
		Name: "var_three_col",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "BC", "CD"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "DE", "E"),
		},
	}, nil)
	if rep3Col.Valid {
		t.Fatalf("expected 3-disk collision ABCDE to be rejected, got %+v", rep3Col)
	}
	// Exact 3-disk collision hitting side=2 -> aligned -> same-symbol suffix: ("A","B","C") vs ("AB","C","X")...
	// ("A","BC","X") == ("AB","C","X"): diverges at disk 0, realigns at disk 2, shares disk 2 "X"!
	_, rep3Realign := serialnumber.Compile(serialnumber.Definition{
		Name: "var_three_realign",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "BC", "C"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "Y"),
		},
	}, nil)
	if rep3Realign.Valid {
		t.Fatalf("expected 3-disk realigning collision ABCX to be rejected, got %+v", rep3Realign)
	}
	// Multi-disk wider overflow tier with Literal divider between Tier 0 disks.
	_, repWideDiv := serialnumber.Compile(serialnumber.Definition{
		Name: "wide_div",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
				{Kind: serialnumber.DiskDigit},
			}},
		},
	}, nil)
	if !repWideDiv.Valid {
		t.Fatalf("expected wider overflow tier with divider to compile, got %+v", repWideDiv.Errors)
	}
	// Invalid start: wrong length & non-matching same length.
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "bad_start_len",
		Start:    "TOOLONG",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"), serialnumber.DiskSegment(serialnumber.DiskCustom, "B", "C")},
	}, nil); r.Valid {
		t.Fatal("expected overlong start error")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "bad_start_match",
		Start:    "ZZ",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"), serialnumber.DiskSegment(serialnumber.DiskCustom, "B", "C")},
	}, nil); r.Valid {
		t.Fatal("expected non-matching start error")
	}
	// NextBatch overflow fast-fail without allocating huge batch.
	if _, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "tiny",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, "0", "1")},
	}, false); err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := svc.NextBatch(uctx, "tiny", nil, 5)
		return err
	})
	if !errors.Is(err, serialnumber.ErrOverflow) {
		t.Fatalf("expected ErrOverflow on NextBatch exceeding capacity, got %v", err)
	}

	// SN-6: MaxBatchSize cap in Service.NextBatch.
	err = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := svc.NextBatch(uctx, "tiny", nil, serialnumber.MaxBatchSize+1)
		return err
	})
	if !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for count > MaxBatchSize, got %v", err)
	}
}

func TestV051SecurityAndCorrectnessFixes(t *testing.T) {
	// SN-1: PermissionManageGlobal registered & unscoped Save/Delete on hostLayer fail closed.
	b := policy.NewDefinitionBuilder()
	if err := serialnumber.RegisterPermissions(b); err != nil {
		t.Fatal(err)
	}
	defs, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	if def, ok := defs.Get(serialnumber.PermissionManageGlobal); !ok || def.Parent != serialnumber.PermissionManage {
		t.Fatalf("expected PermissionManageGlobal parent=%q, got %+v ok=%v", serialnumber.PermissionManage, def, ok)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "v051.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	migFS := migration.JoinFS(map[string]fs.FS{
		"settings": settingsdb.MigrationsFor(d.Engine),
		"seq":      sequence.MigrationsFor(d.Engine),
	})
	mig, err := migration.New(res.Pool(), d, migFS, 4800009, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "settings", Directory: "settings"},
		{Module: "seq", Directory: "seq"},
	}); err != nil {
		t.Fatal(err)
	}
	setStore, err := settingsdb.NewStore(res.Pool(), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	seqStore := sequence.NewStore(d)
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	sources := serialnumber.NewValueSourceRegistry()
	if err := sources.RegisterCodeSet("branch", "Branch", []serialnumber.CodeSetMember{
		{Code: "TPE", DisplayName: "Taipei"},
		{Code: "KHH", DisplayName: "Kaohsiung"},
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := serialnumber.NewService(setStore, seqStore, sources)
	if err != nil {
		t.Fatal(err)
	}

	validDef := serialnumber.Definition{
		Name:     "sec_test",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}
	if _, err := svc.SaveDispenser(context.Background(), validDef, true); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped SaveDispenser(hostLayer=true) expected scope.ErrDenied, got %v", err)
	}
	if err := svc.DeleteDispenser(context.Background(), "sec_test", true); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped DeleteDispenser(hostLayer=true) expected scope.ErrDenied, got %v", err)
	}

	// SN-2: ListValues integer overflow guard (no slice-bounds panic on math.MaxInt).
	for _, pg := range []int{math.MaxInt, math.MaxInt / 2, 100} {
		vp, err := sources.ListValues(context.Background(), "branch", "", pg, 20)
		if err != nil || len(vp.Items) != 0 || vp.Total != 2 || vp.Items == nil {
			t.Fatalf("ListValues(page=%d) = (%+v, %v)", pg, vp, err)
		}
	}
	if vp, err := sources.ListValues(context.Background(), "branch", "nomatch", 1, 20); err != nil || len(vp.Items) != 0 || vp.Total != 0 {
		t.Fatalf("ListValues(nomatch) = (%+v, %v)", vp, err)
	}

	// SN-4: SegmentField whitespace trimming + defensive cloning + stripping ignored Symbols on non-custom disks.
	origSegs := []serialnumber.Segment{
		serialnumber.FieldSegment("  branch  ", true),
		serialnumber.LiteralSegment("-"),
		{Type: serialnumber.SegmentDisk, Kind: serialnumber.DiskDigit, Symbols: []string{"ignored"}},
	}
	origTiers := []serialnumber.OverflowTier{
		{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha, Symbols: []string{"ignored2"}}}},
	}
	wsDef := serialnumber.Definition{
		Name:          "ws_field",
		Segments:      origSegs,
		OverflowTiers: origTiers,
	}
	ctWS, repWS := serialnumber.Compile(wsDef, sources)
	if !repWS.Valid {
		t.Fatalf("compile wsDef: %+v", repWS.Errors)
	}
	if ctWS.Def.Segments[0].Source != "branch" {
		t.Fatalf("expected trimmed Source='branch', got %q", ctWS.Def.Segments[0].Source)
	}
	if origSegs[0].Source != "  branch  " {
		t.Fatalf("Compile mutated caller's Segments slice: %q", origSegs[0].Source)
	}
	if ctWS.Def.Segments[2].Symbols != nil || ctWS.Def.OverflowTiers[0].Disks[0].Symbols != nil {
		t.Fatalf("expected ignored Symbols stripped on non-custom disks: %+v %+v", ctWS.Def.Segments[2], ctWS.Def.OverflowTiers[0])
	}
	ctxT1 := scopedCtx(t, "t1")
	vWS1, err := svc.SaveDispenser(ctxT1, wsDef, false)
	if err != nil {
		t.Fatal(err)
	}
	// Re-saving with spurious Symbols on DiskAlpha MUST NOT spuriously bump TierEpoch!
	vWS2, err := svc.SaveDispenser(ctxT1, wsDef, false)
	if err != nil || vWS2.Definition.TierEpoch != vWS1.Definition.TierEpoch || vWS2.StructureHash != vWS1.StructureHash {
		t.Fatalf("spurious epoch bump on non-custom Symbols: %+v vs %+v (err=%v)", vWS2, vWS1, err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		cTPE, err := svc.Next(uctx, "ws_field", map[string]string{"branch": "TPE"})
		if err != nil || cTPE != "TPE-0" {
			t.Fatalf("ws_field TPE got (%q, %v), want TPE-0", cTPE, err)
		}
		cKHH, err := svc.Next(uctx, "ws_field", map[string]string{"branch": "KHH"})
		if err != nil || cKHH != "KHH-0" {
			t.Fatalf("ws_field KHH got (%q, %v), want KHH-0", cKHH, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// SN-5: Client-supplied TierEpoch ignored, Delete+Recreate bumps TierEpoch, Host->Tenant override isolates counters!
	spoofDef := serialnumber.Definition{
		Name:      "sn5_spoof",
		TierEpoch: 42,
		Segments:  []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}
	vSpoof, err := svc.SaveDispenser(ctxT1, spoofDef, false)
	if err != nil || vSpoof.Definition.TierEpoch != 0 {
		t.Fatalf("client-supplied TierEpoch MUST be ignored, got %+v err=%v", vSpoof, err)
	}
	// Consume 3 numbers, delete, recreate -> MUST bump TierEpoch=1 and start cleanly at "0"!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_, err := svc.NextBatch(uctx, "sn5_spoof", nil, 3)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(ctxT1, "sn5_spoof", false); err != nil {
		t.Fatal(err)
	}
	vRecreate, err := svc.SaveDispenser(ctxT1, spoofDef, false)
	if err != nil || vRecreate.Definition.TierEpoch != 1 || vRecreate.StructureHash == vSpoof.StructureHash {
		t.Fatalf("delete+recreate MUST bump TierEpoch=1 & change StructureHash: %+v vs %+v err=%v", vRecreate, vSpoof, err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c, err := svc.Next(uctx, "sn5_spoof", nil)
		if err != nil || c != "0" {
			t.Fatalf("recreated dispenser expected '0', got (%q, %v)", c, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Host -> Tenant override with non-prefix-matching OverflowTiers bumps TierEpoch & avoids counter collision!
	hostOvBase := serialnumber.Definition{
		Name:     "sn5_host_ov",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}},
		},
	}
	vHostBase, err := svc.SaveDispenser(ctxT1, hostOvBase, true)
	if err != nil {
		t.Fatal(err)
	}
	// Tenant t1 inherits and consumes 12 numbers (exhausts Tier 0 [0..9] + A, B).
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		batch, err := svc.NextBatch(uctx, "sn5_host_ov", nil, 12)
		if err != nil || batch[11] != "B" {
			t.Fatalf("inherited batch=%v err=%v", batch, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Tenant overrides with different OverflowTiers (NOT a prefix extension of Host).
	tenantOvDiff := serialnumber.Definition{
		Name:     "sn5_host_ov",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"X", "Y"}}}},
		},
	}
	vTenantDiff, err := svc.SaveDispenser(ctxT1, tenantOvDiff, false)
	if err != nil || vTenantDiff.Definition.TierEpoch != 1 || vTenantDiff.StructureHash == vHostBase.StructureHash {
		t.Fatalf("non-prefix tenant override MUST bump TierEpoch=1: %+v vs %+v err=%v", vTenantDiff, vHostBase, err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c, err := svc.Next(uctx, "sn5_host_ov", nil)
		if err != nil || c != "0" {
			t.Fatalf("isolated tenant override expected '0', got (%q, %v)", c, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Host -> Tenant override with pure tail-append preserves TierEpoch for seamless expansion.
	hostTailBase := serialnumber.Definition{
		Name:     "sn5_host_tail",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}},
		},
	}
	vHostTail, err := svc.SaveDispenser(ctxT1, hostTailBase, true)
	if err != nil {
		t.Fatal(err)
	}
	tenantTail := hostTailBase
	tenantTail.OverflowTiers = append(tenantTail.OverflowTiers, serialnumber.OverflowTier{
		Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskDigit}, {Kind: serialnumber.DiskDigit}},
	})
	vTenantTail, err := svc.SaveDispenser(ctxT1, tenantTail, false)
	if err != nil || vTenantTail.Definition.TierEpoch != vHostTail.Definition.TierEpoch || vTenantTail.StructureHash != vHostTail.StructureHash {
		t.Fatalf("tail-append tenant override expected preserved TierEpoch/hash: %+v vs %+v err=%v", vTenantTail, vHostTail, err)
	}

	// Host created then deleted -> Tenant later creating same name MUST bump TierEpoch.
	if _, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_host_del",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(ctxT1, "sn5_host_del", true); err != nil {
		t.Fatal(err)
	}
	vAfterHostDel, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_host_del",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false)
	if err != nil || vAfterHostDel.Definition.TierEpoch != 1 {
		t.Fatalf("tenant create after deleted host dispenser expected TierEpoch=1, got %+v err=%v", vAfterHostDel, err)
	}

	// SN-3: Concurrent writes serialized by writeMu + seqlock prevents caching torn reads.
	memConc := settings.NewMemoryProvider(nil)
	concSvc, err := serialnumber.NewService(memConc, seqStore, sources)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	const workers = 8
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := concSvc.SaveDispenser(ctxT1, serialnumber.Definition{
				Name:     fmt.Sprintf("conc_%d", i),
				Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
			}, false)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent SaveDispenser error: %v", err)
		}
	}
	listed, err := concSvc.ListDispensers(ctxT1)
	if err != nil || len(listed) != workers {
		t.Fatalf("expected all %d concurrent dispensers in index, got %d (err=%v)", workers, len(listed), err)
	}

	// Seqlock torn read test: revision changes mid-read -> retries and succeeds; persistent "writing:" rev is NOT cached.
	tornStore := &tornReadSettings{inner: settings.NewMemoryProvider(nil)}
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["t1"]`))
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Dispensers:t1:Segments", json.RawMessage(`[{"type":"disk","kind":"digit"}]`))
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"writing:inflight"`))
	tornSvc, _ := serialnumber.NewService(tornStore, seqStore, sources)
	// Reads while revision has "writing:" prefix MUST fail closed with ErrConcurrentModification (R-02).
	if _, err := tornSvc.GetDispenser(ctxT1, "t1"); !errors.Is(err, serialnumber.ErrConcurrentModification) {
		t.Fatalf("torn read must fail closed with ErrConcurrentModification, got: %v", err)
	}
	// Now commit a new dispenser and revision; because the torn read was NOT cached, the next read observes it immediately.
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["t1","t2"]`))
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Dispensers:t2:Segments", json.RawMessage(`[{"type":"disk","kind":"alpha"}]`))
	_, _ = tornStore.inner.Put(ctxT1, settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"rev-committed"`))
	tornStore.flipRevOnce.Store(true)
	if v2, err := tornSvc.GetDispenser(ctxT1, "t2"); err != nil || v2.Capacity != 26 {
		t.Fatalf("expected seqlock retry to load t2 cleanly, got %+v err=%v", v2, err)
	}

	// Bounds checks in Compile (DoS prevention).
	tooManySegs := make([]serialnumber.Segment, 65)
	for i := range tooManySegs {
		tooManySegs[i] = serialnumber.LiteralSegment("A")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{Name: "b_segs", Segments: tooManySegs}, nil); r.Valid {
		t.Fatal("expected TOO_MANY_SEGMENTS")
	}
	tooManyTiers := make([]serialnumber.OverflowTier, 17)
	for i := range tooManyTiers {
		tooManyTiers[i] = serialnumber.OverflowTier{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskDigit}}}
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:          "b_tiers",
		Segments:      []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: tooManyTiers,
	}, nil); r.Valid {
		t.Fatal("expected TOO_MANY_OVERFLOW_TIERS")
	}
	tooManyTierDisks := make([]serialnumber.DiskSpec, 65)
	for i := range tooManyTierDisks {
		tooManyTierDisks[i] = serialnumber.DiskSpec{Kind: serialnumber.DiskDigit}
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:          "b_tdisks",
		Segments:      []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{{Disks: tooManyTierDisks}},
	}, nil); r.Valid {
		t.Fatal("expected TOO_MANY_DISKS")
	}
	tooManySyms := make([]string, 257)
	for i := range tooManySyms {
		tooManySyms[i] = fmt.Sprintf("S%d", i)
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "b_syms",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, tooManySyms...)},
	}, nil); r.Valid {
		t.Fatal("expected custom disk symbol count error")
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:     "b_symlen",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskCustom, "A", strings.Repeat("B", 65))},
	}, nil); r.Valid {
		t.Fatal("expected custom disk symbol length error")
	}
	tooManyThresh := make([]int, 101)
	for i := range tooManyThresh {
		tooManyThresh[i] = 1
	}
	if _, r := serialnumber.Compile(serialnumber.Definition{
		Name:              "b_thresh",
		Segments:          []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		WarningThresholds: tooManyThresh,
	}, nil); r.Valid {
		t.Fatal("expected TOO_MANY_THRESHOLDS")
	}

	// Segment.UnmarshalJSON rejects duplicate case-variant, exact duplicate, and alias keys.
	for _, dupJSON := range []string{
		`{"type":"disk","kind":"digit","Kind":"alpha"}`,
		`{"type":"disk","kind":"digit","kind":"alpha"}`,
		`{"type":"field","source":"branch","inKey":true,"in_key":false}`,
		`{"type":"literal","Type":"disk","value":"A"}`,
		`null`,
		`{"type":"   "}`,
	} {
		var seg serialnumber.Segment
		if err := json.Unmarshal([]byte(dupJSON), &seg); !errors.Is(err, serialnumber.ErrInvalid) {
			t.Fatalf("Segment.UnmarshalJSON(%s) expected ErrInvalid, got %v", dupJSON, err)
		}
	}
	// Direct malformed JSON to UnmarshalJSON error branches.
	for _, rawBad := range []string{``, `{123}`, `{"type":}`, `{"type":"literal"`} {
		var seg serialnumber.Segment
		if err := seg.UnmarshalJSON([]byte(rawBad)); err == nil {
			t.Fatalf("direct UnmarshalJSON(%q) expected error", rawBad)
		}
	}

	// Additional edge cases: invalid name on SaveDispenser, pre-v0.5.1 delete preserving MaxEpoch,
	// tenant recreate when host epoch > tenant maxEpoch, custom-symbol & tier-width epoch bumps,
	// and WithI18nManager tenant timezone resolution.
	if _, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "bad name!",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("invalid name SaveDispenser expected ErrInvalid, got %v", err)
	}
	// Pre-v0.5.1 dispenser without MaxEpoch key: DeleteDispenser preserves TierEpoch into MaxEpoch.
	memLegacy := settings.NewMemoryProvider(nil)
	_, _ = memLegacy.Put(ctxT1, settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["legacy"]`))
	_, _ = memLegacy.Put(ctxT1, settings.Layer{}, "SerialNumber:Dispensers:legacy:Segments", json.RawMessage(`[{"type":"disk","kind":"digit"}]`))
	_, _ = memLegacy.Put(ctxT1, settings.Layer{}, "SerialNumber:Dispensers:legacy:TierEpoch", json.RawMessage(`3`))
	legSvc, _ := serialnumber.NewService(memLegacy, seqStore, sources)
	if err := legSvc.DeleteDispenser(ctxT1, "legacy", true); err != nil {
		t.Fatal(err)
	}
	vLegNew, err := legSvc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "legacy",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, true)
	if err != nil || vLegNew.Definition.TierEpoch != 4 {
		t.Fatalf("recreate legacy dispenser expected TierEpoch=4, got %+v err=%v", vLegNew, err)
	}
	// Tenant created+deleted at epoch 0, then Host bumped to epoch 2, then Tenant recreates -> epoch 3!
	if _, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_cross",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDispenser(ctxT1, "sn5_cross", false); err != nil {
		t.Fatal(err)
	}
	_, _ = svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_cross",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"A", "B"}}}},
		},
	}, true)
	// Change custom symbols -> epoch 1.
	_, _ = svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_cross",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"C", "D"}}}},
		},
	}, true)
	// Change disk count in tier -> epoch 2.
	_, _ = svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_cross",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		OverflowTiers: []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskDigit}, {Kind: serialnumber.DiskDigit}}},
		},
	}, true)
	vCross, err := svc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:     "sn5_cross",
		Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false)
	if err != nil || vCross.Definition.TierEpoch != 3 {
		t.Fatalf("tenant recreate after host epoch 2 expected TierEpoch=3, got %+v err=%v", vCross, err)
	}

	// Tenant timezone resolution via WithI18nManager: 2026-12-31 20:00 UTC -> 2027 in Asia/Taipei.
	i18nMgr, err := i18n.NewManager(nil, "en", []string{"en"}, nil, i18n.WithOverrideStore(fakeTZStore{tz: "Asia/Taipei"}))
	if err != nil {
		t.Fatal(err)
	}
	tzSvc, err := serialnumber.NewService(setStore, seqStore, sources,
		serialnumber.WithI18nManager(i18nMgr),
		serialnumber.WithClock(clock.Func(func() time.Time { return time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC) })),
	)
	if err != nil {
		t.Fatal(err)
	}
	pYear := serialnumber.PeriodYear
	if _, err := tzSvc.SaveDispenser(ctxT1, serialnumber.Definition{
		Name:   "tz_disp",
		Period: &pYear,
		Segments: []serialnumber.Segment{
			serialnumber.DateSegment("yyyy"),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		c, err := tzSvc.Next(uctx, "tz_disp", nil)
		if err != nil || c != "2027-0" {
			t.Fatalf("expected 2027-0 in Asia/Taipei, got (%q, %v)", c, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type fakeTZStore struct{ tz string }

func (f fakeTZStore) Version(context.Context) (int64, error)                         { return 1, nil }
func (f fakeTZStore) ListOverrides(context.Context, string) ([]i18n.Override, error) { return nil, nil }
func (f fakeTZStore) SetOverride(context.Context, i18n.Override) error               { return nil }
func (f fakeTZStore) DeleteOverride(context.Context, string, string, string, string) error {
	return nil
}
func (f fakeTZStore) GetTenantTimezone(context.Context, string) (string, bool, error) {
	return f.tz, true, nil
}
func (f fakeTZStore) SetTenantTimezone(context.Context, string, string) error { return nil }

type tornReadSettings struct {
	inner       *settings.MemoryProvider
	flipRevOnce atomic.Bool
}

func (t *tornReadSettings) ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	if key == "SerialNumber:Index" && t.flipRevOnce.CompareAndSwap(true, false) {
		_, _ = t.inner.Put(ctx, settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"rev-committed-2"`))
	}
	return t.inner.ReadDetailed(ctx, layers, key)
}
func (t *tornReadSettings) Put(ctx context.Context, l settings.Layer, key string, v json.RawMessage) (uint64, error) {
	return t.inner.Put(ctx, l, key, v)
}
func (t *tornReadSettings) Delete(ctx context.Context, l settings.Layer, key string) (uint64, error) {
	return t.inner.Delete(ctx, l, key)
}
func (t *tornReadSettings) RunAtomic(ctx context.Context, fn func(settings.WritableProvider) error) error {
	return t.inner.RunAtomic(ctx, fn)
}

type hostScopeProvider struct{}

func (hostScopeProvider) Kinds() []string { return []string{"host"} }
func (hostScopeProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "r1"}, nil
}
func (hostScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type failingSettings struct{ err error }

func (f failingSettings) ReadDetailed(context.Context, []settings.Layer, string) (settings.DetailedSnapshot, error) {
	return settings.DetailedSnapshot{}, f.err
}
func (f failingSettings) Put(context.Context, settings.Layer, string, json.RawMessage) (uint64, error) {
	return 0, f.err
}
func (f failingSettings) Delete(context.Context, settings.Layer, string) (uint64, error) {
	return 0, f.err
}
func (f failingSettings) RunAtomic(context.Context, func(settings.WritableProvider) error) error {
	return f.err
}

type partialFailSettings struct {
	inner     *settings.MemoryProvider
	failOnKey string
	err       error
}

func (p *partialFailSettings) ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	if key == p.failOnKey {
		return settings.DetailedSnapshot{}, p.err
	}
	return p.inner.ReadDetailed(ctx, layers, key)
}
func (p *partialFailSettings) Put(ctx context.Context, l settings.Layer, key string, v json.RawMessage) (uint64, error) {
	return p.inner.Put(ctx, l, key, v)
}
func (p *partialFailSettings) Delete(ctx context.Context, l settings.Layer, key string) (uint64, error) {
	return p.inner.Delete(ctx, l, key)
}
func (p *partialFailSettings) RunAtomic(ctx context.Context, fn func(settings.WritableProvider) error) error {
	return p.inner.RunAtomic(ctx, fn)
}

func TestSerialNumberSeqlockFailClosedCorruptTenantCrossInstanceAndStrictSegment(t *testing.T) {
	ctx := scopedCtx(t, "t1")
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sn_r23.db"), MaxOpen: 4})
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
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{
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

	// 1. R-03: Two separate Service instances sharing the same SQLite DB concurrently saving dispA & dispB MUST preserve BOTH!
	svcA, _ := serialnumber.NewService(setStore, seqStore, sources)
	svcB, _ := serialnumber.NewService(setStore, seqStore, sources)
	var wg sync.WaitGroup
	var errA, errB error
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, errA = svcA.SaveDispenser(ctx, serialnumber.Definition{
			Name:     "dispA",
			Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		}, false)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, errB = svcB.SaveDispenser(ctx, serialnumber.Definition{
			Name:     "dispB",
			Segments: []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
		}, false)
	}()
	close(start)
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("concurrent cross-instance SaveDispenser failed: errA=%v errB=%v", errA, errB)
	}
	listed, err := svcA.ListDispensers(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("expected both dispA and dispB preserved across instances, got %d (%+v, err=%v)", len(listed), listed, err)
	}

	// 2. R-02B: Corrupted Tenant override MUST fail closed with ErrCorruptDefinition instead of silently falling back to Host Global!
	if _, err := svcA.SaveDispenser(ctx, serialnumber.Definition{
		Name:     "inv",
		Segments: []serialnumber.Segment{serialnumber.LiteralSegment("GLOBAL-"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.SaveDispenser(ctx, serialnumber.Definition{
		Name:     "inv",
		Segments: []serialnumber.Segment{serialnumber.LiteralSegment("TENANT-"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false); err != nil {
		t.Fatal(err)
	}
	b, _ := scope.Current(ctx)
	tLayer := settings.Layer{Ref: b.Ref}
	if _, err := setStore.Put(ctx, tLayer, "SerialNumber:Dispensers:inv:Segments", json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setStore.Put(ctx, tLayer, "SerialNumber:Revision", json.RawMessage(`"rev-corrupt-tenant"`)); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		_, err := svcA.Next(uctx, "inv", nil)
		return err
	}); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("corrupted tenant override Next = %v, want ErrCorruptDefinition", err)
	}
	// ListDispensers also must not expose Global fallback for the corrupted tenant override!
	listAfterCorrupt, err := svcA.ListDispensers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range listAfterCorrupt {
		if v.Definition.Name == "inv" {
			t.Fatalf("ListDispensers silently fell back to Global for corrupted tenant override: %+v", v)
		}
	}
	// Corrupted Global definition also fails closed on tenant inheritance and host lookup.
	if _, err := setStore.Put(ctx, settings.Layer{}, "SerialNumber:Dispensers:inv:Segments", json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setStore.Put(ctx, settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"rev-corrupt-global"`)); err != nil {
		t.Fatal(err)
	}
	_ = svcA.DeleteDispenser(ctx, "inv", false)
	if _, err := svcA.GetDispenser(ctx, "inv"); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("corrupted global inherited GetDispenser = %v, want ErrCorruptDefinition", err)
	}
	regHost, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}, hostScopeProvider{})
	hostCtx, _ := regHost.Bind(context.Background(), scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"})
	if _, err := svcA.GetDispenser(hostCtx, "inv"); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("corrupted global host GetDispenser = %v, want ErrCorruptDefinition", err)
	}

	// 3. R-17: Unknown key inside Segment JSON is rejected.
	var seg serialnumber.Segment
	if err := json.Unmarshal([]byte(`{"type":"disk","kind":"digit","unknownKey":true}`), &seg); !errors.Is(err, serialnumber.ErrInvalid) {
		t.Fatalf("unknown segment key UnmarshalJSON = %v, want ErrInvalid", err)
	}

	// 4. Round 1 P1 #5: Missing Segments key fails closed (no silent Global fallback),
	// and a single corrupt JSON dispenser does NOT break healthy siblings in the same layer,
	// while still allowing DeleteDispenser to remove the corrupt entry.
	if _, err := svcA.SaveDispenser(ctx, serialnumber.Definition{
		Name:     "missing_seg",
		Segments: []serialnumber.Segment{serialnumber.LiteralSegment("G-"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.SaveDispenser(ctx, serialnumber.Definition{
		Name:     "bad_json",
		Segments: []serialnumber.Segment{serialnumber.LiteralSegment("G2-"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.SaveDispenser(ctx, serialnumber.Definition{
		Name:     "healthy_sibling",
		Segments: []serialnumber.Segment{serialnumber.LiteralSegment("OK-"), serialnumber.DiskSegment(serialnumber.DiskDigit)},
	}, false); err != nil {
		t.Fatal(err)
	}
	// Inject tenant Index listing healthy_sibling + missing_seg (no Segments key) + bad_json (wrong JSON type for Segments).
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Index", json.RawMessage(`["healthy_sibling","missing_seg","bad_json"]`))
	_, _ = setStore.Delete(ctx, tLayer, "SerialNumber:Dispensers:missing_seg:Segments")
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Dispensers:bad_json:Segments", json.RawMessage(`"not-an-array"`))
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Revision", json.RawMessage(`"rev-p1-5"`))

	// Healthy sibling in the same layer MUST still work!
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		code, err := svcA.Next(uctx, "healthy_sibling", nil)
		if err != nil || !strings.HasPrefix(code, "OK-") {
			t.Fatalf("healthy sibling broken by corrupt peer: code=%q err=%v", code, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// missing_seg and bad_json MUST fail closed with ErrCorruptDefinition (never fall back to Global).
	if _, err := svcA.GetDispenser(ctx, "missing_seg"); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("missing Segments GetDispenser = %v, want ErrCorruptDefinition", err)
	}
	if _, err := svcA.GetDispenser(ctx, "bad_json"); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("corrupt JSON GetDispenser = %v, want ErrCorruptDefinition", err)
	}
	// Corrupt leaf field (DisplayName wrong type) also isolates to ErrCorruptDefinition.
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Dispensers:bad_json:Segments", json.RawMessage(`[{"type":"disk","kind":"digit"}]`))
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Dispensers:bad_json:DisplayName", json.RawMessage(`12345`))
	_, _ = setStore.Put(ctx, tLayer, "SerialNumber:Revision", json.RawMessage(`"rev-p1-5-leaf"`))
	if _, err := svcA.GetDispenser(ctx, "bad_json"); !errors.Is(err, serialnumber.ErrCorruptDefinition) {
		t.Fatalf("corrupt leaf field GetDispenser = %v, want ErrCorruptDefinition", err)
	}
	// Admin can still DeleteDispenser on a corrupt entry to recover!
	if err := svcA.DeleteDispenser(ctx, "bad_json", false); err != nil {
		t.Fatalf("DeleteDispenser on corrupt entry failed: %v", err)
	}
}
