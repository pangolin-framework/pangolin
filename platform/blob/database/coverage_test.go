package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type uowScopeProv struct{}

func (uowScopeProv) Kinds() []string { return []string{"tenant"} }
func (uowScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteBlobStoreUOWAndErrorBranches(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uowblob.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"blob": blobdb.MigrationsFor(d.Engine)}), 4700003, 5000000)
	ctx := context.Background()
	_ = r.Apply(ctx, []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}})

	st, _ := blobdb.NewStore(res.Pool(), d)
	if err := st.ReserveAndInsertUploading(ctx, blob.Object{}, -1); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}

	// Exercise UOW transaction path (exec & queryRow using database.Current(ctx)).
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	scopedCtx, _ := sreg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	obj := blob.Object{
		ID: "u1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "f.txt", StorageKey: "t1/tenant/t1/docs/u1", ContentType: "text/plain",
		SizeBytes: 10, SHA256: "h", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, obj, -1); err != nil {
		t.Fatal(err)
	}
	var closedCtx context.Context
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		closedCtx = txCtx
		if _, err := st.Commit(txCtx, "u1", "docs", "t1", "tenant", "t1", now); err != nil {
			return err
		}
		// Usage inside UOW must execute via UOW executor so PG FORCE RLS sees transaction settings!
		if u, err := st.Usage(txCtx, "docs", "t1"); err != nil || u.CommittedBytes != 10 || u.ObjectCount != 1 {
			t.Fatalf("UOW Usage: %+v %v", u, err)
		}
		if _, err := st.MarkDeletingIfCommitted(txCtx, "u1", "docs", "t1", "tenant", "t1"); err != nil {
			return err
		}
		// Second MarkDeletingIfCommitted must return ErrStateConflict!
		if _, err := st.MarkDeletingIfCommitted(txCtx, "u1", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrStateConflict) {
			t.Fatalf("expected ErrStateConflict on second MarkDeletingIfCommitted, got %v", err)
		}
		// Idempotent MarkDeleting on already-deleting row (MySQL RowsAffected == 0 case) must succeed!
		if _, err := st.MarkDeleting(txCtx, "u1", "docs", "t1", "tenant", "t1"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkDeletingIfCommitted(ctx, "missing", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// DB-UOW: closed UOW context MUST fail closed with uow.ErrClosed on EVERY method!
	if err := st.ReserveAndInsertUploading(closedCtx, obj, -1); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ReserveAndInsertUploading closed UOW: %v", err)
	}
	if _, err := st.Commit(closedCtx, "u1", "docs", "t1", "tenant", "t1", now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Commit closed UOW: %v", err)
	}
	if _, _, err := st.Get(closedCtx, "u1", "docs", "t1", "tenant", "t1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Get closed UOW: %v", err)
	}
	if _, err := st.MarkDeleting(closedCtx, "u1", "docs", "t1", "tenant", "t1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("MarkDeleting closed UOW: %v", err)
	}
	if _, err := st.MarkDeletingIfCommitted(closedCtx, "u1", "docs", "t1", "tenant", "t1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("MarkDeletingIfCommitted closed UOW: %v", err)
	}
	if err := st.DeleteRecord(closedCtx, "u1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("DeleteRecord closed UOW: %v", err)
	}
	if _, err := st.FinalizeOrphan(closedCtx, "u1", nil, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("FinalizeOrphan closed UOW: %v", err)
	}
	if _, err := st.FinalizeOrphan(ctx, "", nil, now); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("FinalizeOrphan empty id: %v", err)
	}
	if err := st.AbandonUpload(ctx, "", "tok", now, now); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("AbandonUpload empty id: %v", err)
	}
	if err := st.AbandonUpload(ctx, "missing", "tok", now, now); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("AbandonUpload missing: %v", err)
	}
	if err := st.AbandonUpload(closedCtx, "u1", "tok", now, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("AbandonUpload closed UOW: %v", err)
	}
	if _, err := st.Replace(closedCtx, obj, obj, false, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Replace closed UOW: %v", err)
	}
	if _, err := st.Replace(ctx, obj, obj, false, now); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("Replace identical id: %v", err)
	}

	// Cover AbandonUpload on committed row (ErrStateConflict) and Replace preserve=true / missing staged conflict.
	lease := now.Add(time.Minute)
	upA := blob.Object{
		ID: "ra", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "ra.txt", StorageKey: "t1/tenant/t1/docs/ra", ContentType: "text/plain",
		SizeBytes: 4, SHA256: "h", State: blob.StateUploading, UploadToken: "tok-ra",
		UploadLeaseUntil: &lease, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, upA, 100); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteUpload(ctx, "ra", "tok-ra", now, exp); err != nil {
		t.Fatal(err)
	}
	cmA, err := st.Commit(ctx, "ra", "docs", "t1", "tenant", "t1", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AbandonUpload(ctx, "ra", "tok-ra", now, lease); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("AbandonUpload on committed row = %v, want ErrStateConflict", err)
	}
	if _, err := st.Replace(ctx, cmA, blob.Object{ID: "missing-staged", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1"}, true, now); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("Replace missing staged = %v, want ErrStateConflict", err)
	}
	upB := upA
	upB.ID, upB.StorageKey, upB.UploadToken = "rb", "t1/tenant/t1/docs/rb", "tok-rb"
	if err := st.ReserveAndInsertUploading(ctx, upB, 100); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteUpload(ctx, "rb", "tok-rb", now, exp); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Replace(ctx, cmA, upB, true, now); err != nil {
		t.Fatalf("Replace preserve=true = %v", err)
	}
	if _, err := st.ListOrphans(closedCtx, now, 10); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListOrphans closed UOW: %v", err)
	}
	if _, err := st.Usage(closedCtx, "docs", "t1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Usage closed UOW: %v", err)
	}

	// Corrupted timestamps must return parse errors rather than swallowing them.
	_, _ = res.Pool().Exec("UPDATE pangolin_blob_objects SET committed_at = 'bad-ts' WHERE id = 'u1'")
	if _, _, err := st.Get(ctx, "u1", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected parse error for bad committed_at")
	}
	_, _ = res.Pool().Exec("UPDATE pangolin_blob_objects SET created_at = 'bad-ts' WHERE id = 'u1'")
	if _, _, err := st.Get(ctx, "u1", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected parse error for bad created_at")
	}
	_, _ = res.Pool().Exec("UPDATE pangolin_blob_objects SET expires_at = 'bad-ts' WHERE id = 'u1'")
	if _, _, err := st.Get(ctx, "u1", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected parse error for bad expires_at")
	}
	if _, err := st.Commit(ctx, "missing", "docs", "t1", "tenant", "t1", now); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := st.MarkDeleting(ctx, "missing", "docs", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatal(err)
	}
	if _, ok, err := st.Get(ctx, "missing", "docs", "t1", "tenant", "t1"); err != nil || ok {
		t.Fatal(ok, err)
	}

	// Closed DB errors.
	_ = res.Pool().Close()
	if err := st.ReserveAndInsertUploading(ctx, obj, -1); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.Commit(ctx, "u1", "docs", "t1", "tenant", "t1", now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.MarkDeleting(ctx, "u1", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListOrphans(ctx, now, 10); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.Usage(ctx, "docs", "t1"); err == nil {
		t.Fatal("expected error")
	}
}

func TestSQLiteBlobStoreReadOnlyAndAdditionalErrorBranches(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uowblob_extra.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"blob": blobdb.MigrationsFor(d.Engine)}), 4700003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}}); err != nil {
		t.Fatal(err)
	}

	st, err := blobdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	if err != nil {
		t.Fatal(err)
	}
	scopedCtx, err := sreg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	lease := now.Add(5 * time.Minute)
	exp := now.Add(time.Hour)

	// 1. Zero-byte staged object exercises releaseQuotaWith(sizeBytes <= 0) on MarkDeleting.
	zeroObj := blob.Object{
		ID: "zero-1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "empty.txt", StorageKey: "t1/tenant/t1/docs/zero-1", ContentType: "text/plain",
		SizeBytes: 0, SHA256: "e3b0c442", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, zeroObj, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkDeleting(ctx, "zero-1", "docs", "t1", "tenant", "t1"); err != nil {
		t.Fatalf("MarkDeleting zero-byte object: %v", err)
	}

	// 2. Active UOW ListOrphans (exercises runner() uowRunner branch) and ReadOnly UOW write rejection.
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadOnly}, func(roCtx context.Context) error {
		orphans, err := st.ListOrphans(roCtx, now.Add(2*time.Hour), 10)
		if err != nil {
			return err
		}
		if len(orphans) != 1 || orphans[0].ID != "zero-1" {
			t.Fatalf("ListOrphans inside UOW = %+v, want [zero-1]", orphans)
		}
		if err := st.DeleteRecord(roCtx, "zero-1"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("DeleteRecord in ReadOnly UOW = %v, want ErrReadOnly", err)
		} else {
			return err
		}
		return nil
	}); !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("ReadOnly UOW Within = %v, want ErrReadOnly", err)
	}

	// 3. ClaimExpiredOrphan invalid fence before now.
	if _, err := st.ClaimExpiredOrphan(ctx, "zero-1", now, now.Add(-time.Second)); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("ClaimExpiredOrphan fence < now = %v, want ErrInvalid", err)
	}

	// 4. FinalizeOrphan with matching observedFence, mismatched fence, and nil fence.
	upObj := blob.Object{
		ID: "up-1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "up.txt", StorageKey: "t1/tenant/t1/docs/up-1", ContentType: "text/plain",
		SizeBytes: 8, SHA256: "h1", State: blob.StateUploading, UploadToken: "tok-1",
		UploadLeaseUntil: &lease, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, upObj, 100); err != nil {
		t.Fatal(err)
	}
	fence1 := now.Add(2 * time.Minute)
	if err := st.AbandonUpload(ctx, "up-1", "tok-1", now, fence1); err != nil {
		t.Fatalf("AbandonUpload uploading row: %v", err)
	}
	// Second AbandonUpload extends fence on existing StateDeleting tombstone.
	fence2 := now.Add(4 * time.Minute)
	if err := st.AbandonUpload(ctx, "up-1", "tok-1", now, fence2); err != nil {
		t.Fatalf("AbandonUpload extend deleting fence: %v", err)
	}
	// Stale fence1 must NOT finalize the tombstone.
	if deleted, err := st.FinalizeOrphan(ctx, "up-1", &fence1, fence2.Add(time.Minute)); err != nil || deleted {
		t.Fatalf("FinalizeOrphan stale fence = (%v, %v), want (false, nil)", deleted, err)
	}
	// Matching fence2 after expiry MUST finalize the tombstone.
	if deleted, err := st.FinalizeOrphan(ctx, "up-1", &fence2, fence2.Add(time.Minute)); err != nil || !deleted {
		t.Fatalf("FinalizeOrphan matching fence = (%v, %v), want (true, nil)", deleted, err)
	}

	// 5. Corrupted upload_lease_until parse error in RenewUploadLease and ListOrphans.
	upBad := upObj
	upBad.ID, upBad.StorageKey, upBad.UploadToken = "up-bad", "t1/tenant/t1/docs/up-bad", "tok-bad"
	if err := st.ReserveAndInsertUploading(ctx, upBad, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().Exec("UPDATE pangolin_blob_objects SET upload_lease_until = '0000-not-a-timestamp' WHERE id = 'up-bad'"); err != nil {
		t.Fatal(err)
	}
	if err := st.RenewUploadLease(ctx, "up-bad", "tok-bad", now, lease.Add(time.Minute)); err == nil {
		t.Fatal("expected timestamp parse error in RenewUploadLease")
	}
	if _, err := res.Pool().Exec("UPDATE pangolin_blob_objects SET state = 'deleting', upload_lease_until = NULL, created_at = 'not-a-timestamp' WHERE id = 'up-bad'"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListOrphans(ctx, now.Add(time.Hour), 10); err == nil {
		t.Fatal("expected scanObject parse error in ListOrphans")
	}

	// 6. Dropped-table SQL execution error paths across write methods (exercises r.exec / queryRow error returns).
	if _, err := res.Pool().Exec("DROP TABLE pangolin_blob_objects"); err != nil {
		t.Fatal(err)
	}
	if err := st.RenewUploadLease(ctx, "up-bad", "tok-bad", now, lease); err == nil {
		t.Fatal("expected SQL error on RenewUploadLease")
	}
	if err := st.CompleteUpload(ctx, "up-bad", "tok-bad", now, exp); err == nil {
		t.Fatal("expected SQL error on CompleteUpload")
	}
	if err := st.AbandonUpload(ctx, "up-bad", "tok-bad", now, lease); err == nil {
		t.Fatal("expected SQL error on AbandonUpload")
	}
	if _, err := st.Commit(ctx, "up-bad", "docs", "t1", "tenant", "t1", now); err == nil {
		t.Fatal("expected SQL error on Commit")
	}
	if _, err := st.Replace(ctx, zeroObj, upBad, false, now); err == nil {
		t.Fatal("expected SQL error on Replace")
	}
	if _, err := st.MarkDeleting(ctx, "up-bad", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected SQL error on MarkDeleting")
	}
	if _, err := st.MarkDeletingIfCommitted(ctx, "up-bad", "docs", "t1", "tenant", "t1"); err == nil {
		t.Fatal("expected SQL error on MarkDeletingIfCommitted")
	}
	if _, err := st.ClaimExpiredOrphan(ctx, "up-bad", now, lease); err == nil {
		t.Fatal("expected SQL error on ClaimExpiredOrphan")
	}
	if _, err := st.FinalizeOrphan(ctx, "up-bad", nil, now); err == nil {
		t.Fatal("expected SQL error on FinalizeOrphan")
	}
	if err := st.DeleteRecord(ctx, "up-bad"); err == nil {
		t.Fatal("expected SQL error on DeleteRecord")
	}
	if _, err := res.Pool().Exec("DROP TABLE pangolin_blob_quotas"); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveAndInsertUploading(ctx, upObj, 100); err == nil {
		t.Fatal("expected SQL error on ReserveAndInsertUploading with dropped quotas")
	}
}
