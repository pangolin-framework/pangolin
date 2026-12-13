package blob_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type barrierPutProvider struct {
	*blob.MemoryProvider
	mu         sync.Mutex
	putEntered chan string
	putRelease chan struct{}
	lastKey    string
}

func newBarrierPutProvider() *barrierPutProvider {
	return &barrierPutProvider{
		MemoryProvider: blob.NewMemoryProvider(),
		putEntered:     make(chan string, 4),
		putRelease:     make(chan struct{}),
	}
}

func (p *barrierPutProvider) Put(ctx context.Context, key string, r io.Reader, size int64, ct string) error {
	p.mu.Lock()
	p.lastKey = key
	p.mu.Unlock()
	p.putEntered <- key
	<-p.putRelease
	return p.MemoryProvider.Put(ctx, key, r, size, ct)
}

func openTestBlobSQLite(t *testing.T) (*sqlite.Resource, *blobdb.Store) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "blob_audit.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"blob": blobdb.MigrationsFor(d.Engine),
	}), 4700003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}}); err != nil {
		t.Fatal(err)
	}
	st, err := blobdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	return res, st
}

// D-01: Slow Provider.Put racing with upload lease expiry + CollectOrphans must
// never return success or leave untracked physical bytes.
func TestAuditD01SlowPutLeaseExpiryGCFencing(t *testing.T) {
	runCase := func(t *testing.T, makeStore func(*testing.T) blob.MetadataStore) {
		t.Helper()
		fk := clock.NewFake(clock.SentinelTime)
		prov := newBarrierPutProvider()
		st := makeStore(t)
		reg, err := blob.NewRegistry(prov, st,
			blob.WithClock(fk),
			blob.WithQuotaChecker(func(context.Context, string, string) (int64, error) { return 100, nil }),
		)
		if err != nil {
			t.Fatal(err)
		}
		if err := reg.Register(blob.ContainerConfig{
			Name:         "docs",
			QuotaFeature: "storage.docs",
			StagingTTL:   10 * time.Minute,
			UploadLease:  30 * time.Second,
		}); err != nil {
			t.Fatal(err)
		}
		c, err := reg.Container("docs")
		if err != nil {
			t.Fatal(err)
		}
		ctx := tenantScope(t, "t1")

		type stageResult struct {
			obj blob.Object
			err error
		}
		done := make(chan stageResult, 1)
		go func() {
			o, err := c.Stage(ctx, "slow.bin", "application/octet-stream", bytes.NewReader([]byte("0123456789")))
			done <- stageResult{obj: o, err: err}
		}()

		storageKey := <-prov.putEntered

		// While upload lease is still active (t + 10s), GC MUST NOT reclaim it!
		fk.Advance(10 * time.Second)
		repBefore, err := reg.CollectOrphans(context.Background(), 50)
		if err != nil || repBefore.Deleted != 0 {
			t.Fatalf("GC reclaimed active uploading blob prematurely: %+v err=%v", repBefore, err)
		}
		usageMid, err := c.Usage(ctx)
		if err != nil || usageMid.StagedBytes != 10 {
			t.Fatalf("expected 10 reserved bytes while uploading, got %+v err=%v", usageMid, err)
		}

		// Advance past upload lease (t + 40s), GC reclaims expired uploading row.
		fk.Advance(30 * time.Second)
		repAfter, err := reg.CollectOrphans(context.Background(), 50)
		if err != nil || repAfter.Fenced != 1 || repAfter.Deleted != 0 {
			t.Fatalf("GC should reclaim expired uploading row behind a late-write fence: %+v err=%v", repAfter, err)
		}

		// Now unblock late Put -> CompleteUpload MUST fail with ErrStateConflict
		// AND Stage MUST immediately delete the late physical bytes!
		close(prov.putRelease)
		res := <-done
		if !errors.Is(res.err, blob.ErrStateConflict) {
			t.Fatalf("late Stage expected ErrStateConflict after GC reclaim, got obj=%+v err=%v", res.obj, res.err)
		}
		if exists, _ := prov.Exists(context.Background(), storageKey); exists {
			t.Fatalf("DATA LEAK: late physical bytes survived at %q after GC reclaim", storageKey)
		}
		usageEnd, err := c.Usage(ctx)
		if err != nil || usageEnd.CommittedBytes != 0 || usageEnd.StagedBytes != 0 {
			t.Fatalf("expected zero usage after late upload rejection, got %+v err=%v", usageEnd, err)
		}
	}

	t.Run("memory", func(t *testing.T) {
		runCase(t, func(*testing.T) blob.MetadataStore { return blob.NewMemoryMetadataStore() })
	})
	t.Run("sqlite", func(t *testing.T) {
		runCase(t, func(t *testing.T) blob.MetadataStore {
			_, st := openTestBlobSQLite(t)
			return st
		})
	})
}

