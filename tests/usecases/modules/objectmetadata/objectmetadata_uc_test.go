package objectmetadata_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	om "github.com/pangolin-framework/pangolin/modules/objectmetadata"
	omdb "github.com/pangolin-framework/pangolin/modules/objectmetadata/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_OM_01_MetadataSubqueryIsolationAndLimits(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.ObjectMetadataMigration(env.Engine),
		)
		reg := om.NewRegistry()
		if err := reg.Register(om.NamespaceDefinition{
			Namespace:        "crm.custom",
			AppliesTo:        []string{"order"},
			MaxKeysPerObject: 2,
			Keys: map[string]om.KeyDefinition{
				"tier":  {Kind: om.KindEnum, Enum: []string{"gold", "silver"}},
				"score": {Kind: om.KindInt},
				"note":  {Kind: om.KindString, MaxLength: 20},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := reg.Seal(); err != nil {
			t.Fatal(err)
		}
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		store, err := omdb.NewStore(env.AppDB, env.Dialect, reg, clk)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		bind := func(tenant, user string) context.Context {
			idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
			}
			sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
			c, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
			return c
		}
		alphaRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		alphaCtx := bind("t-alpha", "alice")
		betaCtx := bind("t-beta", "bob")

		ordersTbl := env.Observer.Table("pangolin_objectmetadata", "uc_orders")
		env.Observer.Exec(t, "CREATE TABLE "+ordersTbl+" (id VARCHAR(64) PRIMARY KEY)")
		env.Observer.Exec(t, "INSERT INTO "+ordersTbl+" (id) VALUES ('ord-1'), ('ord-2')")

		t.Run("happy-crud-and-real-exists-subquery", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if err := store.Set(txCtx, "order", "ord-1", "crm.custom", "tier", "gold"); err != nil {
					return err
				}
				return store.Set(txCtx, "order", "ord-2", "crm.custom", "tier", "silver")
			}); err != nil {
				t.Fatal(err)
			}
			clause, args, err := om.ExistsSubquery(env.Dialect, alphaRef, "order", "o.id", "crm.custom", "tier", "gold", 1)
			if err != nil {
				t.Fatal(err)
			}
			rows := env.Observer.Rows(t, "SELECT o.id FROM "+ordersTbl+" o WHERE "+clause, args...)
			defer rows.Close()
			var matched []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				matched = append(matched, id)
			}
			if len(matched) != 1 || matched[0] != "ord-1" {
				t.Fatalf("ExistsSubquery matched = %v, want [ord-1]", matched)
			}
		})

		t.Run("negative-cross-scope-isolation-and-sqli-rejected", func(t *testing.T) {
			if _, found, err := store.Get(betaCtx, "order", "ord-1", "crm.custom", "tier"); err != nil || found {
				t.Fatalf("cross-tenant Get = (%v, %v), want not found", found, err)
			}
			if _, _, err := om.ExistsSubquery(env.Dialect, alphaRef, "order", "o.id; DROP TABLE x", "crm.custom", "tier", "gold", 1); !errors.Is(err, om.ErrInvalid) {
				t.Fatalf("SQLi objectIDExpr = %v, want ErrInvalid", err)
			}
			if _, _, err := om.ExistsSubquery(env.Dialect, alphaRef, "order", "o.id", "crm.custom", "tier", "x", 0); !errors.Is(err, om.ErrInvalid) {
				t.Fatalf("zero startArgIndex = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-key-value-limits-and-max-keys-per-object", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if err := store.Set(txCtx, "order", "ord-1", "crm.custom", "score", "42"); err != nil {
					return err
				}
				if err := store.Set(txCtx, "order", "ord-1", "crm.custom", "note", "short"); !errors.Is(err, om.ErrLimitExceed) {
					return fmt.Errorf("expected ErrLimitExceed for 3rd key, got %v", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := reg.ValidateAndNormalize("order", "crm.custom", "note", "123456789012345678901"); !errors.Is(err, om.ErrLimitExceed) {
				t.Fatalf("over-length value = %v, want ErrLimitExceed", err)
			}
			cnt := env.Observer.Count(t, env.Observer.Table("pangolin_objectmetadata", "entries"),
				fmt.Sprintf("tenant_id = %s AND object_id = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "ord-1",
			)
			if cnt != 2 {
				t.Fatalf("observer ord-1 entry count = %d, want 2", cnt)
			}
		})
	})
}
