package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_SET_08_AtomicViewRollbackAndCommitNotifications(t *testing.T) {
	for _, scenario := range []string{"happy-two-keys-commit-before-notification-and-cache-refresh", "negative-rollback-closes-view-without-notification", "boundary-notification-outage-preserves-confirmed-commit"} {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.SettingsMigration(env.Engine))
				actors := ucharness.NewActors(t, env)
				ctx := actors.AsUser(t, "t-alpha", "alice")
				mgr := env.NewUOW()
				var mu sync.Mutex
				var changes []settings.Change
				publisher := settings.PublisherFunc(func(_ context.Context, ch settings.Change) error {
					if env.Observer.Count(t, env.Observer.Table("pangolin_settings", "entries"), "") != 2 {
						t.Error("notification preceded committed two-key state")
					}
					mu.Lock()
					changes = append(changes, ch)
					mu.Unlock()
					if scenario == "boundary-notification-outage-preserves-confirmed-commit" {
						return errors.New("notification outage")
					}
					return nil
				})
				store, err := settingsdb.NewStore(env.AppDB, env.Dialect, publisher)
				if err != nil {
					t.Fatal(err)
				}
				memory, err := cache.NewMemory("uc", "v1", 32)
				if err != nil {
					t.Fatal(err)
				}
				svc, err := settings.NewWithOptions(store, memory, nil, time.Hour, settings.WithDefinitions(settings.Definition{Key: "one", Default: json.RawMessage(`"old"`), Inherit: true}))
				if err != nil {
					t.Fatal(err)
				}
				if result, err := svc.Resolve(ctx, "one"); err != nil || string(result.Value) != `"old"` {
					t.Fatalf("cache warm=%+v %v", result, err)
				}
				layer := settings.Layer{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}}
				var escaped settings.WritableProvider
				sentinel := errors.New("outer failure")
				err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					if err := store.RunAtomic(work, func(tx settings.WritableProvider) error {
						escaped = tx
						if _, err := tx.Put(work, layer, "one", json.RawMessage(`"new"`)); err != nil {
							return err
						}
						_, err := tx.Put(work, layer, "two", json.RawMessage(`"second"`))
						return err
					}); err != nil {
						return err
					}
					if _, err := escaped.Put(work, layer, "escape", json.RawMessage(`true`)); !errors.Is(err, settings.ErrTxClosed) {
						t.Errorf("atomic view escaped callback lifetime: %v", err)
					}
					mu.Lock()
					count := len(changes)
					mu.Unlock()
					if count != 0 {
						t.Fatal("notification fired before outer commit")
					}
					if scenario == "negative-rollback-closes-view-without-notification" {
						return sentinel
					}
					return nil
				})
				want := int64(2)
				if scenario == "negative-rollback-closes-view-without-notification" {
					want = 0
					if !errors.Is(err, sentinel) {
						t.Fatal(err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if count := env.Observer.Count(t, env.Observer.Table("pangolin_settings", "entries"), ""); count != want {
					t.Fatalf("atomic entries=%d want=%d", count, want)
				}
				mu.Lock()
				count := len(changes)
				mu.Unlock()
				if int64(count) != want {
					t.Fatalf("notifications=%d want=%d", count, want)
				}
				if _, err := escaped.Read(ctx, []settings.Layer{layer}, "one"); !errors.Is(err, settings.ErrTxClosed) {
					t.Fatalf("ended view read=%v", err)
				}
				expected := `"new"`
				if want == 0 {
					expected = `"old"`
				}
				if result, err := svc.Resolve(ctx, "one"); err != nil || string(result.Value) != expected {
					t.Fatalf("cached stale result=%+v %v", result, err)
				}
			})
		})
	}
}
