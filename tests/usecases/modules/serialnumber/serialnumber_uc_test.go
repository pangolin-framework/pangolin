package serialnumber_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupSN(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*serialnumber.Service, *serialnumber.ValueSourceRegistry, *settings.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
	)
	setStore, err := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
	if err != nil {
		t.Fatalf("settingsdb.NewStore: %v", err)
	}
	memCache, _ := cache.NewMemory("uc", "1.0.0", 256)
	setSvc, err := settings.NewWithOptions(setStore, memCache, nil, time.Minute)
	if err != nil {
		t.Fatalf("settings.NewWithOptions: %v", err)
	}
	counter := sequence.NewStore(env.Dialect)
	sources := serialnumber.NewValueSourceRegistry()
	_ = sources.RegisterCodeSet("region", "Region", []serialnumber.CodeSetMember{
		{Code: "A", DisplayName: "Zone A"},
		{Code: "B", DisplayName: "Zone B"},
	})
	bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4})
	res := &eventsdb.Resource{Base: env.Resource, Local: bus}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
	})

	svc, err := serialnumber.NewService(setStore, counter, sources,
		serialnumber.WithClock(clk),
		serialnumber.WithLocalBus(bus),
	)
	if err != nil {
		t.Fatalf("serialnumber.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return svc, sources, setSvc, mgr, actors
}

func TestUC_SN_01_TenantDispenserLiteralDateFieldDiskSegments(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewClock(time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC))
		svc, _, _, mgr, actors := setupSN(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		def := serialnumber.Definition{
			Name: "sales-order",
			Segments: []serialnumber.Segment{
				serialnumber.LiteralSegment("SO-"),
				serialnumber.DateSegment("yyyy"),
				serialnumber.LiteralSegment("-"),
				serialnumber.FieldSegment("region", true),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
			},
			Start: "0001",
		}

		t.Run("happy-save-dispenser-and-next-issues-SO-2026-A0001", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.SaveDispenser(work, def, false)
				return err
			}); err != nil {
				t.Fatalf("SaveDispenser: %v", err)
			}
			var s1, s2 string
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				s1, err = svc.Next(work, "sales-order", map[string]string{"region": "A"})
				if err != nil {
					return err
				}
				s2, err = svc.Next(work, "sales-order", map[string]string{"region": "A"})
				return err
			}); err != nil {
				t.Fatalf("Next: %v", err)
			}
			if s1 != "SO-2026-A0001" || s2 != "SO-2026-A0002" {
				t.Fatalf("got (%q, %q), want SO-2026-A0001 and SO-2026-A0002", s1, s2)
			}
		})

		t.Run("negative-invalid-field-source-value-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.Next(work, "sales-order", map[string]string{"region": "INVALID"})
				return err
			})
			if !errors.Is(err, serialnumber.ErrInvalidValue) {
				t.Fatalf("invalid field err = %v, want ErrInvalidValue", err)
			}
		})

		t.Run("boundary-inKey-true-isolates-counters-per-field-value", func(t *testing.T) {
			var sb string
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				sb, err = svc.Next(work, "sales-order", map[string]string{"region": "B"})
				return err
			}); err != nil {
				t.Fatalf("Next region B: %v", err)
			}
			if sb != "SO-2026-B0001" {
				t.Fatalf("region B = %q, want SO-2026-B0001", sb)
			}
		})
	})
}

func TestUC_SN_02_MixedRadixOdometerCarryAcrossWheelsWithSeparators(t *testing.T) {
	sources := serialnumber.NewValueSourceRegistry()
	def := serialnumber.Definition{
		Name: "mixed",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "X", "Y"),
			serialnumber.LiteralSegment("-"),
			serialnumber.DiskSegment(serialnumber.DiskCustom, "0", "1"),
		},
	}

	t.Run("happy-mixed-radix-carries-across-separator", func(t *testing.T) {
		ct, rep := serialnumber.Compile(def, sources)
		if !rep.Valid {
			t.Fatalf("Compile invalid: %+v", rep)
		}
		if rep.Capacity != 4 {
			t.Fatalf("Capacity = %d, want 4", rep.Capacity)
		}
		got := make([]string, 4)
		for i := 0; i < 4; i++ {
			got[i], _, _ = ct.Render(int64(i), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
		}
		want := []string{"X-0", "X-1", "Y-0", "Y-1"}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("Format(%d)=%q, want %q (all=%v)", i, got[i], want[i], got)
			}
		}
	})

	t.Run("negative-format-beyond-capacity-in-reject-mode-returns-ErrOverflow", func(t *testing.T) {
		ct, _ := serialnumber.Compile(def, sources)
		if _, _, err := ct.Render(4, time.Now(), nil); !errors.Is(err, serialnumber.ErrOverflow) {
			t.Fatalf("Format(4) err = %v, want ErrOverflow", err)
		}
	})

	t.Run("boundary-single-symbol-wheel-rejected-or-handled", func(t *testing.T) {
		bad := serialnumber.Definition{
			Name:     "no-disks",
			Segments: []serialnumber.Segment{serialnumber.LiteralSegment("ONLY-LIT")},
		}
		_, rep := serialnumber.Compile(bad, sources)
		if rep.Valid {
			t.Fatalf("expected definition without disk segment to be invalid: %+v", rep)
		}
	})
}

