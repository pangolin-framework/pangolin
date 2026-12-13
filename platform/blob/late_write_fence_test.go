package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

func blobStores(t *testing.T) map[string]func(*testing.T) blob.MetadataStore {
	t.Helper()
	return map[string]func(*testing.T) blob.MetadataStore{
		"memory": func(*testing.T) blob.MetadataStore { return blob.NewMemoryMetadataStore() },
		"sqlite": func(t *testing.T) blob.MetadataStore { _, st := openTestBlobSQLite(t); return st },
	}
}

func uploadingRow(id string, now, leaseUntil time.Time) blob.Object {
	exp := now.Add(time.Hour)
	return blob.Object{
		ID: id, Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: id, StorageKey: "t1/tenant/t1/docs/" + id, ContentType: "text/plain",
		SizeBytes: 10, State: blob.StateUploading, UploadToken: "tok-" + id,
		UploadLeaseUntil: &leaseUntil, ExpiresAt: &exp, CreatedAt: now,
	}
}

// M-05: the upload lease is a hard lease. Promotion requires lease > now and
// reclamation requires lease <= now, so exactly one of them can win.
func TestReviewCompleteUploadHardLeaseBoundaries(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			t0 := clock.SentinelTime.UTC()
			lease := t0.Add(30 * time.Second)
			for _, id := range []string{"before", "exact", "expired", "claimed"} {
				if err := st.ReserveAndInsertUploading(ctx, uploadingRow(id, t0, lease), -1); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.CompleteUpload(ctx, "before", "tok-before", lease.Add(-time.Millisecond), lease.Add(time.Hour)); err != nil {
				t.Fatalf("one tick before expiry = %v, want promotion", err)
			}
			if err := st.CompleteUpload(ctx, "exact", "tok-exact", lease, lease.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("exact expiry = %v, want ErrStateConflict", err)
			}
			if claimed, err := st.ClaimExpiredOrphan(ctx, "exact", lease, lease.Add(time.Minute)); err != nil || !claimed {
				t.Fatalf("exact expiry must be reclaimable: %v %v", claimed, err)
			}
			after := lease.Add(time.Second)
			if err := st.CompleteUpload(ctx, "expired", "tok-expired", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("expired lease without GC = %v, want ErrStateConflict", err)
			}
			if obj, ok, err := st.Get(ctx, "expired", "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateUploading {
				t.Fatalf("rejected promotion changed the row: %+v %v %v", obj, ok, err)
			}
			if claimed, err := st.ClaimExpiredOrphan(ctx, "claimed", after, after.Add(time.Minute)); err != nil || !claimed {
				t.Fatalf("claim = %v %v", claimed, err)
			}
			if err := st.CompleteUpload(ctx, "claimed", "tok-claimed", after, after.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("promotion after GC claim = %v, want ErrStateConflict", err)
			}
			if obj, ok, err := st.Get(ctx, "before", "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateStaged {
				t.Fatalf("promoted row = %+v %v %v", obj, ok, err)
			}
		})
	}
}

// M-04: an uploader crashes after GC reclaimed its expired row and its Put lands
// afterwards. No uploader cleanup runs; the fenced tombstone alone must lead GC
// to delete the late bytes, and the quota ledger must stay consistent.
func TestReviewLateWriteAfterGCSurvivesUploaderCrash(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			st := open(t)
			clk := clock.NewFake(clock.SentinelTime)
			prov := blob.NewMemoryProvider()
			reg, err := blob.NewRegistry(prov, st, blob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}); err != nil {
				t.Fatal(err)
			}
			ctx := tenantScope(t, "t1")
			gcCtx := context.Background()
			now := clk.Now().UTC()
			row := uploadingRow("crashed", now, now.Add(30*time.Second))
			if err := st.ReserveAndInsertUploading(gcCtx, row, 100); err != nil {
				t.Fatal(err)
			}

			clk.Advance(31 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Fenced != 1 || rep.Deleted != 0 {
				t.Fatalf("reclaim = %+v %v", rep, err)
			}
			if obj, ok, err := st.Get(gcCtx, row.ID, "docs", "t1", "tenant", "t1"); err != nil || !ok || obj.State != blob.StateDeleting || obj.UploadLeaseUntil == nil {
				t.Fatalf("reclaimed upload lost its fenced tombstone: %+v %v %v", obj, ok, err)
			}
			c, _ := reg.Container("docs")
			if u, err := c.Usage(ctx); err != nil || u.StagedBytes != 0 {
				t.Fatalf("reclaim did not release quota: %+v %v", u, err)
			}

			// The crashed uploader's in-flight remote write completes now.
			if err := prov.Put(gcCtx, row.StorageKey, bytes.NewBufferString("late bytes"), 10, "text/plain"); err != nil {
				t.Fatal(err)
			}
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Scanned != 0 {
				t.Fatalf("fenced tombstone collected early: %+v %v", rep, err)
			}

			clk.Advance(30 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Deleted != 1 || rep.Failed != 0 {
				t.Fatalf("post-fence GC = %+v %v", rep, err)
			}
			if exists, err := prov.Exists(gcCtx, row.StorageKey); err != nil || exists {
				t.Fatalf("late bytes leaked after crash: exists=%v err=%v", exists, err)
			}
			if _, ok, err := st.Get(gcCtx, row.ID, "docs", "t1", "tenant", "t1"); err != nil || ok {
				t.Fatalf("tombstone not removed after final GC: %v %v", ok, err)
			}
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Scanned != 0 {
				t.Fatalf("repeated GC not idempotent: %+v %v", rep, err)
			}
			// The released reservation is reusable up to the full hard limit.
			if err := st.ReserveAndInsertUploading(gcCtx, uploadingRow("after", clk.Now(), clk.Now().Add(time.Minute)), 10); err != nil {
				t.Fatalf("quota ledger drifted after reclaim: %v", err)
			}
		})
	}
}

