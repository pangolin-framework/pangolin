package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func uploadingObject(id string, now time.Time, lease time.Duration) blob.Object {
	until, exp := now.Add(lease), now.Add(time.Hour)
	return blob.Object{
		ID: id, Container: "docs", TenantID: "t-alpha", ScopeKind: "tenant", ScopeID: "t-alpha",
		LogicalName: id, StorageKey: "t-alpha/tenant/t-alpha/docs/" + id, ContentType: "text/plain",
		SizeBytes: 10, State: blob.StateUploading, UploadToken: "tok-" + id,
		UploadLeaseUntil: &until, ExpiresAt: &exp, CreatedAt: now,
	}
}

func reservedBytes(t *testing.T, env *ucharness.Env) int64 {
	t.Helper()
	var reserved int64
	q := "SELECT COALESCE(SUM(reserved_bytes), 0) FROM " + env.Observer.Table("pangolin_blob", "quotas")
	if err := env.Observer.Row(q).Scan(&reserved); err != nil {
		t.Fatalf("quota ledger: %v", err)
	}
	return reserved
}

type ctxBoundUpload struct {
	*blob.MemoryProvider
	entered chan string
}

func (p *ctxBoundUpload) Put(ctx context.Context, key string, _ io.Reader, _ int64, _ string) error {
	p.entered <- key
	<-ctx.Done()
	return ctx.Err()
}

type unreachableRenewal struct{ blob.MetadataStore }

func (unreachableRenewal) RenewUploadLease(context.Context, string, string, time.Time, time.Time) error {
	return errors.New("metadata database unreachable")
}

type deleteHookProvider struct {
	*blob.MemoryProvider
	onDelete func(key string)
}

func (p *deleteHookProvider) Delete(ctx context.Context, key string) error {
	if p.onDelete != nil {
		p.onDelete(key)
	}
	return p.MemoryProvider.Delete(ctx, key)
}

type faultCompleteStore struct {
	blob.MetadataStore
	mode       string
	abandonErr error
	lastID     string
}

func (s *faultCompleteStore) ReserveAndInsertUploading(ctx context.Context, obj blob.Object, limitBytes int64) error {
	s.lastID = obj.ID
	return s.MetadataStore.ReserveAndInsertUploading(ctx, obj, limitBytes)
}

func (s *faultCompleteStore) CompleteUpload(ctx context.Context, id, uploadToken string, now, stagedExpiresAt time.Time) error {
	switch s.mode {
	case "rollback-unknown":
		return errors.New("commit outcome unknown (rolled back)")
	case "commit-staged-unknown":
		if err := s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt); err != nil {
			return err
		}
		return errors.New("commit outcome unknown (staged committed)")
	case "commit-promoted-unknown":
		if err := s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt); err != nil {
			return err
		}
		if _, err := s.MetadataStore.Commit(ctx, id, "docs", "t-alpha", "tenant", "t-alpha", now); err != nil {
			return err
		}
		return errors.New("commit outcome unknown (promoted)")
	default:
		return s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt)
	}
}

func (s *faultCompleteStore) AbandonUpload(ctx context.Context, id, uploadToken string, now, lateWriteFenceUntil time.Time) error {
	if s.abandonErr != nil {
		return s.abandonErr
	}
	return s.MetadataStore.AbandonUpload(ctx, id, uploadToken, now, lateWriteFenceUntil)
}

