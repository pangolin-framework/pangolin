package definitions_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_DEF_01_CompositeReaderMergesServicesAndRejectsKeyConflict(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.DefinitionsMigration(env.Engine))
		store, err := defdb.NewStore(env.DB, env.Dialect)
		if err != nil {
			t.Fatalf("defdb.NewStore: %v", err)
		}
		clk := ucharness.NewDefaultClock()
		pub, err := definitions.NewPublisher(store, clk.Now)
		if err != nil {
			t.Fatalf("NewPublisher: %v", err)
		}
		reader, err := definitions.NewCompositeReader(store)
		if err != nil {
			t.Fatalf("NewCompositeReader: %v", err)
		}
		ctx := context.Background()

		t.Run("happy-two-services-publish-and-composite-reader-merges", func(t *testing.T) {
			if _, err := pub.PublishNamespace(ctx, "orders-svc", definitions.Bundle{
				Permissions: []policy.PermissionDefinition{{Code: "orders.read", Group: "orders"}},
				Settings:    []definitions.SettingMetadata{definitions.ProjectSetting(settings.Definition{Key: "orders.timeout", Default: json.RawMessage(`30`)})},
				Features:    []features.FeatureDefinition{{Name: "orders.bulk", Group: "orders", Kind: features.Toggle, DefaultValue: "false"}},
				I18n:        []i18n.Resource{{Name: "orders", VirtualPath: "locales/orders", DefaultLocale: "en"}},
			}); err != nil {
				t.Fatalf("PublishNamespace(orders): %v", err)
			}
			if _, err := pub.PublishNamespace(ctx, "billing-svc", definitions.Bundle{
				Permissions: []policy.PermissionDefinition{{Code: "billing.read", Group: "billing"}},
				Settings:    []definitions.SettingMetadata{definitions.ProjectSetting(settings.Definition{Key: "billing.currency", Default: json.RawMessage(`"USD"`)})},
			}); err != nil {
				t.Fatalf("PublishNamespace(billing): %v", err)
			}

			cat, err := reader.Read(ctx)
			if err != nil {
				t.Fatalf("CompositeReader.Read: %v", err)
			}
			if len(cat.Namespaces) != 2 || len(cat.Permissions) != 2 || len(cat.Settings) != 2 || len(cat.Features) != 1 || len(cat.I18n) != 1 {
				t.Fatalf("merged catalog counts unexpected: %+v", cat)
			}
			tbl := env.Observer.Table("pangolin_definitions", "entries")
			if cnt := env.Observer.Count(t, tbl, ""); cnt < 5 {
				t.Fatalf("Observer entries count = %d, want >= 5", cnt)
			}
		})

		t.Run("negative-same-namespace-duplicate-key-rejected", func(t *testing.T) {
			if _, err := pub.PublishNamespace(ctx, "dup-svc", definitions.Bundle{
				Permissions: []policy.PermissionDefinition{
					{Code: "dup.read", Group: "dup"},
					{Code: "dup.read", Group: "dup"},
				},
			}); !errors.Is(err, definitions.ErrInvalid) {
				t.Fatalf("same-namespace duplicate err = %v, want ErrInvalid", err)
			}
		})

		// DEFECT(UC-DEF-01): Neither PublishNamespace nor CompositeDefinitionReader.Read checks cross-service (Kind, Name) key conflicts; rogue-svc publishing "orders.read" succeeds and Read() returns duplicate entries instead of failing.
		t.Run("negative-different-services-conflicting-key-rejected", func(t *testing.T) {
			pubErr := func() error {
				if _, err := pub.PublishNamespace(ctx, "rogue-svc", definitions.Bundle{
					Permissions: []policy.PermissionDefinition{{Code: "orders.read", Group: "orders"}},
				}); err != nil {
					return err
				}
				_, err := reader.Read(ctx)
				return err
			}()
			if pubErr == nil {
				t.Fatal("expected cross-service key conflict between orders-svc and rogue-svc to return error")
			}
		})

		t.Run("boundary-invalid-namespace-rejected", func(t *testing.T) {
			if _, err := pub.PublishNamespace(ctx, "bad/namespace!", definitions.Bundle{}); !errors.Is(err, definitions.ErrInvalid) {
				t.Fatalf("invalid namespace err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_DEF_02_IdempotentSameVersionPublishAndNewVersionReplacesOld(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "def_02")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.DefinitionsMigration(env.Engine))
	store, err := defdb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("defdb.NewStore: %v", err)
	}
	clk := ucharness.NewDefaultClock()
	pub, _ := definitions.NewPublisher(store, clk.Now)
	reader, _ := definitions.NewCompositeReader(store)
	ctx := context.Background()

	v1 := definitions.Bundle{
		Permissions: []policy.PermissionDefinition{
			{Code: "inv.read", Group: "inv", DisplayName: "Read v1"},
			{Code: "inv.legacy", Group: "inv", DisplayName: "Legacy"},
		},
		Settings: []definitions.SettingMetadata{
			definitions.ProjectSetting(settings.Definition{Key: "inv.limit", Default: json.RawMessage(`10`)}),
		},
	}

	t.Run("happy-first-publish-inserts-and-repeat-identical-is-idempotent-skip", func(t *testing.T) {
		r1, err := pub.PublishNamespace(ctx, "inv-svc", v1)
		if err != nil || r1.Skipped || r1.Upserted != 3 {
			t.Fatalf("first Publish = (%+v, %v), want Upserted=3 Skipped=false", r1, err)
		}
		r2, err := pub.PublishNamespace(ctx, "inv-svc", v1)
		if err != nil || !r2.Skipped || r2.Hash != r1.Hash {
			t.Fatalf("repeat Publish = (%+v, %v), want Skipped=true Hash=%q", r2, err, r1.Hash)
		}
	})

	t.Run("happy-new-version-replaces-updated-and-deletes-removed-entries", func(t *testing.T) {
		v2 := definitions.Bundle{
			Permissions: []policy.PermissionDefinition{
				{Code: "inv.read", Group: "inv", DisplayName: "Read v2"},
			},
			Settings: []definitions.SettingMetadata{
				definitions.ProjectSetting(settings.Definition{Key: "inv.limit", Default: json.RawMessage(`50`)}),
			},
		}
		r3, err := pub.PublishNamespace(ctx, "inv-svc", v2)
		if err != nil || r3.Skipped || r3.Deleted != 1 {
			t.Fatalf("v2 Publish = (%+v, %v), want Deleted=1", r3, err)
		}
		cat, err := reader.Read(ctx)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(cat.Permissions) != 1 || cat.Permissions[0].DisplayName != "Read v2" {
			t.Fatalf("v2 permissions = %+v", cat.Permissions)
		}
		tbl := env.Observer.Table("pangolin_definitions", "entries")
		if env.Observer.Count(t, tbl, "service_namespace='inv-svc'") != 2 {
			t.Fatalf("expected exactly 2 entries for inv-svc after v2 replacement")
		}
	})

	t.Run("negative-empty-bundle-with-missing-store-construction-rejected", func(t *testing.T) {
		if _, err := definitions.NewPublisher(nil, clk.Now); !errors.Is(err, definitions.ErrInvalid) {
			t.Fatalf("NewPublisher(nil) err = %v, want ErrInvalid", err)
		}
		if _, err := definitions.NewCompositeReader(nil); !errors.Is(err, definitions.ErrInvalid) {
			t.Fatalf("NewCompositeReader(nil) err = %v, want ErrInvalid", err)
		}
	})
}