// D-02: Stage and Overwrite MUST fail closed inside an active UOW before any
// DB or Provider side effect; OverwriteFromStaged succeeds atomically inside UOW.
func TestAuditD02StageAndOverwriteRejectActiveUOW(t *testing.T) {
	res, st := openTestBlobSQLite(t)
	prov := blob.NewMemoryProvider()
	reg, err := blob.NewRegistry(prov, st)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("docs")
	if err != nil {
		t.Fatal(err)
	}

	scopeReg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, stubProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := scopeReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	uowMgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Stage inside UOW fails closed before any write.
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if _, err := c.Stage(work, "bad.txt", "text/plain", bytes.NewBufferString("nope")); !errors.Is(err, blob.ErrStateConflict) {
			t.Fatalf("Stage inside UOW expected ErrStateConflict, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer UOW err = %v", err)
	}

	// Normal Stage outside UOW + Commit inside UOW works, and Overwrite inside UOW rejects.
	s1, err := c.Stage(ctx, "doc.txt", "text/plain", bytes.NewBufferString("v1"))
	if err != nil {
		t.Fatal(err)
	}
	var committed blob.Object
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var cerr error
		committed, cerr = c.Commit(work, s1.ID)
		if cerr != nil {
			return cerr
		}
		if _, err := c.Overwrite(work, committed.ID, "doc.txt", "text/plain", bytes.NewBufferString("v2")); !errors.Is(err, blob.ErrStateConflict) {
			t.Fatalf("Overwrite inside UOW expected ErrStateConflict, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Two-phase OverwriteFromStaged: Stage outside UOW -> OverwriteFromStaged inside UOW!
	s2, err := c.Stage(ctx, "doc.txt", "text/plain", bytes.NewBufferString("v2-atomic"))
	if err != nil {
		t.Fatal(err)
	}
	var replaced blob.Object
	err = uowMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var oerr error
		replaced, oerr = c.OverwriteFromStaged(work, committed.ID, s2.ID)
		return oerr
	})
	if err != nil {
		t.Fatalf("OverwriteFromStaged inside UOW failed: %v", err)
	}
	if replaced.ID != s2.ID || replaced.State != blob.StateCommitted {
		t.Fatalf("unexpected replaced object: %+v", replaced)
	}

	// OverwriteFromStaged validation and state error branches.
	if _, err := c.OverwriteFromStaged(nil, replaced.ID, s2.ID); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("nil ctx OverwriteFromStaged = %v", err)
	}
	if _, err := c.OverwriteFromStaged(context.Background(), replaced.ID, s2.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped OverwriteFromStaged = %v", err)
	}
	if _, err := c.OverwriteFromStaged(ctx, "missing", s2.ID); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("missing existing OverwriteFromStaged = %v", err)
	}
	if _, err := c.OverwriteFromStaged(ctx, replaced.ID, "missing-staged"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("missing staged OverwriteFromStaged = %v", err)
	}
	if _, err := c.OverwriteFromStaged(ctx, replaced.ID, replaced.ID); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("committed-as-staged OverwriteFromStaged = %v, want ErrStateConflict", err)
	}

	// MemoryMetadataStore RenewUploadLease and CompleteUpload edge branches.
	mem := blob.NewMemoryMetadataStore()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	lu := now.Add(time.Minute)
	if err := mem.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "m1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		State: blob.StateUploading, UploadToken: "tok", UploadLeaseUntil: &lu, SizeBytes: 5,
	}, 100); err != nil {
		t.Fatal(err)
	}
	if err := mem.RenewUploadLease(ctx, "", "tok", now, now.Add(time.Minute)); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("empty RenewUploadLease = %v", err)
	}
	if err := mem.RenewUploadLease(ctx, "m1", "wrong", now, now.Add(2*time.Minute)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("wrong token RenewUploadLease = %v", err)
	}
	if err := mem.RenewUploadLease(ctx, "m1", "tok", now.Add(2*time.Minute), now.Add(3*time.Minute)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("expired RenewUploadLease = %v", err)
	}
	if err := mem.RenewUploadLease(ctx, "m1", "tok", now.Add(10*time.Second), now.Add(5*time.Minute)); err != nil {
		t.Fatalf("valid RenewUploadLease = %v", err)
	}
	if err := mem.CompleteUpload(ctx, "", "tok", now, now.Add(time.Hour)); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("empty CompleteUpload = %v", err)
	}
	if err := mem.CompleteUpload(ctx, "m1", "tok", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("valid CompleteUpload = %v", err)
	}
}