// UC-BLB-11 (M-04/M-05, A-02/A-03/A-06): hard upload lease, crashed-uploader
// late writes, lease-loss cancellation, finalize fence re-verification,
// uploading lease protection against MarkDeleting, and ownership-verified
// CompleteUpload unknown-outcome cleanup on application and worker roles.
func TestUC_BLB_11_HardLeaseAndLateWriteFence(t *testing.T) {
	scenarios := []string{
		"boundary-hard-lease-tick-exact-expired-and-claimed",
		"negative-crashed-uploader-late-write-collected-after-fence",
		"happy-lease-loss-cancels-put-and-keeps-fenced-tombstone",
		"negative-finalize-orphan-preserves-extended-fence",
		"negative-mark-deleting-rejects-active-upload-lease",
		"boundary-complete-upload-unknown-outcome-verifies-ownership",
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.BlobMigration(env.Engine))
				clk := ucharness.NewDefaultClock()
				appStore, err := blobdb.NewStore(env.AppDB, env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				workerStore, err := blobdb.NewStore(env.WorkerDB, env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				ctx := ucharness.NewActors(t, env).AsUser(t, "t-alpha", "alice")
				objects := env.Observer.Table("pangolin_blob", "objects")
				p1 := env.Observer.Placeholder(1)
				switch scenario {
				case "boundary-hard-lease-tick-exact-expired-and-claimed":
					now := clk.Now().UTC()
					lease := now.Add(30 * time.Second)
					for _, id := range []string{"before", "exact", "expired", "claimed"} {
						if err := appStore.ReserveAndInsertUploading(ctx, uploadingObject(id, now, 30*time.Second), -1); err != nil {
							t.Fatal(err)
						}
					}
					if err := appStore.CompleteUpload(ctx, "before", "tok-before", lease.Add(-time.Millisecond), lease.Add(time.Hour)); err != nil {
						t.Fatalf("one tick before expiry=%v", err)
					}
					if err := appStore.CompleteUpload(ctx, "exact", "tok-exact", lease, lease.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("exact expiry=%v", err)
					}
					if claimed, err := workerStore.ClaimExpiredOrphan(context.Background(), "exact", lease, lease.Add(time.Minute)); err != nil || !claimed {
						t.Fatalf("exact expiry not reclaimable: %v %v", claimed, err)
					}
					after := lease.Add(time.Second)
					if err := appStore.CompleteUpload(ctx, "expired", "tok-expired", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("expired without GC=%v", err)
					}
					if claimed, err := workerStore.ClaimExpiredOrphan(context.Background(), "claimed", after, after.Add(time.Minute)); err != nil || !claimed {
						t.Fatalf("claim=%v %v", claimed, err)
					}
					if err := appStore.CompleteUpload(ctx, "claimed", "tok-claimed", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("after GC claim=%v", err)
					}
					if env.Observer.Count(t, objects, "id="+p1+" AND state='staged'", "before") != 1 ||
						env.Observer.Count(t, objects, "id="+p1+" AND state='uploading'", "expired") != 1 ||
						env.Observer.Count(t, objects, "state='deleting' AND upload_lease_until IS NOT NULL") != 2 {
						t.Fatal(env.Observer.DebugRows("SELECT id, state, upload_lease_until FROM " + objects))
					}
				case "negative-crashed-uploader-late-write-collected-after-fence":
					prov := blob.NewMemoryProvider()
					cfg := blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}
					gc := newBlobRegistry(t, env.WorkerDB, env, prov, cfg, blob.WithClock(clk))
					row := uploadingObject("crashed", clk.Now().UTC(), 30*time.Second)
					if err := appStore.ReserveAndInsertUploading(ctx, row, 100); err != nil {
						t.Fatal(err)
					}
					if reservedBytes(t, env) != 10 {
						t.Fatal("upload reservation missing")
					}
					clk.Advance(31 * time.Second)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Fenced != 1 || rep.Deleted != 0 {
						t.Fatalf("reclaim=%+v %v", rep, err)
					}
					if env.Observer.Count(t, objects, "id="+p1+" AND state='deleting' AND upload_lease_until IS NOT NULL", row.ID) != 1 || reservedBytes(t, env) != 0 {
						t.Fatal("reclaimed upload lost its tombstone or kept its quota")
					}
					// The crashed uploader's in-flight write lands; no uploader cleanup runs.
					if err := prov.Put(context.Background(), row.StorageKey, strings.NewReader("late"), 4, "text/plain"); err != nil {
						t.Fatal(err)
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Scanned != 0 {
						t.Fatalf("tombstone collected before fence: %+v %v", rep, err)
					}
					clk.Advance(30 * time.Second)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
						t.Fatalf("post-fence GC=%+v %v", rep, err)
					}
					if exists, err := prov.Exists(context.Background(), row.StorageKey); err != nil || exists {
						t.Fatalf("late bytes leaked: %v %v", exists, err)
					}
					if env.Observer.Count(t, objects, "id="+p1, row.ID) != 0 || reservedBytes(t, env) != 0 {
						t.Fatal("ledger not reconciled after final GC")
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Scanned != 0 {
						t.Fatalf("repeated GC not idempotent: %+v %v", rep, err)
					}
				case "happy-lease-loss-cancels-put-and-keeps-fenced-tombstone":
					prov := &ctxBoundUpload{MemoryProvider: blob.NewMemoryProvider(), entered: make(chan string, 1)}
					cfg := blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}
					user, err := blob.NewRegistry(prov, unreachableRenewal{appStore}, blob.WithClock(clk))
					if err != nil {
						t.Fatal(err)
					}
					if err := user.Register(cfg); err != nil {
						t.Fatal(err)
					}
					gc := newBlobRegistry(t, env.WorkerDB, env, prov, cfg, blob.WithClock(clk))
					c, _ := user.Container("docs")
					done := make(chan error, 1)
					go func() {
						_, err := c.Stage(ctx, "slow", "text/plain", bytes.NewBufferString("0123456789"))
						done <- err
					}()
					var key string
					select {
					case key = <-prov.entered:
					case <-time.After(5 * time.Second):
						t.Fatal("Put did not start")
					}
					clk.Advance(31 * time.Second)
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("Stage=%v, want cancelled Put", err)
						}
					case <-time.After(5 * time.Second):
						t.Fatal("Put kept running after lease loss")
					}
					if env.Observer.Count(t, objects, "state='deleting' AND upload_lease_until IS NOT NULL") != 1 || reservedBytes(t, env) != 0 {
						t.Fatal(env.Observer.DebugRows("SELECT id, state, upload_lease_until FROM " + objects))
					}
					clk.Advance(30 * time.Second)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
						t.Fatalf("post-fence GC=%+v %v", rep, err)
					}
					if exists, _ := prov.Exists(context.Background(), key); exists || env.Observer.Count(t, objects, "1=1") != 0 {
						t.Fatal("cancelled upload not reconciled")
					}
				case "negative-finalize-orphan-preserves-extended-fence":
					prov := &deleteHookProvider{MemoryProvider: blob.NewMemoryProvider()}
					cfg := blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}
					gc := newBlobRegistry(t, env.WorkerDB, env, prov, cfg, blob.WithClock(clk))
					row := uploadingObject("ext-fence", clk.Now().UTC(), 30*time.Second)
					if err := appStore.ReserveAndInsertUploading(ctx, row, 100); err != nil {
						t.Fatal(err)
					}
					clk.Advance(31 * time.Second)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Fenced != 1 || rep.Deleted != 0 {
						t.Fatalf("initial reclaim=%+v %v", rep, err)
					}
					// Advance past first fence, then extend fence concurrently after ListOrphans during physical Delete.
					clk.Advance(30 * time.Second)
					extended := clk.Now().UTC().Add(30 * time.Second)
					prov.onDelete = func(key string) {
						if key == row.StorageKey {
							prov.onDelete = nil
							if err := appStore.AbandonUpload(ctx, row.ID, row.UploadToken, clk.Now().UTC(), extended); err != nil {
								t.Errorf("AbandonUpload extend fence: %v", err)
							}
						}
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Scanned != 1 || rep.Deleted != 0 || rep.Failed != 0 {
						t.Fatalf("GC with extended fence=%+v %v, want Scanned=1 Deleted=0 Failed=0", rep, err)
					}
					if env.Observer.Count(t, objects, "id="+p1+" AND state='deleting' AND upload_lease_until IS NOT NULL", row.ID) != 1 || reservedBytes(t, env) != 0 {
						t.Fatal("extended tombstone deleted prematurely or quota drifted")
					}
					if err := prov.Put(context.Background(), row.StorageKey, strings.NewReader("late-ext"), 8, "text/plain"); err != nil {
						t.Fatal(err)
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Scanned != 0 {
						t.Fatalf("tombstone collected before extended fence: %+v %v", rep, err)
					}
					clk.Advance(30 * time.Second)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
						t.Fatalf("GC after extended fence=%+v %v", rep, err)
					}
					if exists, _ := prov.Exists(context.Background(), row.StorageKey); exists || env.Observer.Count(t, objects, "id="+p1, row.ID) != 0 || reservedBytes(t, env) != 0 {
						t.Fatal("late bytes or tombstone leaked after extended fence")
					}
				case "negative-mark-deleting-rejects-active-upload-lease":
					prov := blob.NewMemoryProvider()
					cfg := blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}
					user := newBlobRegistry(t, env.AppDB, env, prov, cfg, blob.WithClock(clk))
					gc := newBlobRegistry(t, env.WorkerDB, env, prov, cfg, blob.WithClock(clk))
					c, _ := user.Container("docs")
					row := uploadingObject("guarded-up", clk.Now().UTC(), 30*time.Second)
					if err := appStore.ReserveAndInsertUploading(ctx, row, 10); err != nil {
						t.Fatal(err)
					}
					if _, err := c.MarkDeleting(ctx, row.ID); !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("MarkDeleting on StateUploading=%v, want ErrStateConflict", err)
					}
					if err := c.DeleteRecord(ctx, row.ID); !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("DeleteRecord on StateUploading=%v, want ErrStateConflict", err)
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Scanned != 0 {
						t.Fatalf("GC enumerated active upload after rejected MarkDeleting: %+v %v", rep, err)
					}
					if env.Observer.Count(t, objects, "id="+p1+" AND state='uploading' AND upload_lease_until IS NOT NULL", row.ID) != 1 || reservedBytes(t, env) != 10 {
						t.Fatal("active upload lease or quota mutated by rejected MarkDeleting")
					}
				case "boundary-complete-upload-unknown-outcome-verifies-ownership":
					prov := blob.NewMemoryProvider()
					cfg := blob.ContainerConfig{Name: "docs", StagingTTL: time.Minute, UploadLease: 30 * time.Second, QuotaFeature: "q"}
					fault := &faultCompleteStore{MetadataStore: appStore}
					user, err := blob.NewRegistry(prov, fault, blob.WithClock(clk), blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 20, nil }))
					if err != nil {
						t.Fatal(err)
					}
					if err := user.Register(cfg); err != nil {
						t.Fatal(err)
					}
					gc := newBlobRegistry(t, env.WorkerDB, env, prov, blob.ContainerConfig{Name: "docs", StagingTTL: time.Minute, UploadLease: 30 * time.Second}, blob.WithClock(clk))
					c, _ := user.Container("docs")

					// 1. Rolled-back CompleteUpload unknown error -> cleaned immediately, quota 0.
					fault.mode = "rollback-unknown"
					if _, err := c.Stage(ctx, "rb", "text/plain", strings.NewReader("0123456789")); err == nil {
						t.Fatal("expected rollback-unknown error")
					}
					if exists, _ := prov.Exists(context.Background(), "t-alpha/tenant/t-alpha/docs/"+fault.lastID); exists || env.Observer.Count(t, objects, "id="+p1, fault.lastID) != 0 || reservedBytes(t, env) != 0 {
						t.Fatal("rollback-unknown not cleaned cleanly")
					}

					// 2. Committed-staged CompleteUpload unknown error -> AbandonUpload reclaims staged row + bytes + quota once.
					fault.mode = "commit-staged-unknown"
					if _, err := c.Stage(ctx, "st", "text/plain", strings.NewReader("0123456789")); err == nil {
						t.Fatal("expected commit-staged-unknown error")
					}
					if exists, _ := prov.Exists(context.Background(), "t-alpha/tenant/t-alpha/docs/"+fault.lastID); exists || env.Observer.Count(t, objects, "id="+p1, fault.lastID) != 0 || reservedBytes(t, env) != 0 {
						t.Fatal("commit-staged-unknown left dangling staged row, bytes or quota")
					}

					// 3. Promoted to StateCommitted before cleanup -> bytes and committed row preserved!
					fault.mode = "commit-promoted-unknown"
					if _, err := c.Stage(ctx, "cm", "text/plain", strings.NewReader("0123456789")); err == nil {
						t.Fatal("expected commit-promoted-unknown error")
					}
					committedID := fault.lastID
					if exists, _ := prov.Exists(context.Background(), "t-alpha/tenant/t-alpha/docs/"+committedID); !exists || env.Observer.Count(t, objects, "id="+p1+" AND state='committed'", committedID) != 1 || reservedBytes(t, env) != 10 {
						t.Fatal("commit-promoted-unknown lost committed bytes or quota")
					}

					// 4. Cleanup DB outage -> bytes retained while DB state unknown, then GC reconciles after StagingTTL.
					fault.mode, fault.abandonErr = "commit-staged-unknown", errors.New("cleanup db outage")
					if _, err := c.Stage(ctx, "outage", "text/plain", strings.NewReader("0123456789")); err == nil {
						t.Fatal("expected outage error")
					}
					outageID := fault.lastID
					if exists, _ := prov.Exists(context.Background(), "t-alpha/tenant/t-alpha/docs/"+outageID); !exists {
						t.Fatal("bytes deleted during DB outage without ownership confirmation")
					}
					fault.abandonErr = nil
					clk.Advance(2 * time.Minute)
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
						t.Fatalf("GC after outage=%+v %v", rep, err)
					}
					if exists, _ := prov.Exists(context.Background(), "t-alpha/tenant/t-alpha/docs/"+outageID); exists || env.Observer.Count(t, objects, "id="+p1, outageID) != 0 || reservedBytes(t, env) != 10 {
						t.Fatalf("outage reconciliation mismatch: reserved=%d", reservedBytes(t, env))
					}
				}
			})
		})
	}
}

