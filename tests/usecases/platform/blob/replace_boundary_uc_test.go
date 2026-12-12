package blob_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_BLB_10_AtomicStoreReplaceCannotEscapeFailureOrForgeQuota(t *testing.T) {
	for _, scenario := range []string{"happy-atomic-replacement-commits-both-records", "negative-caught-conflict-still-rolls-back-root", "boundary-quota-release-uses-persisted-size"} {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				clk := ucharness.NewDefaultClock()
				_, container, mgr, actors := setupBlob(t, env, blob.ContainerConfig{Name: "docs", StagingTTL: time.Hour}, blob.WithClock(clk))
				ctx := actors.AsUser(t, "t-alpha", "alice")
				old, err := container.Stage(ctx, "old", "text/plain", strings.NewReader("1234567"))
				if err != nil {
					t.Fatal(err)
				}
				next, err := container.Stage(ctx, "new", "text/plain", strings.NewReader("123"))
				if err != nil {
					t.Fatal(err)
				}
				store, err := blobdb.NewStore(env.AppDB, env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(scenario, "negative-") {
					old, err = container.Commit(ctx, old.ID)
					if err != nil {
						t.Fatal(err)
					}
				}
				if strings.HasPrefix(scenario, "boundary-") {
					old.SizeBytes = 999999
				}
				var replaceErr error
				err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					_, replaceErr = store.Replace(work, old, next, false, clk.Now())
					return nil // Deliberately catch the store error.
				})
				objects := env.Observer.Table("pangolin_blob", "objects")
				if strings.HasPrefix(scenario, "negative-") {
					if !errors.Is(replaceErr, blob.ErrStateConflict) || err == nil {
						t.Fatalf("caught replace=%v root=%v", replaceErr, err)
					}
					var failure uow.Error
					if !errors.As(err, &failure) || failure.Outcome() != uow.RolledBack {
						t.Fatalf("root not known rolled back: %v", err)
					}
					if env.Observer.Count(t, objects, "state='staged'") != 2 {
						t.Fatal("partial staged commit escaped caught error")
					}
				} else {
					if replaceErr != nil || err != nil {
						t.Fatalf("replace=%v root=%v", replaceErr, err)
					}
					if env.Observer.Count(t, objects, "state='committed'") != 1 || env.Observer.Count(t, objects, "state='deleting'") != 1 {
						t.Fatal("replacement not atomic")
					}
					var reserved int64
					if err := env.Observer.Row("SELECT reserved_bytes FROM " + env.Observer.Table("pangolin_blob", "quotas")).Scan(&reserved); err != nil || reserved != 3 {
						t.Fatalf("reserved=%d want=3 err=%v", reserved, err)
					}
				}
			})
		})
	}
}