// D-03: Declaring QuotaFeature without WithQuotaChecker MUST fail closed at Register.
func TestAuditD03QuotaFeatureRequiresChecker(t *testing.T) {
	reg, err := blob.NewRegistry(blob.NewMemoryProvider(), blob.NewMemoryMetadataStore())
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:         "invoices",
		QuotaFeature: "storage.invoices",
	}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("Register with QuotaFeature and nil QuotaChecker = %v, want ErrInvalid", err)
	}
}

type renewCountingStore struct {
	blob.MetadataStore
	mu         sync.Mutex
	renewCalls int
	renewCh    chan struct{}
}

func (s *renewCountingStore) RenewUploadLease(ctx context.Context, id, uploadToken string, now, leaseUntil time.Time) error {
	err := s.MetadataStore.RenewUploadLease(ctx, id, uploadToken, now, leaseUntil)
	s.mu.Lock()
	s.renewCalls++
	s.mu.Unlock()
	select {
	case s.renewCh <- struct{}{}:
	default:
	}
	return err
}

type deadlineInspectProvider struct {
	*blob.MemoryProvider
	putErr       error
	mu           sync.Mutex
	hasDeadline  bool
	deleteCalled bool
}

func (p *deadlineInspectProvider) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if p.putErr != nil {
		return p.putErr
	}
	return p.MemoryProvider.Put(ctx, key, r, size, contentType)
}

func (p *deadlineInspectProvider) Delete(ctx context.Context, key string) error {
	p.mu.Lock()
	p.deleteCalled = true
	_, p.hasDeadline = ctx.Deadline()
	p.mu.Unlock()
	return p.MemoryProvider.Delete(ctx, key)
}

// P1-5: Verify Stage renews upload leases during slow Put using injectable
// TimerClock, cleanup contexts carry bounded deadlines, and MemoryMetadataStore
// clears UploadToken/UploadLeaseUntil on MarkDeleting.
func TestAuditRound1BlobStageRenewalAndCleanupTimeout(t *testing.T) {
	fk := clock.NewFake(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	prov := newBarrierPutProvider()
	mem := blob.NewMemoryMetadataStore()
	counting := &renewCountingStore{MetadataStore: mem, renewCh: make(chan struct{}, 8)}
	reg, err := blob.NewRegistry(prov, counting, blob.WithClock(fk))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:        "slow",
		UploadLease: 2 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Container("slow")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantScope(t, "t1")

	done := make(chan error, 1)
	go func() {
		_, serr := c.Stage(ctx, "big.bin", "application/octet-stream", bytes.NewReader([]byte("payload")))
		done <- serr
	}()
	<-prov.putEntered
	// Advance fake clock past uploadLease/2 (1m) and verify lease renewal triggers!
	fk.Advance(65 * time.Second)
	select {
	case <-counting.renewCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected RenewUploadLease to fire during slow Put")
	}
	close(prov.putRelease)
	if err := <-done; err != nil {
		t.Fatalf("Stage after lease renewal failed: %v", err)
	}
	counting.mu.Lock()
	calls := counting.renewCalls
	counting.mu.Unlock()
	if calls < 1 {
		t.Fatalf("expected >= 1 RenewUploadLease call, got %d", calls)
	}

	// Verify cleanup context on Put error has a bounded deadline.
	failProv := &deadlineInspectProvider{MemoryProvider: blob.NewMemoryProvider(), putErr: errors.New("s3 timeout")}
	regFail, _ := blob.NewRegistry(failProv, blob.NewMemoryMetadataStore(), blob.WithClock(fk))
	cFail, _ := regFail.Container("failc")
	if _, err := cFail.Stage(ctx, "x.bin", "application/octet-stream", bytes.NewReader([]byte("x"))); err == nil {
		t.Fatal("expected Put error")
	}
	failProv.mu.Lock()
	if !failProv.deleteCalled || !failProv.hasDeadline {
		t.Fatalf("cleanup Delete must use bounded deadline context: called=%v hasDeadline=%v", failProv.deleteCalled, failProv.hasDeadline)
	}
	failProv.mu.Unlock()

	// A-03: MarkDeleting rejects in-flight StateUploading rows with ErrStateConflict
	// and never strips their active UploadToken or UploadLeaseUntil.
	now := fk.Now()
	lu := now.Add(time.Minute)
	if err := mem.ReserveAndInsertUploading(ctx, blob.Object{
		ID: "clear-tok", Container: "slow", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		State: blob.StateUploading, UploadToken: "tok-clear", UploadLeaseUntil: &lu, SizeBytes: 4,
	}, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.MarkDeleting(ctx, "clear-tok", "slow", "t1", "tenant", "t1"); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("MemoryMetadataStore.MarkDeleting on StateUploading = %v, want ErrStateConflict", err)
	}
	kept, found, err := mem.Get(ctx, "clear-tok", "slow", "t1", "tenant", "t1")
	if err != nil || !found || kept.State != blob.StateUploading || kept.UploadToken != "tok-clear" || kept.UploadLeaseUntil == nil {
		t.Fatalf("MemoryMetadataStore.MarkDeleting stripped active upload lease: %+v %v %v", kept, found, err)
	}
}

type blockingRenewStore struct {
	blob.MetadataStore
	entered  chan struct{}
	canceled chan struct{}
	conflict bool
	mu       sync.Mutex
	calls    int
}

func (s *blockingRenewStore) RenewUploadLease(ctx context.Context, id, uploadToken string, now, leaseUntil time.Time) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.conflict {
		select {
		case s.entered <- struct{}{}:
		default:
		}
		return blob.ErrStateConflict
	}
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	select {
	case s.canceled <- struct{}{}:
	default:
	}
	return ctx.Err()
}

