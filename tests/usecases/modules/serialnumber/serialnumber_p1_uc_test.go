package serialnumber_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SetupSNWithBus(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, handlers ...local.Handler) (*serialnumber.Service, *serialnumber.ValueSourceRegistry, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
	)
	setStore, err := settingsdb.NewStore(env.DB, env.Dialect, nil)
	if err != nil {
		t.Fatalf("settingsdb.NewStore: %v", err)
	}
	counter := sequence.NewStore(env.Dialect)
	sources := serialnumber.NewValueSourceRegistry()
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 4}, handlers...)
	if err != nil {
		t.Fatalf("local.NewBus: %v", err)
	}
	res := &eventsdb.Resource{Base: env.Resource, Local: bus}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	svc, err := serialnumber.NewService(setStore, counter, sources,
		serialnumber.WithClock(clk.Now),
		serialnumber.WithLocalBus(bus),
	)
	if err != nil {
		t.Fatalf("serialnumber.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return svc, sources, mgr, actors
}

func TestUC_SN_06_CapacityWarningEventEmittedOncePerThresholdInTx(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewClock(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
		var warnings []serialnumber.CapacityWarningEvent
		svc, _, mgr, actors := p1SetupSNWithBus(t, env, clk, local.Handler{
			Event: serialnumber.CapacityWarningEvent{},
			Handle: func(_ context.Context, ev any) error {
				warnings = append(warnings, ev.(serialnumber.CapacityWarningEvent))
				return nil
			},
		})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		def := serialnumber.Definition{
			Name: "warn-cap",
			Segments: []serialnumber.Segment{
				serialnumber.LiteralSegment("W-"),
				serialnumber.DiskSegment(serialnumber.DiskDigit), // capacity 10 (0..9)
			},
			WarningThresholds: []int{50, 80},
		}
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := svc.SaveDispenser(work, def, false)
			return err
		}); err != nil {
			t.Fatalf("SaveDispenser: %v", err)
		}

		t.Run("happy-crossing-threshold-emits-once-in-tx-and-not-reemitted-above", func(t *testing.T) {
			warnings = nil
			// Allocate 6: used goes 0 -> 6, crossing 50% (5).
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.NextBatch(work, "warn-cap", nil, 6)
				return err
			}); err != nil {
				t.Fatalf("NextBatch(6): %v", err)
			}
			if len(warnings) != 1 || warnings[0].Percent != 50 || warnings[0].Used != 6 || warnings[0].EffectiveCapacity != 10 || warnings[0].Dispenser != "warn-cap" {
				t.Fatalf("warnings after 6 = %+v, want single 50%% warning", warnings)
			}

			// Allocate 1 more (6 -> 7): already past 50%, not yet 80% -> 0 new warnings!
			warnings = nil
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.Next(work, "warn-cap", nil)
				return err
			}); err != nil {
				t.Fatalf("Next(7): %v", err)
			}
			if len(warnings) != 0 {
				t.Fatalf("expected 0 warnings for 6->7, got %+v", warnings)
			}

			// Allocate 2 more (7 -> 9): crosses 80% (8) -> 1 warning for 80%!
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.NextBatch(work, "warn-cap", nil, 2)
				return err
			}); err != nil {
				t.Fatalf("NextBatch(2): %v", err)
			}
			if len(warnings) != 1 || warnings[0].Percent != 80 || warnings[0].Used != 9 {
				t.Fatalf("warnings after 9 = %+v, want single 80%% warning", warnings)
			}
		})

		t.Run("negative-invalid-warning-thresholds-and-overflow-do-not-emit", func(t *testing.T) {
			badZero := def
			badZero.Name = "bad-thresh-0"
			badZero.WarningThresholds = []int{0}
			if _, err := svc.SaveDispenser(alphaCtx, badZero, false); !errors.Is(err, serialnumber.ErrInvalid) {
				t.Fatalf("threshold 0 err = %v, want ErrInvalid", err)
			}
			badDup := def
			badDup.Name = "bad-thresh-dup"
			badDup.WarningThresholds = []int{50, 50}
			if _, err := svc.SaveDispenser(alphaCtx, badDup, false); !errors.Is(err, serialnumber.ErrInvalid) {
				t.Fatalf("duplicate threshold err = %v, want ErrInvalid", err)
			}

			// Overflowing remaining capacity must return ErrOverflow without emitting warning.
			warnings = nil
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.NextBatch(work, "warn-cap", nil, 5)
				return err
			})
			if !errors.Is(err, serialnumber.ErrOverflow) {
				t.Fatalf("overflow NextBatch err = %v, want ErrOverflow", err)
			}
			if len(warnings) != 0 {
				t.Fatalf("overflow emitted unexpected warning: %+v", warnings)
			}
		})

		t.Run("boundary-single-batch-crossing-multiple-thresholds-emits-each-once", func(t *testing.T) {
			warnings = nil
			multi := serialnumber.Definition{
				Name: "multi-warn",
				Segments: []serialnumber.Segment{
					serialnumber.LiteralSegment("M-"),
					serialnumber.DiskSegment(serialnumber.DiskDigit), // capacity 10
				},
				WarningThresholds: []int{30, 70},
			}
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := svc.SaveDispenser(work, multi, false); err != nil {
					return err
				}
				_, err := svc.NextBatch(work, "multi-warn", nil, 8) // 0 -> 8 crosses 30% (3) and 70% (7)
				return err
			}); err != nil {
				t.Fatalf("multi-warn NextBatch(8): %v", err)
			}
			if len(warnings) != 2 || warnings[0].Percent != 30 || warnings[1].Percent != 70 {
				t.Fatalf("warnings = %+v, want [30%%, 70%%]", warnings)
			}
		})
	})
}

