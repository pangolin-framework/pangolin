package blob_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type expiryPolicy struct{ clock *ucharness.Clock }

func (p expiryPolicy) BeforeOverwrite(context.Context, blob.Object, blob.Object) (bool, error) {
	p.clock.Advance(time.Hour)
	return false, nil
}

type delayedUpload struct {
	*blob.MemoryProvider
	entered    chan string
	release    chan struct{}
	failDelete atomic.Bool
}

// Put models a remote store that already accepted the request: the write lands
// on release even though Stage cancels the Put once its lease is lost.
func (p *delayedUpload) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	p.entered <- key
	<-p.release
	return p.MemoryProvider.Put(context.WithoutCancel(ctx), key, r, size, contentType)
}
func (p *delayedUpload) Delete(ctx context.Context, key string) error {
	if p.failDelete.Load() {
		return errors.New("injected delete outage")
	}
	return p.MemoryProvider.Delete(ctx, key)
}

func TestUC_BLB_09_GCOverwriteAndLateUploadFailureHistories(t *testing.T) {
	for _, scenario := range []string{"negative-gc-inside-rollback-has-no-physical-effect", "boundary-expired-replacement-preserves-old-content", "happy-late-upload-delete-outage-recovers-from-tombstone"} {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				clk := ucharness.NewDefaultClock()
				if scenario == "happy-late-upload-delete-outage-recovers-from-tombstone" {
					ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.BlobMigration(env.Engine))
					provider := &delayedUpload{MemoryProvider: blob.NewMemoryProvider(), entered: make(chan string, 1), release: make(chan struct{})}
					cfg := blob.ContainerConfig{Name: "docs", UploadLease: time.Second}
					user := newBlobRegistry(t, env.AppDB, env, provider, cfg, blob.WithClock(clk))
					reg := newBlobRegistry(t, env.WorkerDB, env, provider, cfg, blob.WithClock(clk))
					c, err := user.Container("docs")
					if err != nil {
						t.Fatal(err)
					}
					actors := ucharness.NewActors(t, env)
					ctx := actors.AsUser(t, "t-alpha", "alice")
					done := make(chan error, 1)
					go func() { _, err := c.Stage(ctx, "late", "text/plain", strings.NewReader("late")); done <- err }()
					var key string
					select {
					case key = <-provider.entered:
					case <-time.After(5 * time.Second):
						t.Fatal("Put stuck")
					}
					clk.Advance(2 * time.Second)
					if report, err := reg.CollectOrphans(context.Background(), 10); err != nil || report.Fenced != 1 {
						t.Fatalf("GC=%+v err=%v", report, err)
					}
					provider.failDelete.Store(true)
					close(provider.release)
					select {
					case err := <-done:
						if !errors.Is(err, blob.ErrStateConflict) {
							t.Fatalf("late upload=%v", err)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("late upload stuck")
					}
					if env.Observer.Count(t, env.Observer.Table("pangolin_blob", "objects"), "state='deleting'") != 1 {
						t.Fatal("cleanup failure lost durable metadata")
					}
					provider.failDelete.Store(false)
					clk.Advance(time.Second) // pass the late-write fence kept by the GC claim
					if report, err := reg.CollectOrphans(context.Background(), 10); err != nil || report.Deleted != 1 {
						t.Fatalf("GC recovery=%+v err=%v", report, err)
					}
					if exists, err := provider.Exists(ctx, key); err != nil || exists {
						t.Fatalf("recovered bytes=%v err=%v", exists, err)
					}
					return
				}
				reg, c, mgr, actors := setupBlob(t, env, blob.ContainerConfig{Name: "docs", StagingTTL: time.Minute}, blob.WithClock(clk), blob.WithOverwritePolicy(expiryPolicy{clock: clk}))
				ctx := actors.AsUser(t, "t-alpha", "alice")
				obj, err := c.Stage(ctx, "old", "text/plain", strings.NewReader("original"))
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "negative-gc-inside-rollback-has-no-physical-effect" {
					clk.Advance(2 * time.Minute)
					sentinel := errors.New("business rollback")
					err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
						if _, err := reg.CollectOrphans(work, 10); !errors.Is(err, blob.ErrStateConflict) {
							t.Errorf("GC allowed active UOW: %v", err)
						}
						return sentinel
					})
					if !errors.Is(err, sentinel) {
						t.Fatal(err)
					}
					if exists, err := c.Provider().Exists(ctx, obj.StorageKey); err != nil || !exists {
						t.Fatalf("rollback lost original bytes: %v %v", exists, err)
					}
					if env.Observer.Count(t, env.Observer.Table("pangolin_blob", "objects"), "state='staged'") != 1 {
						t.Fatal("rollback changed metadata")
					}
					return
				}
				if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error { _, err := c.Commit(work, obj.ID); return err }); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Overwrite(ctx, obj.ID, "new", "text/plain", strings.NewReader("replacement")); !errors.Is(err, blob.ErrStateConflict) {
					t.Fatalf("expired overwrite=%v", err)
				}
				_, reader, err := c.Open(ctx, obj.ID)
				if err != nil {
					t.Fatalf("old content unavailable: %v", err)
				}
				data, readErr := io.ReadAll(reader)
				closeErr := reader.Close()
				if readErr != nil || closeErr != nil || string(data) != "original" {
					t.Fatalf("old bytes=%q read=%v close=%v", data, readErr, closeErr)
				}
			})
		})
	}
}
