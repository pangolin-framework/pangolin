package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestFileManagementStoreSQLiteQuotaConflictsMoveAndTrash(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(fmdb.MigrationsFor(eng), "."); err != nil || len(entries) != 3 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	if _, err := fmdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fm.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"fm": fmdb.MigrationsFor(dbport.EngineSQLite)}), 4960008, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := fmdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	mkDir := func(id, parent, name string) fm.Entry {
		return fm.Entry{
			ID: id, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Kind: fm.KindDirectory,
			ParentID: parent, Name: name, NormalizedName: fm.NormalizeName(name),
			State: fm.StateReady, CreatedBy: "alice", Version: 1, CreatedAt: now, UpdatedAt: now,
		}
	}
	mkFile := func(id, parent, name, resID string, maxBytes int64) (fm.Entry, fm.Reservation) {
		e := fm.Entry{
			ID: id, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Kind: fm.KindFile,
			ParentID: parent, Name: name, NormalizedName: fm.NormalizeName(name),
			StorageKey: "k/" + id, ContentType: "text/plain", State: fm.StatePending,
			CreatedBy: "alice", Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		resv := fm.Reservation{
			ID: resID, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EntryID: id, ReservedBytes: maxBytes, PrincipalID: "alice",
			State: "active", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
		}
		return e, resv
	}

	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.CreateDirectory(uCtx, mkDir("d-root", "", "docs")); err != nil {
			return err
		}
		return st.CreateDirectory(uCtx, mkDir("d-sub", "d-root", "sub"))
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate directory name rejected (isolated UOW).
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.CreateDirectory(uCtx, mkDir("d-dup", "", "DOCS"))
	}); !errors.Is(err, fm.ErrConflict) {
		t.Fatalf("dup dir = %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		// Upload 1: finalize inside quota 100 bytes.
		f1, r1 := mkFile("f1", "d-root", "report.txt", "r1", 40)
		if err := st.ReserveUpload(uCtx, f1, r1, 100); err != nil {
			return err
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f1", "r1", 25, "sha1", "text/plain", fm.ConflictFail, now); err != nil {
			return err
		}
		// Quota exceeded check.
		fBig, rBig := mkFile("fbig", "d-root", "big.bin", "rbig", 200)
		if err := st.ReserveUpload(uCtx, fBig, rBig, 100); !errors.Is(err, fm.ErrQuotaExceeded) {
			t.Fatalf("quota exceeded = %v", err)
		}
		// ConflictAutoRename produces "report (1).txt".
		f2, r2 := mkFile("f2", "d-root", "report.txt", "r2", 20)
		if err := st.ReserveUpload(uCtx, f2, r2, 100); err != nil {
			return err
		}
		fin2, _, err := st.FinalizeUpload(uCtx, "f2", "r2", 10, "sha2", "text/plain", fm.ConflictAutoRename, now)
		if err != nil || fin2.Name != "report (1).txt" {
			t.Fatalf("auto_rename = (%+v, %v)", fin2, err)
		}
		// ConflictOverwrite replaces f1 and returns old storage key.
		f3, r3 := mkFile("f3", "d-root", "report.txt", "r3", 20)
		if err := st.ReserveUpload(uCtx, f3, r3, 100); err != nil {
			return err
		}
		_, oldKey, err := st.FinalizeUpload(uCtx, "f3", "r3", 12, "sha3", "text/plain", fm.ConflictOverwrite, now)
		if err != nil || oldKey != "k/f1" {
			t.Fatalf("overwrite oldKey=%q err=%v", oldKey, err)
		}
		// ConflictFail rejects duplicate.
		f4, r4 := mkFile("f4", "d-root", "report.txt", "r4", 10)
		if err := st.ReserveUpload(uCtx, f4, r4, 100); err != nil {
			return err
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f4", "r4", 5, "sha4", "text/plain", fm.ConflictFail, now); !errors.Is(err, fm.ErrConflict) {
			t.Fatalf("ConflictFail = %v", err)
		}
		// FailUpload releases reservation.
		if err := st.FailUpload(uCtx, "f4", "r4", now); err != nil {
			return err
		}
		// Cycle guard: cannot move d-root into d-sub.
		if _, err := st.MoveEntry(uCtx, "d-root", "d-sub", "docs", now); !errors.Is(err, fm.ErrConflict) {
			t.Fatalf("cycle MoveEntry = %v", err)
		}
		// Valid rename/move.
		if _, err := st.MoveEntry(uCtx, "f2", "d-sub", "moved.txt", now); err != nil {
			return err
		}
		// Soft-delete subtree d-root -> rootsOnly collapses to [d-root].
		deletedCnt, err := st.SoftDeleteSubtree(uCtx, "d-root", now.Add(time.Minute))
		if err != nil || deletedCnt != 4 {
			t.Fatalf("SoftDeleteSubtree = (%d, %v), want 4", deletedCnt, err)
		}
		roots, err := st.ListTrash(uCtx, true)
		if err != nil || len(roots) != 1 || roots[0].ID != "d-root" {
			t.Fatalf("ListTrash(rootsOnly=true) = (%+v, %v)", roots, err)
		}
		restored, err := st.RestoreBatch(uCtx, now.Add(time.Minute), now.Add(2*time.Minute))
		if err != nil || restored != 4 {
			t.Fatalf("RestoreBatch = (%d, %v), want 4", restored, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// ListChildren & FindActiveByName outside UOW.
	top, err := st.ListChildren(aCtx, "")
	if err != nil || len(top) != 1 || top[0].ID != "d-root" {
		t.Fatalf("ListChildren('') = (%+v, %v)", top, err)
	}
	if _, found, err := st.FindActiveByName(aCtx, "", "docs"); err != nil || !found {
		t.Fatalf("FindActiveByName = (%v, %v)", found, err)
	}
	// Additional branch coverage: lockSuffix non-SQLite, missing scopes, outside UOW, conflict overwrite on dir, second auto-rename, move errors, restore collision, closed UOW & DB.
	pgSt, _ := fmdb.NewStore(res.Pool(), dbport.PostgresDialect)
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		ef, rf := mkFile("f-pg", "", "pg.txt", "r-pg", 10)
		_ = pgSt.ReserveUpload(uCtx, ef, rf, 1000)
		return nil
	})
	if err := st.CreateDirectory(aCtx, mkDir("d-nouow", "", "x")); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.GetEntry(ctx, "d-root"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, found, err := st.GetEntry(aCtx, "nope"); err != nil || found {
		t.Fatal(found, err)
	}
	if _, err := st.ListChildren(ctx, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.ListChildren(aCtx, "d-root"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.FindActiveByName(ctx, "", "docs"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, found, err := st.FindActiveByName(aCtx, "", "nope"); err != nil || found {
		t.Fatal(found, err)
	}
	ef, rf := mkFile("f-nouow", "", "x.txt", "r-nouow", 10)
	if err := st.ReserveUpload(aCtx, ef, rf, 1000); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.FinalizeUpload(ctx, "f1", "r1", 1, "s", "text/plain", fm.ConflictFail, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := st.FinalizeUpload(aCtx, "f1", "r1", 1, "s", "text/plain", fm.ConflictFail, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.FailUpload(ctx, "f1", "r1", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.FailUpload(aCtx, "f1", "r1", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.MoveEntry(ctx, "f2", "", "x", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.MoveEntry(aCtx, "f2", "", "x", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteSubtree(ctx, "f2", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.SoftDeleteSubtree(aCtx, "f2", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.ListTrash(ctx, true); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.RestoreBatch(ctx, now, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.RestoreBatch(aCtx, now, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	// Finalize errors, overwrite directory rejected, second auto-rename, FailUpload missing res, Move errors, trash rootsOnly=false & restore collision!
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, _, err := st.FinalizeUpload(uCtx, "f1", "missing-res", 1, "s", "text/plain", fm.ConflictFail, now); !errors.Is(err, fm.ErrConflict) {
			t.Fatalf("missing res = %v", err)
		}
		if err := st.FailUpload(uCtx, "f1", "missing-res", now); err != nil {
			t.Fatalf("missing FailUpload = %v", err)
		}
		// Overwrite against directory fails with ErrConflict.
		fDir, rDir := mkFile("f-od", "", "docs", "r-od", 10)
		if err := st.ReserveUpload(uCtx, fDir, rDir, 1000); err != nil {
			return err
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f-od", "r-od", 5, "s", "text/plain", fm.ConflictOverwrite, now); !errors.Is(err, fm.ErrConflict) {
			t.Fatalf("overwrite dir = %v", err)
		}
		// Auto-rename twice produces "docs (1)" then "docs (2)".
		if fin, _, err := st.FinalizeUpload(uCtx, "f-od", "r-od", 5, "s", "text/plain", fm.ConflictAutoRename, now); err != nil || fin.Name != "docs (1)" {
			t.Fatalf("auto-rename 1 = (%+v, %v)", fin, err)
		}
		fDir2, rDir2 := mkFile("f-od2", "", "docs", "r-od2", 10)
		if err := st.ReserveUpload(uCtx, fDir2, rDir2, 1000); err != nil {
			return err
		}
		if fin, _, err := st.FinalizeUpload(uCtx, "f-od2", "r-od2", 5, "s", "text/plain", fm.ConflictAutoRename, now); err != nil || fin.Name != "docs (2)" {
			t.Fatalf("auto-rename 2 = (%+v, %v)", fin, err)
		}
		// MoveEntry edge cases.
		if _, err := st.MoveEntry(uCtx, "missing", "", "x", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := st.MoveEntry(uCtx, "f2", "missing-parent", "x", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := st.MoveEntry(uCtx, "f2", "f3", "x", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := st.MoveEntry(uCtx, "f2", "", "moved-root.txt", now); err != nil {
			return err
		}
		// SoftDeleteSubtree missing & restore collision rename.
		if _, err := st.SoftDeleteSubtree(uCtx, "missing", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatal(err)
		}
		batchTS := now.Add(5 * time.Minute)
		if _, err := st.SoftDeleteSubtree(uCtx, "f-od", batchTS); err != nil {
			return err
		}
		// ListTrash(false) returns full list including soft-deleted entries.
		if allTrash, err := st.ListTrash(uCtx, false); err != nil || len(allTrash) == 0 {
			t.Fatalf("ListTrash(false) = (%d, %v)", len(allTrash), err)
		}
		// Re-occupy name "docs (1)" then restore batchTS -> triggers "(restored 1)"!
		if err := st.CreateDirectory(uCtx, mkDir("d-collide", "", "docs (1)")); err != nil {
			return err
		}
		if restored, err := st.RestoreBatch(uCtx, batchTS, now.Add(6*time.Minute)); err != nil || restored != 1 {
			t.Fatalf("RestoreBatch collision = (%d, %v)", restored, err)
		}
		if e, found, err := st.GetEntry(uCtx, "f-od"); err != nil || !found || e.Name != "docs (1) (restored 1)" {
			t.Fatalf("restored renamed = (%+v, %v, %v)", e, found, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return func() error { _, err := st.MoveEntry(uCtx, "f2", "", "docs", now); return err }()
	}); !errors.Is(err, fm.ErrConflict) {
		t.Fatalf("dup MoveEntry = %v", err)
	}
	var closedCtx context.Context
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		return nil
	})
	if _, _, err := st.GetEntry(closedCtx, "d-root"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.ListChildren(closedCtx, ""); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	// CleanupStore: scope/UOW errors, ReclaimExpiredReservations, PurgeExpiredTrash (nested dirs + failed child + empty).
	if _, err := st.ReclaimExpiredReservations(ctx, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.ReclaimExpiredReservations(aCtx, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.PurgeExpiredTrash(ctx, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := st.PurgeExpiredTrash(aCtx, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		// Nothing expired yet.
		if n, err := st.ReclaimExpiredReservations(uCtx, now); err != nil || n != 0 {
			t.Fatalf("empty reclaim = (%d, %v)", n, err)
		}
		if keys, n, err := st.PurgeExpiredTrash(uCtx, now.Add(-time.Hour)); err != nil || n != 0 || len(keys) != 0 {
			t.Fatalf("empty purge = (%v, %d, %v)", keys, n, err)
		}
		// Expired reservation + pending file -> reclaimed.
		ef, rf := mkFile("f-exp-s", "", "exp-s.bin", "r-exp-s", 15)
		rf.ExpiresAt = now.Add(-time.Minute)
		if err := st.ReserveUpload(uCtx, ef, rf, 1000); err != nil {
			return err
		}
		if n, err := st.ReclaimExpiredReservations(uCtx, now); err != nil || n != 1 {
			t.Fatalf("reclaim = (%d, %v)", n, err)
		}
		// Nested trashed directories with a ready child file AND a failed child file.
		if err := st.CreateDirectory(uCtx, mkDir("d-p", "", "purge-parent")); err != nil {
			return err
		}
		if err := st.CreateDirectory(uCtx, mkDir("d-c", "d-p", "purge-child")); err != nil {
			return err
		}
		fp, rp := mkFile("f-pf", "d-c", "leaf.txt", "r-pf", 20)
		if err := st.ReserveUpload(uCtx, fp, rp, 1000); err != nil {
			return err
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f-pf", "r-pf", 10, "shap", "text/plain", fm.ConflictFail, now); err != nil {
			return err
		}
		ff, rf2 := mkFile("f-fail-child", "d-p", "dead.txt", "r-fail-child", 10)
		if err := st.ReserveUpload(uCtx, ff, rf2, 1000); err != nil {
			return err
		}
		if err := st.FailUpload(uCtx, "f-fail-child", "r-fail-child", now); err != nil {
			return err
		}
		if _, err := st.SoftDeleteSubtree(uCtx, "d-p", now.Add(time.Minute)); err != nil {
			return err
		}
		keys, purged, err := st.PurgeExpiredTrash(uCtx, now.Add(2*time.Minute))
		// Includes earlier ConflictOverwrite-trashed f1 alongside d-p, d-c, and f-pf (dead failed child f-fail-child is removed without counting in purged).
		if err != nil || purged != 4 || len(keys) != 2 {
			t.Fatalf("PurgeExpiredTrash = (%v, %d, %v), want purged=4 len(keys)=2", keys, purged, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.CreateDirectory(uCtx, mkDir("d-bad-parent", "missing-parent", "x")); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("missing parent dir = %v, want ErrNotFound", err)
		}
		if err := st.CreateDirectory(uCtx, mkDir("d-file-parent", "f3", "x")); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("file parent dir = %v, want ErrNotFound", err)
		}
		foreignDir := mkDir("d-foreign", "", "foreign")
		foreignDir.TenantID = "t-other"
		if err := st.CreateDirectory(uCtx, foreignDir); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("scope mismatch CreateDirectory = %v, want scope.ErrDenied", err)
		}
		fForeign, rForeign := mkFile("f-foreign", "", "x.bin", "r-foreign", 10)
		fForeign.TenantID = "t-other"
		if err := st.ReserveUpload(uCtx, fForeign, rForeign, 100); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("scope mismatch ReserveUpload = %v, want scope.ErrDenied", err)
		}
		fZero, rZero := mkFile("f-zero", "d-root", "zero.bin", "r-zero", 0)
		if err := st.ReserveUpload(uCtx, fZero, rZero, 100); !errors.Is(err, fm.ErrInvalid) {
			t.Fatalf("zero reserve = %v, want ErrInvalid", err)
		}
		fOvf, rOvf := mkFile("f-ovf", "d-root", "ovf.bin", "r-ovf", 1<<63-2)
		if err := st.ReserveUpload(uCtx, fOvf, rOvf, 100); !errors.Is(err, fm.ErrQuotaExceeded) {
			t.Fatalf("overflow quota = %v, want ErrQuotaExceeded", err)
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f1", "r1", -1, "s", "text/plain", fm.ConflictFail, now); !errors.Is(err, fm.ErrInvalid) {
			t.Fatalf("negative sizeBytes = %v, want ErrInvalid", err)
		}
		if _, err := st.MoveEntry(uCtx, "f2", "f-ovf", "x", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("non-existent MoveEntry parent = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Overflow on used + reserved + res.ReservedBytes with unlimited cap (-1) returns ErrInvalid.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_filemanagement_quotas SET used_bytes = ?, reserved_bytes = 0 WHERE tenant_id = 't1'", int64(1<<62)); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		fOvfUnl, rOvfUnl := mkFile("f-ovf-u", "d-root", "ovf-u.bin", "r-ovf-u", 1<<62)
		if err := st.ReserveUpload(uCtx, fOvfUnl, rOvfUnl, -1); !errors.Is(err, fm.ErrInvalid) {
			t.Fatalf("unlimited committed overflow = %v, want ErrInvalid", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// RestoreBatch rejects restoring a child whose parent dir was deleted in another batch.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_filemanagement_quotas SET used_bytes = 0, reserved_bytes = 0 WHERE tenant_id = 't1'"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.CreateDirectory(uCtx, mkDir("d-trash-p", "", "trash-p")); err != nil {
			return err
		}
		fp, rp := mkFile("f-trash-c", "d-trash-p", "trash-c.txt", "r-trash-c", 10)
		if err := st.ReserveUpload(uCtx, fp, rp, 1000); err != nil {
			return err
		}
		if _, _, err := st.FinalizeUpload(uCtx, "f-trash-c", "r-trash-c", 5, "shatc", "text/plain", fm.ConflictFail, now); err != nil {
			return err
		}
		childBatch := now.Add(10 * time.Minute)
		parentBatch := now.Add(11 * time.Minute)
		if _, err := st.SoftDeleteSubtree(uCtx, "f-trash-c", childBatch); err != nil {
			return err
		}
		if _, err := st.SoftDeleteSubtree(uCtx, "d-trash-p", parentBatch); err != nil {
			return err
		}
		if _, err := st.RestoreBatch(uCtx, childBatch, now.Add(12*time.Minute)); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("RestoreBatch with trashed parent = %v, want ErrNotFound", err)
		}
		// MoveEntry and SoftDeleteSubtree reject pending/failed entries.
		fPend, rPend := mkFile("f-pend-op", "", "pend-op.txt", "r-pend-op", 10)
		if err := st.ReserveUpload(uCtx, fPend, rPend, 1000); err != nil {
			return err
		}
		if _, err := st.MoveEntry(uCtx, "f-pend-op", "", "pend-moved.txt", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("MoveEntry pending = %v, want ErrNotFound", err)
		}
		if _, err := st.SoftDeleteSubtree(uCtx, "f-pend-op", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("SoftDeleteSubtree pending = %v, want ErrNotFound", err)
		}
		if err := st.FailUpload(uCtx, "f-pend-op", "r-pend-op", now); err != nil {
			return err
		}
		if _, err := st.MoveEntry(uCtx, "f-pend-op", "", "fail-moved.txt", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("MoveEntry failed = %v, want ErrNotFound", err)
		}
		if _, err := st.SoftDeleteSubtree(uCtx, "f-pend-op", now); !errors.Is(err, fm.ErrNotFound) {
			t.Fatalf("SoftDeleteSubtree failed = %v, want ErrNotFound", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Assert MySQL 4960015 splits ADD UNIQUE KEY and ADD CONSTRAINT fk_fm_scoped_parent into separate ALTER TABLE statements.
	mysqlMig, err := fs.ReadFile(fmdb.MigrationsFor(dbport.EngineMySQL), "4960015_filemanagement_scoped_parent.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(mysqlMig), "ALTER TABLE pangolin_filemanagement_entries"); got != 2 {
		t.Fatalf("MySQL 4960015 ALTER TABLE count = %d, want 2:\n%s", got, mysqlMig)
	}
	// Overflow on used_bytes + reserved_bytes returns ErrQuotaExceeded cleanly.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE pangolin_filemanagement_quotas SET used_bytes = ?, reserved_bytes = ? WHERE tenant_id = 't1'", int64(1<<62), int64(1<<62)); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		fOvf2, rOvf2 := mkFile("f-ovf2", "d-root", "ovf2.bin", "r-ovf2", 5)
		if err := st.ReserveUpload(uCtx, fOvf2, rOvf2, 100); !errors.Is(err, fm.ErrQuotaExceeded) {
			t.Fatalf("used+reserved overflow = %v, want ErrQuotaExceeded", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetEntry(aCtx, "d-root"); err == nil {
		t.Fatal("expected closed DB GetEntry error")
	}
	if _, err := st.ListChildren(aCtx, ""); err == nil {
		t.Fatal("expected closed DB ListChildren error")
	}
}
