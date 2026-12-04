package serialnumber_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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
	mig, err := migration.New(res.Pool(), d, migFS, 4800002, 5000000)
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
		serialnumber.WithClock(func() time.Time { return fixedNow }),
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