// UC-BLB-12 (M-07): standalone Stage/Commit/Usage run as the application role.
// Cross-tenant access fails, the app role cannot sweep other tenants, and the
// PostgreSQL FORCE RLS policy itself (not only SQL predicates) hides foreign rows.
func TestUC_BLB_12_StandaloneStoreRunsAsApplicationRole(t *testing.T) {
	for _, scenario := range []string{"happy-own-tenant-stage-commit-usage", "negative-cross-tenant-standalone-access-has-no-effect", "boundary-only-worker-role-sweeps-across-tenants"} {
		t.Run(scenario, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				clk := ucharness.NewDefaultClock()
				cfg := blob.ContainerConfig{Name: "docs", StagingTTL: time.Minute}
				gc, c, mgr, actors := setupBlob(t, env, cfg, blob.WithClock(clk))
				alpha := actors.AsUser(t, "t-alpha", "alice")
				beta := actors.AsUser(t, "t-beta", "bob")
				objects := env.Observer.Table("pangolin_blob", "objects")
				staged, err := c.Stage(alpha, "secret", "text/plain", strings.NewReader("alpha-secret"))
				if err != nil {
					t.Fatalf("app-role Stage: %v", err)
				}
				switch scenario {
				case "happy-own-tenant-stage-commit-usage":
					if err := mgr.Within(alpha, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error { _, err := c.Commit(work, staged.ID); return err }); err != nil {
						t.Fatal(err)
					}
					if usage, err := c.Usage(alpha); err != nil || usage.CommittedBytes != int64(len("alpha-secret")) || usage.ObjectCount != 1 {
						t.Fatalf("own usage=%+v %v", usage, err)
					}
				case "negative-cross-tenant-standalone-access-has-no-effect":
					if _, err := c.Commit(beta, staged.ID); !errors.Is(err, blob.ErrNotFound) && !errors.Is(err, blob.ErrStateConflict) {
						t.Fatalf("beta standalone Commit=%v", err)
					}
					if usage, err := c.Usage(beta); err != nil || usage != (blob.UsageSummary{}) {
						t.Fatalf("beta usage leaked alpha bytes: %+v %v", usage, err)
					}
					if env.Engine == ucharness.Postgres {
						assertAppRoleRLSHidesForeignRows(t, env, staged.ID)
					}
					if env.Observer.Count(t, objects, "id="+env.Observer.Placeholder(1)+" AND state='staged'", staged.ID) != 1 {
						t.Fatal("cross-tenant attempt changed alpha metadata")
					}
				case "boundary-only-worker-role-sweeps-across-tenants":
					clk.Advance(2 * time.Minute)
					appStore, err := blobdb.NewStore(env.AppDB, env.Dialect)
					if err != nil {
						t.Fatal(err)
					}
					visible, err := appStore.ListOrphans(context.Background(), clk.Now(), 10)
					if err != nil {
						t.Fatal(err)
					}
					if env.Engine == ucharness.Postgres && len(visible) != 0 {
						t.Fatalf("unscoped app role saw %d foreign rows", len(visible))
					}
					if rep, err := gc.CollectOrphans(context.Background(), 10); err != nil || rep.Deleted != 1 {
						t.Fatalf("worker sweep=%+v %v", rep, err)
					}
				}
			})
		})
	}
}