type ctxBoundPutProvider struct {
	*blob.MemoryProvider
	entered chan string
}

func (p *ctxBoundPutProvider) Put(ctx context.Context, key string, _ io.Reader, _ int64, _ string) error {
	p.entered <- key
	<-ctx.Done()
	return ctx.Err()
}

type failingRenewStore struct{ blob.MetadataStore }

func (failingRenewStore) RenewUploadLease(context.Context, string, string, time.Time, time.Time) error {
	return errors.New("metadata database unreachable")
}

// M-04: a live uploader that can no longer confirm its lease must stop writing,
// and its unknown Put outcome must leave a fenced tombstone with quota released.
func TestReviewStageCancelsPutWhenLeaseCannotBeConfirmed(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			inner := open(t)
			clk := clock.NewFake(clock.SentinelTime)
			prov := &ctxBoundPutProvider{MemoryProvider: blob.NewMemoryProvider(), entered: make(chan string, 1)}
			reg, err := blob.NewRegistry(prov, failingRenewStore{inner}, blob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}); err != nil {
				t.Fatal(err)
			}
			c, _ := reg.Container("docs")
			ctx := tenantScope(t, "t1")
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
			clk.Advance(15 * time.Second) // renewal fails, lease still confirmed until +30s
			select {
			case err := <-done:
				t.Fatalf("Put cancelled while the lease was still valid: %v", err)
			default:
			}
			clk.Advance(16 * time.Second)
			var stageErr error
			select {
			case stageErr = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Put kept running after the lease could not be confirmed")
			}
			if !errors.Is(stageErr, context.Canceled) {
				t.Fatalf("Stage err = %v, want cancelled Put", stageErr)
			}
			if exists, _ := prov.Exists(context.Background(), key); exists {
				t.Fatal("cancelled Put left bytes")
			}
			if u, err := c.Usage(ctx); err != nil || u.StagedBytes != 0 {
				t.Fatalf("quota not released: %+v %v", u, err)
			}
			if early, err := inner.ListOrphans(context.Background(), clk.Now(), 10); err != nil || len(early) != 0 {
				t.Fatalf("fenced tombstone visible before fence: %+v %v", early, err)
			}
			clk.Advance(30 * time.Second)
			if left, err := inner.ListOrphans(context.Background(), clk.Now(), 10); err != nil || len(left) != 1 || left[0].StorageKey != key {
				t.Fatalf("unknown Put outcome lost its tombstone: %+v %v", left, err)
			}
		})
	}
}

type hookDeleteProvider struct {
	*blob.MemoryProvider
	onDelete func(key string)
}

func (p *hookDeleteProvider) Delete(ctx context.Context, key string) error {
	if p.onDelete != nil {
		p.onDelete(key)
	}
	return p.MemoryProvider.Delete(ctx, key)
}