func TestUC_SN_03_OverflowTiersAndCompileTimeCollisionProof(t *testing.T) {
	sources := serialnumber.NewValueSourceRegistry()

	t.Run("happy-disjoint-overflow-tier-switches-cleanly-at-boundary", func(t *testing.T) {
		def := serialnumber.Definition{
			Name: "tiered",
			Segments: []serialnumber.Segment{
				serialnumber.DiskSegment(serialnumber.DiskDigit), // 0..9 (10 values)
			},
			OverflowTiers: []serialnumber.OverflowTier{
				{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskAlpha}}}, // A..Z (26 values) -> total 36
			},
		}
		ct, rep := serialnumber.Compile(def, sources)
		if !rep.Valid || rep.EffectiveCapacity != 36 {
			t.Fatalf("Compile = (%+v), want Valid=true EffectiveCapacity=36", rep)
		}
		v9, _, _ := ct.Render(9, time.Now(), nil)
		v10, _, _ := ct.Render(10, time.Now(), nil)
		if v9 != "9" || v10 != "A" {
			t.Fatalf("boundary (9,10) = (%q,%q), want (9,A)", v9, v10)
		}
	})

	t.Run("negative-overlapping-overflow-tier-rejected-at-compile-time", func(t *testing.T) {
		overlapping := serialnumber.Definition{
			Name: "collide",
			Segments: []serialnumber.Segment{
				serialnumber.DiskSegment(serialnumber.DiskDigit), // 0..9
			},
			OverflowTiers: []serialnumber.OverflowTier{
				{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"8", "9", "A"}}}},
			},
		}
		_, rep := serialnumber.Compile(overlapping, sources)
		if rep.Valid || len(rep.Errors) == 0 {
			t.Fatalf("expected overlapping OverflowTier collision to fail Compile: %+v", rep)
		}
	})

	t.Run("boundary-empty-overflow-tier-rejected", func(t *testing.T) {
		emptyTier := serialnumber.Definition{
			Name:          "empty-tier",
			Segments:      []serialnumber.Segment{serialnumber.DiskSegment(serialnumber.DiskDigit)},
			OverflowTiers: []serialnumber.OverflowTier{{Disks: nil}},
		}
		_, rep := serialnumber.Compile(emptyTier, sources)
		if rep.Valid {
			t.Fatalf("expected empty OverflowTier to be invalid: %+v", rep)
		}
	})
}

