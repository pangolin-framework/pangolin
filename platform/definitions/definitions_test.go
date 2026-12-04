package definitions_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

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
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"defs": defdb.MigrationsFor(d.Engine)}), 4800007, 5000000)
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
	pub, err := definitions.NewPublisher(st, func() time.Time { return fixedNow })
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
			definitions.ProjectSetting(settings.Definition{Key: "orders.tax_rate", Default: json.RawMessage(`0.05`), Inherit: true}),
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
	if err != nil || len(cat1.Namespaces) != 2 || len(cat1.Permissions) != 3 || len(cat1.Settings) != 1 || len(cat1.Features) != 1 || len(cat1.I18n) != 1 {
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