// A-02 + A-03: FinalizeOrphan refuses to remove a tombstone whose late-write
// fence was extended after ListOrphans; DeleteRecord and MarkDeleting never
// bypass an active upload lease or late-write fence.
func TestReviewFinalizeOrphanAndMarkDeletingPreserveActiveFences(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			st := open(t)
			clk := clock.NewFake(clock.SentinelTime)
			ctx := tenantScope(t, "t1")
			gcCtx := context.Background()
			now := clk.Now().UTC()

			// A-03: MarkDeleting and Container.DeleteRecord reject StateUploading
			// without clearing UploadToken, UploadLeaseUntil or releasing quota.
			up := uploadingRow("active-up", now, now.Add(30*time.Second))
			if err := st.ReserveAndInsertUploading(gcCtx, up, 10); err != nil {
				t.Fatal(err)
			}
			var extProv *hookDeleteProvider
			extProv = &hookDeleteProvider{MemoryProvider: blob.NewMemoryProvider()}
			reg, err := blob.NewRegistry(extProv, st, blob.WithClock(clk))
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Register(blob.ContainerConfig{Name: "docs", UploadLease: 30 * time.Second}); err != nil {
				t.Fatal(err)
			}
			c, _ := reg.Container("docs")
			if _, err := c.MarkDeleting(ctx, up.ID); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("MarkDeleting on StateUploading = %v, want ErrStateConflict", err)
			}
			if err := c.DeleteRecord(ctx, up.ID); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("Container.DeleteRecord on StateUploading = %v, want ErrStateConflict", err)
			}
			// Quota is still reserved (limit 10 full), and GC does not enumerate active-up.
			if err := st.ReserveAndInsertUploading(gcCtx, uploadingRow("over-quota", now, now.Add(30*time.Second)), 10); !errors.Is(err, blob.ErrQuotaExceeded) {
				t.Fatalf("quota prematurely released on rejected MarkDeleting: %v", err)
			}
			if orphans, err := st.ListOrphans(gcCtx, now, 10); err != nil || len(orphans) != 0 {
				t.Fatalf("active upload listed as orphan: %+v %v", orphans, err)
			}

			// Reclaim active-up after its lease expires -> fenced tombstone at +61s.
			clk.Advance(31 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Fenced != 1 || rep.Deleted != 0 {
				t.Fatalf("first GC = %+v %v", rep, err)
			}
			// Direct store.DeleteRecord and Container.DeleteRecord must NOT delete a fenced tombstone!
			if err := st.DeleteRecord(gcCtx, up.ID); err != nil {
				t.Fatal(err)
			}
			if err := c.DeleteRecord(ctx, up.ID); !errors.Is(err, blob.ErrStateConflict) {
				t.Fatalf("Container.DeleteRecord on active fence = %v, want ErrStateConflict", err)
			}
			if got, ok, err := st.Get(gcCtx, up.ID, "docs", "t1", "tenant", "t1"); err != nil || !ok || got.UploadLeaseUntil == nil {
				t.Fatalf("fenced tombstone bypassed: %+v %v %v", got, ok, err)
			}

			// A-02: Advance to fence expiry (+61s). During GC's physical Delete,
			// late uploader cleanup calls AbandonUpload and extends the fence to +91s!
			clk.Advance(30 * time.Second)
			extendedFence := clk.Now().UTC().Add(30 * time.Second)
			extProv.onDelete = func(key string) {
				if key == up.StorageKey {
					extProv.onDelete = nil
					if err := st.AbandonUpload(gcCtx, up.ID, up.UploadToken, clk.Now().UTC(), extendedFence); err != nil {
						t.Errorf("concurrent AbandonUpload fence extension: %v", err)
					}
				}
			}
			rep, err := reg.CollectOrphans(gcCtx, 10)
			if err != nil || rep.Scanned != 1 || rep.Deleted != 0 || rep.Failed != 0 {
				t.Fatalf("GC during fence extension = %+v %v, want Scanned=1 Deleted=0 Failed=0", rep, err)
			}
			got, ok, err := st.Get(gcCtx, up.ID, "docs", "t1", "tenant", "t1")
			if err != nil || !ok || got.State != blob.StateDeleting || got.UploadLeaseUntil == nil || !got.UploadLeaseUntil.UTC().Equal(extendedFence) {
				t.Fatalf("extended fence tombstone lost: %+v %v %v", got, ok, err)
			}
			// Late write lands before extendedFence (+91s); next sweep after +91s reclaims both bytes and record!
			if err := extProv.Put(gcCtx, up.StorageKey, bytes.NewBufferString("late-after-extend"), 17, "text/plain"); err != nil {
				t.Fatal(err)
			}
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Scanned != 0 {
				t.Fatalf("GC before extended fence = %+v %v", rep, err)
			}
			clk.Advance(30 * time.Second)
			if rep, err := reg.CollectOrphans(gcCtx, 10); err != nil || rep.Deleted != 1 {
				t.Fatalf("GC after extended fence = %+v %v", rep, err)
			}
			if exists, _ := extProv.Exists(gcCtx, up.StorageKey); exists {
				t.Fatal("late bytes survived post-extension sweep")
			}
			if _, ok, _ := st.Get(gcCtx, up.ID, "docs", "t1", "tenant", "t1"); ok {
				t.Fatal("tombstone survived post-extension sweep")
			}
			if _, err := st.FinalizeOrphan(gcCtx, "", nil, clk.Now()); !errors.Is(err, blob.ErrInvalid) {
				t.Fatalf("FinalizeOrphan empty id = %v, want ErrInvalid", err)
			}
			if reg.OverwritePolicy() != nil {
				t.Fatalf("expected nil OverwritePolicy, got %v", reg.OverwritePolicy())
			}
			// Container.DeleteRecord succeeds on a fenced tombstone once its fence has expired.
			expUp := uploadingRow("expired-fence-del", clk.Now().UTC(), clk.Now().UTC().Add(30*time.Second))
			if err := st.ReserveAndInsertUploading(gcCtx, expUp, -1); err != nil {
				t.Fatal(err)
			}
			if err := st.AbandonUpload(gcCtx, expUp.ID, expUp.UploadToken, clk.Now().UTC(), clk.Now().UTC().Add(10*time.Second)); err != nil {
				t.Fatal(err)
			}
			clk.Advance(11 * time.Second)
			if err := c.DeleteRecord(ctx, expUp.ID); err != nil {
				t.Fatalf("Container.DeleteRecord after fence expiry = %v", err)
			}
		})
	}
}