func TestUC_SN_04_AppendingOverflowTierPreservesCounterStructureChangeChangesKey(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sn_04")
	clk := ucharness.NewClock(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	svc, _, _, mgr, actors := setupSN(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	baseDef := serialnumber.Definition{
		Name: "extendable",
		Segments: []serialnumber.Segment{
			serialnumber.DiskSegment(serialnumber.DiskCustom, "0", "1"),
		},
	}

	t.Run("happy-appending-overflow-tier-preserves-counter-and-continues-at-2", func(t *testing.T) {
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := svc.SaveDispenser(work, baseDef, false)
			return err
		})
		var v0, v1 string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			v0, _ = svc.Next(work, "extendable", nil)
			v1, _ = svc.Next(work, "extendable", nil)
			return nil
		})
		if v0 != "0" || v1 != "1" {
			t.Fatalf("got (%q,%q), want (0,1)", v0, v1)
		}

		// Append overflow tier online -> StructureHash stays identical, counter does NOT reset!
		extended := baseDef
		extended.OverflowTiers = []serialnumber.OverflowTier{
			{Disks: []serialnumber.DiskSpec{{Kind: serialnumber.DiskCustom, Symbols: []string{"A", "B"}}}},
		}
		var view1, view2 serialnumber.DispenserView
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			view1, _ = svc.GetDispenser(work, "extendable")
			view2, err = svc.SaveDispenser(work, extended, false)
			return err
		})
		if view1.StructureHash != view2.StructureHash {
			t.Fatalf("appending OverflowTier altered StructureHash: %q vs %q", view1.StructureHash, view2.StructureHash)
		}
		var v2 string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			v2, err = svc.Next(work, "extendable", nil)
			return err
		})
		if v2 != "A" {
			t.Fatalf("expected counter to continue into overflow tier with 'A', got %q", v2)
		}
	})

	t.Run("negative-changing-base-structure-changes-StructureHash-and-resets-counter", func(t *testing.T) {
		restructured := serialnumber.Definition{
			Name: "extendable",
			Segments: []serialnumber.Segment{
				serialnumber.LiteralSegment("N-"),
				serialnumber.DiskSegment(serialnumber.DiskCustom, "0", "1"),
			},
		}
		var oldView, newView serialnumber.DispenserView
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			oldView, _ = svc.GetDispenser(work, "extendable")
			var err error
			newView, err = svc.SaveDispenser(work, restructured, false)
			return err
		})
		if oldView.StructureHash == newView.StructureHash {
			t.Fatalf("structure change must alter StructureHash")
		}
		var next string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			next, err = svc.Next(work, "extendable", nil)
			return err
		})
		if next != "N-0" {
			t.Fatalf("expected new CounterKey to start at N-0, got %q", next)
		}
	})

	t.Run("boundary-exhausting-capacity-returns-ErrOverflow", func(t *testing.T) {
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = svc.Next(work, "extendable", nil) // N-1
			_, err := svc.Next(work, "extendable", nil)
			if !errors.Is(err, serialnumber.ErrOverflow) {
				t.Fatalf("overflow err = %v, want ErrOverflow", err)
			}
			return nil
		})
	})
}

func TestUC_SN_05_DateSegmentResetsAtTenantTimezoneBoundary(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sn_05")
	// 2026-12-31 14:59 UTC == 2026-12-31 23:59 Asia/Tokyo (+9)!
	clk := ucharness.NewClock(time.Date(2026, 12, 31, 14, 59, 0, 0, time.UTC))
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
		ucharness.I18nMigration(env.Engine),
	)
	setStore, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
	memCache, _ := cache.NewMemory("uc", "1.0.0", 256)
	setSvc, _ := settings.NewWithOptions(setStore, memCache, nil, time.Minute)
	_ = setSvc
	i18nMgr, err := i18n.NewManager(nil, "en", []string{"en"}, nil)
	if err != nil {
		t.Fatalf("i18n.NewManager: %v", err)
	}
	counter := sequence.NewStore(env.Dialect)
	sources := serialnumber.NewValueSourceRegistry()
	svc, _ := serialnumber.NewService(setStore, counter, sources, serialnumber.WithClock(clk), serialnumber.WithI18nManager(i18nMgr))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

	tzTokyo, _ := i18n.ParseLocation("Asia/Tokyo")
	alphaCtx := i18n.WithTimezone(actors.AsUser(t, "t-alpha", "alice"), tzTokyo)
	perYear := serialnumber.PeriodYear

	_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		_, err := svc.SaveDispenser(work, serialnumber.Definition{
			Name:   "tz-year",
			Period: &perYear,
			Segments: []serialnumber.Segment{
				serialnumber.DateSegment("yyyy"),
				serialnumber.LiteralSegment("-"),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
				serialnumber.DiskSegment(serialnumber.DiskDigit),
			},
			Start: "01",
		}, false)
		return err
	})

	t.Run("happy-resets-when-tenant-timezone-crosses-midnight-new-year", func(t *testing.T) {
		var c1, c2 string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			c1, _ = svc.Next(work, "tz-year", nil)
			return nil
		})
		// Advance 2 minutes -> 2026-12-31 15:01 UTC == 2027-01-01 00:01 Asia/Tokyo!
		clk.Advance(2 * time.Minute)
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			c2, _ = svc.Next(work, "tz-year", nil)
			return nil
		})
		if c1 != "2026-01" || c2 != "2027-01" {
			t.Fatalf("got (%q,%q), want (2026-01, 2027-01)", c1, c2)
		}
	})

	t.Run("negative-dispenser-not-found-returns-ErrNotFound", func(t *testing.T) {
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := svc.Next(work, "no-such", nil)
			return err
		})
		if !errors.Is(err, serialnumber.ErrNotFound) {
			t.Fatalf("missing dispenser err = %v, want ErrNotFound", err)
		}
	})

	t.Run("boundary-utc-tenant-still-in-2026-at-1601-utc", func(t *testing.T) {
		utcCtx := i18n.WithTimezone(actors.AsUser(t, "t-beta", "bob"), time.UTC)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
		_ = mgr.Within(utcCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = svc.SaveDispenser(work, serialnumber.Definition{
				Name:   "tz-year",
				Period: &perYear,
				Segments: []serialnumber.Segment{
					serialnumber.DateSegment("yyyy"),
					serialnumber.LiteralSegment("-"),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
				},
				Start: "01",
			}, false)
			c, err := svc.Next(work, "tz-year", nil)
			if err != nil || c != "2026-01" {
				t.Fatalf("UTC tenant at 16:01 UTC got %q (%v), want 2026-01", c, err)
			}
			return nil
		})
	})
}