func TestUC_SN_10_HTTPSourceValuesPaginationAndOverflowGuard(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sn_10")
	clk := ucharness.NewDefaultClock()
	svc, sources, _, actors := p1SetupSNWithBus(t, env, clk)

	members := make([]serialnumber.CodeSetMember, 25)
	for i := range members {
		code := fmt.Sprintf("B%02d", i+1)
		members[i] = serialnumber.CodeSetMember{Code: code, DisplayName: "Branch " + code}
	}
	if err := sources.RegisterCodeSet("branch", "Branch", members); err != nil {
		t.Fatalf("RegisterCodeSet: %v", err)
	}

	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(serialnumber.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: serialnumber.PermissionRead, Decision: policy.Allow,
	})

	h, err := snhttp.NewHandler(svc, authz)
	if err != nil {
		t.Fatalf("snhttp.NewHandler: %v", err)
	}

	call := func(ctx context.Context, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("happy-catalog-and-source-values-pagination-and-query", func(t *testing.T) {
		recCat := call(alphaCtx, "/serial-numbers/catalog")
		if recCat.Code != http.StatusOK {
			t.Fatalf("catalog status=%d (%s)", recCat.Code, recCat.Body.String())
		}
		var cat serialnumber.Catalog
		if err := json.Unmarshal(recCat.Body.Bytes(), &cat); err != nil {
			t.Fatalf("unmarshal catalog: %v", err)
		}
		if len(cat.Sources) != 1 || cat.Sources[0].Name != "branch" {
			t.Fatalf("catalog sources = %+v, want [branch]", cat.Sources)
		}

		recPage := call(alphaCtx, "/serial-numbers/sources/branch/values?page=2&page_size=10")
		if recPage.Code != http.StatusOK {
			t.Fatalf("values page 2 status=%d (%s)", recPage.Code, recPage.Body.String())
		}
		var vp serialnumber.ValuePage
		_ = json.Unmarshal(recPage.Body.Bytes(), &vp)
		if vp.Total != 25 || vp.Page != 2 || vp.PageSize != 10 || len(vp.Items) != 10 || vp.Items[0].Key != "B11" {
			t.Fatalf("page 2 mismatch: %+v", vp)
		}

		recQuery := call(alphaCtx, "/serial-numbers/sources/branch/values?q=B2&page=1&page_size=50")
		if recQuery.Code != http.StatusOK {
			t.Fatalf("values query status=%d (%s)", recQuery.Code, recQuery.Body.String())
		}
		var qp serialnumber.ValuePage
		_ = json.Unmarshal(recQuery.Body.Bytes(), &qp)
		// Matches B20..B25 (6 items)
		if qp.Total != 6 || len(qp.Items) != 6 {
			t.Fatalf("query B2 mismatch: %+v", qp)
		}
	})

	t.Run("negative-pagination-overflow-and-invalid-params-blocked", func(t *testing.T) {
		for _, path := range []string{
			"/serial-numbers/sources/branch/values?page_size=101",
			"/serial-numbers/sources/branch/values?page=0",
			"/serial-numbers/sources/branch/values?page=-1",
			"/serial-numbers/sources/branch/values?page_size=0",
			"/serial-numbers/sources/branch/values?page=abc",
		} {
			rec := call(alphaCtx, path)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("GET %s status=%d, want 400 (%s)", path, rec.Code, rec.Body.String())
			}
		}
		if rec := call(alphaCtx, "/serial-numbers/sources/unknown/values"); rec.Code != http.StatusNotFound {
			t.Fatalf("unknown source status=%d, want 404", rec.Code)
		}
	})

	t.Run("boundary-page-beyond-total-empty-and-max-page-size-100-allowed", func(t *testing.T) {
		recBeyond := call(alphaCtx, "/serial-numbers/sources/branch/values?page=99&page_size=10")
		if recBeyond.Code != http.StatusOK {
			t.Fatalf("beyond page status=%d (%s)", recBeyond.Code, recBeyond.Body.String())
		}
		var beyond serialnumber.ValuePage
		_ = json.Unmarshal(recBeyond.Body.Bytes(), &beyond)
		if beyond.Total != 25 || len(beyond.Items) != 0 {
			t.Fatalf("beyond page mismatch: %+v", beyond)
		}

		recMax := call(alphaCtx, "/serial-numbers/sources/branch/values?page=1&page_size=100")
		if recMax.Code != http.StatusOK {
			t.Fatalf("max page_size=100 status=%d (%s)", recMax.Code, recMax.Body.String())
		}
		var maxPage serialnumber.ValuePage
		_ = json.Unmarshal(recMax.Body.Bytes(), &maxPage)
		if len(maxPage.Items) != 25 {
			t.Fatalf("page_size=100 items=%d, want 25", len(maxPage.Items))
		}
	})
}