type ambiguousCompleteStore struct {
	blob.MetadataStore
	mode       string // "rollback-unknown", "commit-staged-unknown", "commit-promoted-unknown", "outage"
	abandonErr error
	lastID     string
}

func (s *ambiguousCompleteStore) ReserveAndInsertUploading(ctx context.Context, obj blob.Object, limitBytes int64) error {
	s.lastID = obj.ID
	return s.MetadataStore.ReserveAndInsertUploading(ctx, obj, limitBytes)
}

func (s *ambiguousCompleteStore) CompleteUpload(ctx context.Context, id, uploadToken string, now, stagedExpiresAt time.Time) error {
	switch s.mode {
	case "rollback-unknown":
		return errors.New("network drop before commit")
	case "commit-staged-unknown":
		if err := s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt); err != nil {
			return err
		}
		return errors.New("network drop after commit")
	case "commit-promoted-unknown":
		if err := s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt); err != nil {
			return err
		}
		if _, err := s.MetadataStore.Commit(ctx, id, "docs", "t1", "tenant", "t1", now); err != nil {
			return err
		}
		return errors.New("network drop after downstream commit")
	default:
		return s.MetadataStore.CompleteUpload(ctx, id, uploadToken, now, stagedExpiresAt)
	}
}

func (s *ambiguousCompleteStore) AbandonUpload(ctx context.Context, id, uploadToken string, now, lateWriteFenceUntil time.Time) error {
	if s.abandonErr != nil {
		return s.abandonErr
	}
	return s.MetadataStore.AbandonUpload(ctx, id, uploadToken, now, lateWriteFenceUntil)
}