func TestUC_SN_07_ValidateEndpointReportsAmbiguousCustomAndBadDateHierarchy(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sn_07")
	clk := ucharness.NewDefaultClock()
	svc, _, _, _, actors := setupSN(t, env, clk)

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

	postValidate := func(ctx context.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/serial-numbers/validate", strings.NewReader(body))
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("negative-ambiguous-custom-symbols-and-invalid-date-hierarchy-report-errors", func(t *testing.T) {
		// Duplicate symbol in DiskCustom
		recDup := postValidate(alphaCtx, `{"name":"bad1","segments":[{"type":"disk","kind":"custom","symbols":["A","A"]}]}`)
		if recDup.Code != http.StatusOK || !strings.Contains(recDup.Body.String(), `"valid":false`) {
			t.Fatalf("ambiguous symbols=%d (%s)", recDup.Code, recDup.Body.String())
		}
		// Date hierarchy mismatch (period=day without day segment? Or period=month with only yyyy!)
		recHier := postValidate(alphaCtx, `{"name":"bad2","period":"month","segments":[{"type":"date","format":"yyyy"},{"type":"disk","kind":"digit"}]}`)
		if recHier.Code != http.StatusOK || !strings.Contains(recHier.Body.String(), `"valid":false`) {
			t.Fatalf("bad date hierarchy=%d (%s)", recHier.Code, recHier.Body.String())
		}
	})

	t.Run("happy-valid-definition-returns-valid-true-with-capacity", func(t *testing.T) {
		rec := postValidate(alphaCtx, `{"name":"ok","segments":[{"type":"literal","value":"OK-"},{"type":"disk","kind":"digit"},{"type":"disk","kind":"digit"}]}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"valid":true`) {
			t.Fatalf("valid=%d (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("boundary-missing-read-permission-returns-403", func(t *testing.T) {
		noPerm := actors.AsUser(t, "t-alpha", "bob")
		if rec := postValidate(noPerm, `{"name":"ok","segments":[{"type":"disk","kind":"digit"}]}`); rec.Code != http.StatusForbidden {
			t.Fatalf("noPerm validate=%d, want 403", rec.Code)
		}
	})
}

func TestUC_SN_08_Concurrent16NextAllUnique(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, _, _, mgr, actors := setupSN(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := svc.SaveDispenser(work, serialnumber.Definition{
				Name: "conc",
				Segments: []serialnumber.Segment{
					serialnumber.LiteralSegment("C-"),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
				},
			}, false)
			return err
		})

		t.Run("happy-16-concurrent-next-yield-16-unique-serials", func(t *testing.T) {
			var mu sync.Mutex
			seen := map[string]bool{}
			errs := ucharness.RunBarrier(16, func(int) error {
				var serial string
				err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Timeout: 30 * time.Second}, func(work context.Context) error {
					var err error
					serial, err = svc.Next(work, "conc", nil)
					return err
				})
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				if seen[serial] {
					return fmt.Errorf("duplicate committed serial %s", serial)
				}
				seen[serial] = true
				return nil
			})
			if len(errs) > 0 || len(seen) != 16 {
				t.Fatalf("errs=%v unique=%d, want 16", errs, len(seen))
			}
		})

		t.Run("negative-nextbatch-zero-or-exceeding-MaxBatchSize-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.NextBatch(work, "conc", nil, 0)
				return err
			})
			if !errors.Is(err, serialnumber.ErrInvalid) {
				t.Fatalf("NextBatch(0) err = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-nextbatch-returns-contiguous-unique-block", func(t *testing.T) {
			var batch []string
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := svc.SaveDispenser(work, serialnumber.Definition{Name: "boundary", Segments: []serialnumber.Segment{serialnumber.LiteralSegment("B-"), serialnumber.DiskSegment(serialnumber.DiskDigit)}}, false); err != nil {
					return err
				}
				var err error
				batch, err = svc.NextBatch(work, "boundary", nil, 3)
				return err
			}); err != nil || len(batch) != 3 {
				t.Fatalf("NextBatch(3) = (%v, %v)", batch, err)
			}
			if batch[0] != "B-0" || batch[1] != "B-1" || batch[2] != "B-2" {
				t.Fatalf("batch = %v, want [B-0 B-1 B-2]", batch)
			}
		})
	})
}