func TestUC_SN_11_StartValueBacktrackingResolution(t *testing.T) {
	sources := serialnumber.NewValueSourceRegistry()

	t.Run("happy-start-backtracking-resolves-variable-width-custom-disks", func(t *testing.T) {
		// Disk 0: ["A", "AB"], Disk 1: ["X", "YY"].
		// Start "ABX" requires backtracking past prefix "A" (since "BX" is not in Disk 1)
		// to resolve ("AB", "X") at raw offset 2, leaving EffectiveCapacity = 4 - 2 = 2.
		def := serialnumber.Definition{
			Name: "bt-start",
			Segments: []serialnumber.Segment{
				serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
				serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "YY"),
			},
			Start: "ABX",
		}
		ct, rep := serialnumber.Compile(def, sources)
		if !rep.Valid {
			t.Fatalf("Compile invalid: %+v", rep)
		}
		if rep.Capacity != 4 || rep.EffectiveCapacity != 2 {
			t.Fatalf("capacities = (%d, %d), want (4, 2)", rep.Capacity, rep.EffectiveCapacity)
		}
		c0, _, err := ct.Render(0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
		if err != nil || c0 != "ABX" {
			t.Fatalf("Render(0) = (%q, %v), want ABX", c0, err)
		}
		c1, _, err := ct.Render(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
		if err != nil || c1 != "ABYY" {
			t.Fatalf("Render(1) = (%q, %v), want ABYY", c1, err)
		}
	})

	t.Run("negative-unmatchable-or-out-of-range-start-rejected", func(t *testing.T) {
		for _, badStart := range []string{"AZZ", "A", "ABYYZ", "BAX"} {
			def := serialnumber.Definition{
				Name: "bt-bad",
				Segments: []serialnumber.Segment{
					serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
					serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "YY"),
				},
				Start: badStart,
			}
			_, rep := serialnumber.Compile(def, sources)
			if rep.Valid || len(rep.Errors) == 0 || !strings.Contains(rep.Errors[0].Code, "START") {
				t.Fatalf("Start=%q expected INVALID_START, got %+v", badStart, rep)
			}
		}
	})

	t.Run("boundary-start-at-final-offset-leaves-capacity-1", func(t *testing.T) {
		def := serialnumber.Definition{
			Name: "bt-last",
			Segments: []serialnumber.Segment{
				serialnumber.DiskSegment(serialnumber.DiskCustom, "A", "AB"),
				serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "YY"),
			},
			Start: "ABYY",
		}
		ct, rep := serialnumber.Compile(def, sources)
		if !rep.Valid || rep.EffectiveCapacity != 1 {
			t.Fatalf("Start=ABYY report = %+v, want Valid=true EffectiveCapacity=1", rep)
		}
		last, _, err := ct.Render(0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
		if err != nil || last != "ABYY" {
			t.Fatalf("Render(0) = (%q, %v), want ABYY", last, err)
		}
		if _, _, err := ct.Render(1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil); !errors.Is(err, serialnumber.ErrOverflow) {
			t.Fatalf("Render(1) err = %v, want ErrOverflow", err)
		}
	})
}