// A-06: CompleteUpload unknown outcomes verify cleanup ownership before
// deleting physical bytes, protecting committed rows and DB-outage states while
// releasing quota cleanly on unreturned uploads.
func TestReviewCompleteUploadUnknownOutcomeCleanupOwnership(t *testing.T) {
	for name, open := range blobStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := tenantScope(t, "t1")
			gcCtx := context.Background()

			// 1. Underlying CompleteUpload rolled back -> cleanup confirms ownership and removes bytes + quota.
			st1 := open(t)
			prov1 := blob.NewMemoryProvider()
			wrap1 := &ambiguousCompleteStore{MetadataStore: st1, mode: "rollback-unknown"}
			reg1, _ := blob.NewRegistry(prov1, wrap1, blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 10, nil }))
			_ = reg1.Register(blob.ContainerConfig{Name: "docs", QuotaFeature: "q"})
			c1, _ := reg1.Container("docs")
			if _, err := c1.Stage(ctx, "rb.txt", "text/plain", bytes.NewBufferString("0123456789")); err == nil {
				t.Fatal("expected rollback-unknown error")
			}
			if _, ok, _ := st1.Get(gcCtx, wrap1.lastID, "docs", "t1", "tenant", "t1"); ok {
				t.Fatal("rolled-back unknown upload left record")
			}
			if exists, _ := prov1.Exists(gcCtx, "t1/tenant/t1/docs/"+wrap1.lastID); exists {
				t.Fatal("rolled-back unknown upload left physical bytes")
			}
			// Full 10-byte quota is immediately reusable!
			wrap1.mode = ""
			if _, err := c1.Stage(ctx, "ok.txt", "text/plain", bytes.NewBufferString("0123456789")); err != nil {
				t.Fatalf("quota leaked after rollback-unknown: %v", err)
			}

			// 2. Underlying CompleteUpload committed StateStaged, Stage returns error -> AbandonUpload reclaims staged row + bytes + quota!
			st2 := open(t)
			prov2 := blob.NewMemoryProvider()
			wrap2 := &ambiguousCompleteStore{MetadataStore: st2, mode: "commit-staged-unknown"}
			reg2, _ := blob.NewRegistry(prov2, wrap2, blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 10, nil }))
			_ = reg2.Register(blob.ContainerConfig{Name: "docs", QuotaFeature: "q"})
			c2, _ := reg2.Container("docs")
			if _, err := c2.Stage(ctx, "st.txt", "text/plain", bytes.NewBufferString("0123456789")); err == nil {
				t.Fatal("expected commit-staged-unknown error")
			}
			if _, ok, _ := st2.Get(gcCtx, wrap2.lastID, "docs", "t1", "tenant", "t1"); ok {
				t.Fatal("unreturned staged upload left dangling metadata")
			}
			if exists, _ := prov2.Exists(gcCtx, "t1/tenant/t1/docs/"+wrap2.lastID); exists {
				t.Fatal("unreturned staged upload left physical bytes")
			}
			wrap2.mode = ""
			if _, err := c2.Stage(ctx, "ok2.txt", "text/plain", bytes.NewBufferString("0123456789")); err != nil {
				t.Fatalf("quota leaked after commit-staged-unknown: %v", err)
			}

			// 3. Underlying CompleteUpload committed AND row was promoted to StateCommitted -> bytes MUST NOT be deleted!
			st3 := open(t)
			prov3 := blob.NewMemoryProvider()
			wrap3 := &ambiguousCompleteStore{MetadataStore: st3, mode: "commit-promoted-unknown"}
			reg3, _ := blob.NewRegistry(prov3, wrap3)
			_ = reg3.Register(blob.ContainerConfig{Name: "docs"})
			c3, _ := reg3.Container("docs")
			if _, err := c3.Stage(ctx, "cm.txt", "text/plain", bytes.NewBufferString("committed!")); err == nil {
				t.Fatal("expected commit-promoted-unknown error")
			}
			if exists, _ := prov3.Exists(gcCtx, "t1/tenant/t1/docs/"+wrap3.lastID); !exists {
				t.Fatal("DATA LOSS: cleanupUpload deleted physical bytes of StateCommitted row!")
			}
			if _, rc, err := c3.Open(ctx, wrap3.lastID); err != nil {
				t.Fatalf("Open committed object failed: %v", err)
			} else {
				_ = rc.Close()
			}

			// 4. Cleanup DB outage -> bytes MUST NOT be deleted while DB state is unconfirmed; GC reconciles after recovery.
			st4 := open(t)
			clk4 := clock.NewFake(clock.SentinelTime)
			prov4 := blob.NewMemoryProvider()
			wrap4 := &ambiguousCompleteStore{MetadataStore: st4, mode: "commit-staged-unknown", abandonErr: errors.New("db outage")}
			reg4, _ := blob.NewRegistry(prov4, wrap4, blob.WithClock(clk4))
			_ = reg4.Register(blob.ContainerConfig{Name: "docs", StagingTTL: time.Minute})
			c4, _ := reg4.Container("docs")
			if _, err := c4.Stage(ctx, "outage.txt", "text/plain", bytes.NewBufferString("staged-bytes")); err == nil {
				t.Fatal("expected outage error")
			}
			if exists, _ := prov4.Exists(gcCtx, "t1/tenant/t1/docs/"+wrap4.lastID); !exists {
				t.Fatal("cleanupUpload deleted bytes during DB outage without confirming ownership")
			}
			wrap4.abandonErr = nil
			clk4.Advance(2 * time.Minute)
			if rep, err := reg4.CollectOrphans(gcCtx, 10); err != nil || rep.Deleted != 1 {
				t.Fatalf("GC reconciliation after DB outage = %+v %v", rep, err)
			}
			if exists, _ := prov4.Exists(gcCtx, "t1/tenant/t1/docs/"+wrap4.lastID); exists {
				t.Fatal("GC did not reconcile bytes after DB recovery")
			}
		})
	}
}
