package definitions_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func openStore(t *testing.T) (*defdb.Store, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "defs.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"defs": defdb.MigrationsFor(d.Engine)}), 4800013, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "defs", Directory: "defs"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	st, _ := defdb.NewStore(res.Pool(), d)
	return st, func() { _ = res.Pool().Close() }
}

func TestDynamicDefinitionsMultiServicePublishPruneAndCompositeReader(t *testing.T) {
	if _, err := definitions.NewPublisher(nil, nil); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := definitions.NewCompositeReader(nil); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}

	st, cleanup := openStore(t)
	defer cleanup()

	fixedNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	pub, err := definitions.NewPublisher(st, clock.NewFake(fixedNow))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := definitions.NewCompositeReader(st)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Service A ("orders-svc") publishes all 4 kinds.
	ordersBundle := definitions.Bundle{
		Permissions: []policy.PermissionDefinition{
			{Code: "orders.read", Group: "orders", DisplayName: "Read Orders"},
			{Code: "orders.legacy", Group: "orders", DisplayName: "Legacy"},
		},
		Settings: []definitions.SettingMetadata{
			definitions.ProjectSetting(settings.Definition{Key: "orders.tax_rate", Default: json.RawMessage(`0.05`), Inherit: true, DisallowUserLayer: true}),
		},
		Features: []features.FeatureDefinition{
			{Name: "orders.bulk_export", Group: "orders", Kind: features.Toggle, DefaultValue: "false"},
		},
		I18n: []i18n.Resource{
			{Name: "orders", VirtualPath: "locales/orders", DefaultLocale: "en"},
		},
	}
	resA1, err := pub.PublishNamespace(ctx, "orders-svc", ordersBundle)
	if err != nil || resA1.Skipped || resA1.Upserted != 5 || resA1.Deleted != 0 {
		t.Fatalf("orders publish 1: %+v %v", resA1, err)
	}
	// Identical re-publish skips DB writes completely!
	resA2, err := pub.PublishNamespace(ctx, "orders-svc", ordersBundle)
	if err != nil || !resA2.Skipped || resA2.Hash != resA1.Hash {
		t.Fatalf("orders publish 2 should skip: %+v %v", resA2, err)
	}

	// Service B ("billing-svc") publishes into its own namespace -> does NOT overwrite orders-svc!
	billingBundle := definitions.Bundle{
		Permissions: []policy.PermissionDefinition{
			{Code: "billing.charge", Group: "billing", DisplayName: "Charge"},
		},
	}
	resB, err := pub.PublishNamespace(ctx, "billing-svc", billingBundle)
	if err != nil || resB.Skipped || resB.Upserted != 1 {
		t.Fatalf("billing publish: %+v %v", resB, err)
	}

	// CompositeDefinitionReader merges both namespaces and caches by fingerprint!
	cat1, err := reader.Read(ctx)
	if err != nil || len(cat1.Namespaces) != 2 || len(cat1.Permissions) != 3 || len(cat1.Settings) != 1 || !cat1.Settings[0].DisallowUserLayer || len(cat1.Features) != 1 || len(cat1.I18n) != 1 {
		t.Fatalf("composite 1: %+v %v", cat1, err)
	}
	// Cache hit path!
	catHit, err := reader.Read(ctx)
	if err != nil || catHit.Fingerprint != cat1.Fingerprint {
		t.Fatalf("composite cache hit: %+v %v", catHit, err)
	}

	// Service A removes "orders.legacy" and updates "orders.read" -> prunes ONLY orders-svc stale entries!
	ordersBundle.Permissions = []policy.PermissionDefinition{
		{Code: "orders.read", Group: "orders", DisplayName: "Read Orders v2"},
	}
	resA3, err := pub.PublishNamespace(ctx, "orders-svc", ordersBundle)
	if err != nil || resA3.Skipped || resA3.Upserted != 1 || resA3.Deleted != 1 {
		t.Fatalf("orders update+prune: %+v %v", resA3, err)
	}

	// CompositeDefinitionReader detects fingerprint change and refreshes automatically!
	cat2, err := reader.Read(ctx)
	if err != nil || cat2.Fingerprint == cat1.Fingerprint || len(cat2.Permissions) != 2 {
		t.Fatalf("composite refreshed: %+v %v", cat2, err)
	}

	// Validation error paths.
	if _, err := pub.PublishNamespace(nil, "a", definitions.Bundle{}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "bad ns!", definitions.Bundle{}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "s", definitions.Bundle{Permissions: []policy.PermissionDefinition{{Code: ""}}}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "s", definitions.Bundle{Permissions: []policy.PermissionDefinition{{Code: "a"}, {Code: "a"}}}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "s", definitions.Bundle{Settings: []definitions.SettingMetadata{{Key: ""}}}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "s", definitions.Bundle{Features: []features.FeatureDefinition{{Name: ""}}}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := pub.PublishNamespace(ctx, "s", definitions.Bundle{I18n: []i18n.Resource{{Name: ""}}}); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := reader.Read(nil); !errors.Is(err, definitions.ErrInvalid) {
		t.Fatal(err)
	}
	// Default clock + corrupted payload JSON error propagation on Read.
	pubDefault, err := definitions.NewPublisher(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pubDefault.PublishNamespace(ctx, "empty-svc", definitions.Bundle{})
	for _, kind := range []definitions.Kind{definitions.KindPermission, definitions.KindSetting, definitions.KindFeature, definitions.KindI18n} {
		_ = st.ApplyNamespaceChanges(ctx, "bad-svc", []definitions.Entry{{
			ServiceNamespace: "bad-svc", Kind: kind, Name: "bad", ContentHash: "x", PayloadJSON: "{bad", UpdatedAt: fixedNow,
		}}, nil)
		if _, err := reader.Read(ctx); err == nil {
			t.Fatalf("expected unmarshal error for kind %s", kind)
		}
		_ = st.ApplyNamespaceChanges(ctx, "bad-svc", nil, []definitions.EntryKey{{Kind: kind, Name: "bad"}})
	}
}

// --- Regression tests for v0.5.1 audit fixes (DEF-2, DEF-3, DEF-4) ---

type racingStore struct {
	fpCalls int
	fp1     string
	fp2     string
	entries []definitions.Entry
}

func (s *racingStore) ListNamespace(context.Context, string) ([]definitions.Entry, error) {
	return nil, nil
}
func (s *racingStore) ApplyNamespaceChanges(context.Context, string, []definitions.Entry, []definitions.EntryKey) error {
	return nil
}
func (s *racingStore) Fingerprint(context.Context) (string, error) {
	s.fpCalls++
	if s.fpCalls == 1 {
		return s.fp1, nil
	}
	return s.fp2, nil
}
func (s *racingStore) ListAll(context.Context) ([]definitions.Entry, error) {
	return s.entries, nil
}

func TestDefinitionsV051AuditRegressions(t *testing.T) {
	ctx := context.Background()
	st, cleanup := openStore(t)
	defer cleanup()
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	pub, _ := definitions.NewPublisher(st, clock.NewFake(now))
	reader, _ := definitions.NewCompositeReader(st)

	t.Run("DEF-2_EntryNameValidation", func(t *testing.T) {
		longName := strings.Repeat("a", 192)
		for _, bad := range []string{longName, "bad\x00name", "bad\nname", "bad\rname"} {
			if _, err := pub.PublishNamespace(ctx, "svc-v", definitions.Bundle{
				Permissions: []policy.PermissionDefinition{{Code: bad}},
			}); !errors.Is(err, definitions.ErrInvalid) {
				t.Fatalf("name %q expected ErrInvalid, got %v", bad, err)
			}
		}
		ok191 := strings.Repeat("a", 191)
		if _, err := pub.PublishNamespace(ctx, "svc-v", definitions.Bundle{
			Permissions: []policy.PermissionDefinition{{Code: ok191}},
		}); err != nil {
			t.Fatalf("191-char name should succeed: %v", err)
		}
		// Clean up
		_, _ = pub.PublishNamespace(ctx, "svc-v", definitions.Bundle{})
	})

	t.Run("DEF-4_TrimmedNamesSortedScopeKindsAndCanonicalSettingJSON", func(t *testing.T) {
		minVal := int64(1)
		maxVal := int64(10)
		b1 := definitions.Bundle{
			Permissions: []policy.PermissionDefinition{
				{Code: "  orders.edit  ", Group: "orders", AllowedScopeKinds: []string{"tenant", "org.enterprise", "org.organization"}},
			},
			Settings: []definitions.SettingMetadata{
				{Key: "  orders.cfg  ", Default: json.RawMessage(` { "b" : 2 , "a" : 1 } `)},
				{Key: "orders.empty_default", Default: json.RawMessage("   ")},
			},
			Features: []features.FeatureDefinition{
				{Name: "  orders.feat  ", Group: "orders", Kind: features.Numeric, DefaultValue: "5", Min: &minVal, Max: &maxVal, Options: []string{"1", "5"}},
			},
			I18n: []i18n.Resource{
				{Name: "  orders_i18n  ", VirtualPath: "locales/orders", DefaultLocale: "en", BaseResources: []string{"common"}},
			},
		}
		origScopes := append([]string(nil), b1.Permissions[0].AllowedScopeKinds...)
		res1, err := pub.PublishNamespace(ctx, "svc-canon", b1)
		if err != nil || res1.Skipped || res1.Upserted != 5 {
			t.Fatalf("publish 1: %+v %v", res1, err)
		}
		// Caller slice MUST NOT be mutated!
		if b1.Permissions[0].AllowedScopeKinds[0] != origScopes[0] {
			t.Fatalf("caller AllowedScopeKinds was mutated in place: %v", b1.Permissions[0].AllowedScopeKinds)
		}

		// Reordered AllowedScopeKinds + differently-formatted equivalent JSON MUST produce identical hash & Skip!
		b2 := definitions.Bundle{
			Permissions: []policy.PermissionDefinition{
				{Code: "orders.edit", Group: "orders", AllowedScopeKinds: []string{"org.organization", "tenant", "org.enterprise"}},
			},
			Settings: []definitions.SettingMetadata{
				{Key: "orders.cfg", Default: json.RawMessage(`{"a":1,"b":2}`)},
				{Key: "orders.empty_default"},
			},
			Features: []features.FeatureDefinition{
				{Name: "orders.feat", Group: "orders", Kind: features.Numeric, DefaultValue: "5", Min: &minVal, Max: &maxVal, Options: []string{"1", "5"}},
			},
			I18n: []i18n.Resource{
				{Name: "orders_i18n", VirtualPath: "locales/orders", DefaultLocale: "en", BaseResources: []string{"common"}},
			},
		}
		res2, err := pub.PublishNamespace(ctx, "svc-canon", b2)
		if err != nil || !res2.Skipped || res2.Hash != res1.Hash {
			t.Fatalf("re-publish with canonical equivalent bundle must skip: res2=%+v err=%v", res2, err)
		}

		// Verify trimmed names were written back onto marshaled payloads!
		cat, err := reader.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if cat.Permissions[0].Code != "orders.edit" ||
			cat.Settings[0].Key != "orders.cfg" ||
			cat.Features[0].Name != "orders.feat" ||
			cat.I18n[0].Name != "orders_i18n" {
			t.Fatalf("trimmed names not persisted in payloads: %+v", cat)
		}

		// Malformed & trailing JSON in SettingMetadata.Default rejected with ErrInvalid.
		for _, badJSON := range []string{`{invalid`, `{"a":1} trailing`} {
			if _, err := pub.PublishNamespace(ctx, "svc-badjson", definitions.Bundle{
				Settings: []definitions.SettingMetadata{{Key: "k", Default: json.RawMessage(badJSON)}},
			}); !errors.Is(err, definitions.ErrInvalid) {
				t.Fatalf("bad default JSON %q expected ErrInvalid, got %v", badJSON, err)
			}
		}

		// DEF-3: Deep clone cache isolation (mutating returned slices/pointers must not corrupt cached snapshot!).
		cat.Namespaces[0] = "MUTATED"
		cat.Permissions[0].AllowedScopeKinds[0] = "MUTATED"
		cat.Settings[0].Default[0] = 'X'
		*cat.Features[0].Min = 999
		cat.Features[0].Options[0] = "MUTATED"
		cat.I18n[0].BaseResources[0] = "MUTATED"

		catAgain, err := reader.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if catAgain.Namespaces[0] == "MUTATED" ||
			catAgain.Permissions[0].AllowedScopeKinds[0] == "MUTATED" ||
			catAgain.Settings[0].Default[0] == 'X' ||
			*catAgain.Features[0].Min == 999 ||
			catAgain.Features[0].Options[0] == "MUTATED" ||
			catAgain.I18n[0].BaseResources[0] == "MUTATED" {
			t.Fatalf("cache was corrupted by caller mutation: %+v", catAgain)
		}
	})

	t.Run("DEF-3_SnapshotFingerprintNeverDivergesAndRejectsCrossServiceConflict", func(t *testing.T) {
		// Store returns stale fp1 before ListAll returns distinct entries in reverse order.
		entries := []definitions.Entry{
			{ServiceNamespace: "svc-b", Kind: definitions.KindPermission, Name: "orders.write", ContentHash: "hb", PayloadJSON: `{"code":"orders.write","display_name":"from-b"}`},
			{ServiceNamespace: "svc-a", Kind: definitions.KindPermission, Name: "orders.read", ContentHash: "ha", PayloadJSON: `{"code":"orders.read","display_name":"from-a"}`},
		}
		rs := &racingStore{fp1: "stale-pre-list-fp", fp2: "stale-pre-list-fp", entries: entries}
		rRace, _ := definitions.NewCompositeReader(rs)
		cat, err := rRace.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Returned fingerprint MUST match actual entries (NOT stale "stale-pre-list-fp")!
		if cat.Fingerprint == "stale-pre-list-fp" || cat.Fingerprint == "" {
			t.Fatalf("fingerprint diverged from snapshot: %q", cat.Fingerprint)
		}
		if len(cat.Permissions) != 2 || cat.Permissions[0].Code != "orders.read" || cat.Permissions[1].Code != "orders.write" {
			t.Fatalf("expected deterministic sorted order, got %+v", cat.Permissions)
		}
		// Next read with matching actual fingerprint hits cache!
		rs.fp2 = cat.Fingerprint
		cat2, err := rRace.Read(ctx)
		if err != nil || cat2.Fingerprint != cat.Fingerprint {
			t.Fatalf("expected cache hit with actual fingerprint: %+v %v", cat2, err)
		}

		// Cross-service duplicate (Kind, Name) MUST be rejected by CompositeDefinitionReader.Read AND Publisher.PublishNamespace!
		conflictEntries := []definitions.Entry{
			{ServiceNamespace: "svc-b", Kind: definitions.KindPermission, Name: "shared.perm", ContentHash: "hb", PayloadJSON: `{"code":"shared.perm","display_name":"from-b"}`},
			{ServiceNamespace: "svc-a", Kind: definitions.KindPermission, Name: "shared.perm", ContentHash: "ha", PayloadJSON: `{"code":"shared.perm","display_name":"from-a"}`},
		}
		rConflict, _ := definitions.NewCompositeReader(&racingStore{fp1: "fp-c", fp2: "fp-c", entries: conflictEntries})
		if _, err := rConflict.Read(ctx); !errors.Is(err, definitions.ErrInvalid) {
			t.Fatalf("expected ErrInvalid on cross-service duplicate in CompositeReader.Read, got %v", err)
		}
		if _, err := pub.PublishNamespace(ctx, "svc-rogue", definitions.Bundle{
			Permissions: []policy.PermissionDefinition{{Code: "orders.edit", Group: "orders"}},
		}); !errors.Is(err, definitions.ErrInvalid) {
			t.Fatalf("expected ErrInvalid on cross-service duplicate in PublishNamespace, got %v", err)
		}
		if err := st.ApplyNamespaceChanges(ctx, "svc-rogue", []definitions.Entry{{
			ServiceNamespace: "svc-rogue", Kind: definitions.KindPermission, Name: "orders.edit", ContentHash: "h", PayloadJSON: `{"code":"orders.edit"}`, UpdatedAt: now,
		}}, nil); !errors.Is(err, definitions.ErrInvalid) {
			t.Fatalf("expected ErrInvalid on cross-service duplicate in Store.ApplyNamespaceChanges, got %v", err)
		}
	})
}