func assertAppRoleRLSHidesForeignRows(t *testing.T, env *ucharness.Env, alphaID string) {
	t.Helper()
	tx, err := env.AppDB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var role string
	if err := tx.QueryRowContext(t.Context(), "SELECT current_user").Scan(&role); err != nil || role != "pangolin_app" {
		t.Fatalf("AppDB role=%q err=%v", role, err)
	}
	// No tenant setting: FORCE RLS exposes nothing.
	var n int
	if err := tx.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pangolin_blob.objects").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unscoped app role sees %d rows err=%v", n, err)
	}
	if _, err := tx.ExecContext(t.Context(), "SELECT set_config('app.tenant_id','t-beta',true), set_config('app.scope_kind','tenant',true), set_config('app.scope_id','t-beta',true)"); err != nil {
		t.Fatal(err)
	}
	// Predicate-free statements: only the policy can hide alpha's rows.
	if err := tx.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pangolin_blob.objects").Scan(&n); err != nil || n != 0 {
		t.Fatalf("beta sees %d foreign object rows err=%v", n, err)
	}
	if err := tx.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pangolin_blob.objects WHERE id = $1", alphaID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("beta sees alpha object by id: %d err=%v", n, err)
	}
	if err := tx.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pangolin_blob.quotas").Scan(&n); err != nil || n != 0 {
		t.Fatalf("beta sees %d foreign quota rows err=%v", n, err)
	}
	res, err := tx.ExecContext(t.Context(), "UPDATE pangolin_blob.objects SET state='deleting'")
	if err != nil {
		t.Fatal(err)
	}
	if affected, _ := res.RowsAffected(); affected != 0 {
		t.Fatalf("beta updated %d foreign rows", affected)
	}
	if _, err := tx.ExecContext(t.Context(), "UPDATE pangolin_blob.quotas SET reserved_bytes = 0"); err != nil {
		t.Fatal(err)
	}
	// A fresh key isolates the WITH CHECK policy from primary-key conflicts.
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO pangolin_blob.quotas(container, tenant_id, reserved_bytes) VALUES('forged','t-alpha',0)"); err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Fatalf("beta forged alpha quota row: %v", err)
	}
}