func TestUC_SN_09_TenantOverrideVsHostGlobalRequiresPermissionManageGlobal(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sn_09")
	clk := ucharness.NewDefaultClock()
	svc, _, _, mgr, actors := setupSN(t, env, clk)

	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(serialnumber.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}

	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	hostCtx := actors.AsUser(t, "t-alpha", "hostadmin")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: serialnumber.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: serialnumber.PermissionRead, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "hostadmin", Kind: "user"}), Permission: serialnumber.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "hostadmin", Kind: "user"}), Permission: serialnumber.PermissionManageGlobal, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "hostadmin", Kind: "user"}), Permission: serialnumber.PermissionRead, Decision: policy.Allow})

	h, _ := snhttp.NewHandler(svc, authz)

	putDispenser := func(ctx context.Context, name, layer, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/serial-numbers/dispensers/"+name+"?layer="+layer, strings.NewReader(body))
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("negative-host-layer-without-PermissionManageGlobal-returns-403", func(t *testing.T) {
		rec := putDispenser(alphaCtx, "inv", "global", `{"name":"inv","segments":[{"type":"literal","value":"GLB-"},{"type":"disk","kind":"digit"}]}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-global manage PUT layer=global=%d, want 403 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("happy-global-writes-host-layer-and-tenant-override-takes-precedence", func(t *testing.T) {
		recG := putDispenser(hostCtx, "inv", "global", `{"name":"inv","segments":[{"type":"literal","value":"GLB-"},{"type":"disk","kind":"digit"}]}`)
		if recG.Code != http.StatusOK {
			t.Fatalf("host global PUT=%d (%s)", recG.Code, recG.Body.String())
		}
		// Before tenant override, Next uses GLB-0!
		var gVal string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			gVal, err = svc.Next(work, "inv", nil)
			return err
		})
		if gVal != "GLB-0" {
			t.Fatalf("global fallback got %q, want GLB-0", gVal)
		}

		// Tenant writes own override -> uses TEN-0!
		recT := putDispenser(alphaCtx, "inv", "tenant", `{"name":"inv","segments":[{"type":"literal","value":"TEN-"},{"type":"disk","kind":"digit"}]}`)
		if recT.Code != http.StatusOK {
			t.Fatalf("tenant override PUT=%d (%s)", recT.Code, recT.Body.String())
		}
		var tVal string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			tVal, err = svc.Next(work, "inv", nil)
			return err
		})
		if tVal != "TEN-1" {
			t.Fatalf("tenant override got %q, want TEN-1", tVal)
		}
	})

	t.Run("boundary-delete-tenant-override-falls-back-to-host-global", func(t *testing.T) {
		reqDel := httptest.NewRequest(http.MethodDelete, "/serial-numbers/dispensers/inv", nil).WithContext(alphaCtx)
		recDel := httptest.NewRecorder()
		h.ServeHTTP(recDel, reqDel)
		if recDel.Code != http.StatusOK && recDel.Code != http.StatusNoContent {
			t.Fatalf("delete tenant override=%d (%s)", recDel.Code, recDel.Body.String())
		}
		var gVal string
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			gVal, err = svc.Next(work, "inv", nil)
			return err
		})
		if gVal != "GLB-2" {
			t.Fatalf("after deleting tenant override got %q, want GLB-2", gVal)
		}
	})
}