// R2-2: Verify Put completion immediately cancels an in-flight slow
// RenewUploadLease via renewCtx, and ErrStateConflict terminates the renewal
// loop without further retries.
func TestAuditRound2StageRenewCancelAndConflictExit(t *testing.T) {
	fk := clock.NewFake(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	prov := newBarrierPutProvider()
	blk := &blockingRenewStore{
		MetadataStore: blob.NewMemoryMetadataStore(),
		entered:       make(chan struct{}, 2),
		canceled:      make(chan struct{}, 2),
	}
	reg, err := blob.NewRegistry(prov, blk, blob.WithClock(fk))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(blob.ContainerConfig{Name: "slow-cancel", UploadLease: 2 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Container("slow-cancel")
	ctx := tenantScope(t, "t1")

	done := make(chan error, 1)
	go func() {
		_, serr := c.Stage(ctx, "a.bin", "application/octet-stream", bytes.NewReader([]byte("data")))
		done <- serr
	}()
	<-prov.putEntered
	fk.Advance(65 * time.Second)
	select {
	case <-blk.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected blocking RenewUploadLease to enter")
	}
	// Release Put while RenewUploadLease is blocked; cancelRenew MUST unblock it immediately!
	close(prov.putRelease)
	select {
	case <-blk.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("RenewUploadLease ctx was not canceled when Put returned")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stage failed after renewCtx cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stage deadlocked waiting on slow RenewUploadLease")
	}

	// Second case: ErrStateConflict exits renewal goroutine immediately (no retry on next tick).
	prov2 := newBarrierPutProvider()
	conf := &blockingRenewStore{
		MetadataStore: blob.NewMemoryMetadataStore(),
		entered:       make(chan struct{}, 4),
		conflict:      true,
	}
	reg2, _ := blob.NewRegistry(prov2, conf, blob.WithClock(fk))
	_ = reg2.Register(blob.ContainerConfig{Name: "slow-conf", UploadLease: 2 * time.Minute})
	c2, _ := reg2.Container("slow-conf")
	done2 := make(chan error, 1)
	go func() {
		_, serr := c2.Stage(ctx, "b.bin", "application/octet-stream", bytes.NewReader([]byte("data")))
		done2 <- serr
	}()
	<-prov2.putEntered
	fk.Advance(65 * time.Second)
	select {
	case <-conf.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected first RenewUploadLease conflict")
	}
	// Advance several more intervals; goroutine must have exited so calls stays 1.
	fk.Advance(5 * time.Minute)
	close(prov2.putRelease)
	<-done2
	conf.mu.Lock()
	gotCalls := conf.calls
	conf.mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected renewal loop to stop after ErrStateConflict (1 call), got %d", gotCalls)
	}
}
