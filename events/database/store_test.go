package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	_ "modernc.org/sqlite"
)

type stubTx struct {
	flushErr        error
	beforeCommitErr error
	prepareErr      error
	releaseErr      error
	commitErr       error
	outcome         uow.Outcome
}

func (s *stubTx) Commit(context.Context) error           { return s.commitErr }
func (s *stubTx) Rollback(context.Context) error         { return nil }
func (s *stubTx) Flush(context.Context) error            { return s.flushErr }
func (s *stubTx) BeforeCommit(context.Context) error     { return s.beforeCommitErr }
func (s *stubTx) Prepare(context.Context) error          { return s.prepareErr }
func (s *stubTx) Release(context.Context) error          { return s.releaseErr }
func (s *stubTx) CommitFailureOutcome(error) uow.Outcome { return s.outcome }

type stubBaseResource struct {
	tx  uow.Transaction
	err error
}

func (s stubBaseResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if s.err != nil {
		return nil, nil, s.err
	}
	return ctx, s.tx, nil
}

type minimalTx struct{}

func (minimalTx) Commit(context.Context) error   { return nil }
func (minimalTx) Rollback(context.Context) error { return nil }

type staticTenantAuthority struct{}

func (staticTenantAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	return "1", nil
}

func TestMigrationsForAndCapacityError(t *testing.T) {
	for _, engine := range []dbport.Engine{
		dbport.EnginePostgres,
		dbport.EngineMySQL,
		dbport.EngineSQLite,
		dbport.Engine("default"),
	} {
		fsys := database.MigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
	err := database.ErrCapacity
	if err.Error() != "EVENT_CAPACITY_EXCEEDED" {
		t.Fatalf("unexpected ErrCapacity text: %q", err.Error())
	}
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(err, &coded) || coded.Code() != "EVENT_CAPACITY_EXCEEDED" || coded.HTTPStatus() != 429 {
		t.Fatalf("ErrCapacity missing code/status contract")
	}
}

func TestResourceForwardingAndGuards(t *testing.T) {
	ctx := context.Background()

	bare := &database.Resource{Base: stubBaseResource{tx: minimalTx{}}}
	if bare.DatabaseKey() == "" || !bare.RequiresTransaction() || bare.Capabilities().Backend != "" || bare.Dialect().Engine != dbport.EnginePostgres {
		t.Fatalf("unexpected bare Resource defaults")
	}
	if _, _, err := (&database.Resource{}).Begin(ctx, uow.EffectiveOptions{}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil Base, got %v", err)
	}
	boom := errors.New("begin-boom")
	if _, _, err := (&database.Resource{Base: stubBaseResource{err: boom}}).Begin(ctx, uow.EffectiveOptions{}); !errors.Is(err, boom) {
		t.Fatalf("expected begin boom, got %v", err)
	}
	if _, _, err := (&database.Resource{Base: stubBaseResource{tx: nil}}).Begin(ctx, uow.EffectiveOptions{}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil tx, got %v", err)
	}

	_, txBare, err := bare.Begin(ctx, uow.EffectiveOptions{})
	if err != nil {
		t.Fatalf("bare.Begin: %v", err)
	}
	if err := txBare.(interface{ Flush(context.Context) error }).Flush(ctx); err != nil {
		t.Fatalf("bare Flush: %v", err)
	}
	if err := txBare.(interface{ Prepare(context.Context) error }).Prepare(ctx); err != nil {
		t.Fatalf("bare Prepare: %v", err)
	}
	if err := txBare.(interface{ Release(context.Context) error }).Release(ctx); err != nil {
		t.Fatalf("bare Release: %v", err)
	}
	if got := txBare.(interface{ CommitFailureOutcome(error) uow.Outcome }).CommitFailureOutcome(errors.New("x")); got != uow.Unknown {
		t.Fatalf("bare CommitFailureOutcome=%v", got)
	}
	if err := txBare.(interface{ BeforeCommit(context.Context) error }).BeforeCommit(ctx); err != nil {
		t.Fatalf("bare BeforeCommit: %v", err)
	}

	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4})
	if err != nil {
		t.Fatalf("local.NewBus: %v", err)
	}
	fullTx := &stubTx{outcome: uow.RolledBack}
	res := &database.Resource{
		Base:   stubBaseResource{tx: fullTx},
		Local:  bus,
		Before: []func(context.Context) error{nil},
	}
	txCtx, tx, err := res.Begin(ctx, uow.EffectiveOptions{})
	if err != nil {
		t.Fatalf("res.Begin: %v", err)
	}
	if err := tx.(interface{ BeforeCommit(context.Context) error }).BeforeCommit(txCtx); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid for nil before hook, got %v", err)
	}
	if got := tx.(interface{ CommitFailureOutcome(error) uow.Outcome }).CommitFailureOutcome(errors.New("x")); got != uow.RolledBack {
		t.Fatalf("forwarded CommitFailureOutcome=%v", got)
	}
	_ = tx.(interface{ Flush(context.Context) error }).Flush(txCtx)
	_ = tx.(interface{ Prepare(context.Context) error }).Prepare(txCtx)
	_ = tx.(interface{ Release(context.Context) error }).Release(txCtx)

	hookErr := errors.New("hook-failed")
	res2 := &database.Resource{
		Base:   stubBaseResource{tx: &stubTx{beforeCommitErr: hookErr}},
		Before: []func(context.Context) error{func(context.Context) error { return nil }},
	}
	txCtx2, tx2, _ := res2.Begin(ctx, uow.EffectiveOptions{})
	if err := tx2.(interface{ BeforeCommit(context.Context) error }).BeforeCommit(txCtx2); !errors.Is(err, hookErr) {
		t.Fatalf("expected base BeforeCommit error, got %v", err)
	}

	res3 := &database.Resource{
		Base:   stubBaseResource{tx: &stubTx{}},
		Before: []func(context.Context) error{func(context.Context) error { return hookErr }},
	}
	txCtx3, tx3, _ := res3.Begin(ctx, uow.EffectiveOptions{})
	if err := tx3.(interface{ BeforeCommit(context.Context) error }).BeforeCommit(txCtx3); !errors.Is(err, hookErr) {
		t.Fatalf("expected before hook error, got %v", err)
	}

	sqlRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "res.db"), MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer sqlRes.Pool().Close()
	wrapped := &database.Resource{Base: sqlRes}
	if wrapped.DatabaseKey() != sqlRes.DatabaseKey() || wrapped.RequiresTransaction() != sqlRes.RequiresTransaction() || wrapped.Capabilities().Backend != "sqlite" || wrapped.Dialect().Engine != dbport.EngineSQLite {
		t.Fatalf("wrapped sqlite Resource forwarding mismatch")
	}

	// cleanupBaseTx paths: Begin fails with non-nil tx (transactional & non-transactional), and nil ctx returned with non-nil tx.
	var rolledBack, released int
	trackedTx := &trackingTx{onRollback: func() { rolledBack++ }, onRelease: func() { released++ }}
	if _, _, err := (&database.Resource{Base: customBeginRes{tx: trackedTx, err: boom}}).Begin(nil, uow.EffectiveOptions{Transactional: true}); !errors.Is(err, boom) {
		t.Fatalf("expected boom with transactional cleanup, got %v", err)
	}
	if _, _, err := (&database.Resource{Base: customBeginRes{tx: trackedTx, err: boom}}).Begin(ctx, uow.EffectiveOptions{Transactional: false}); !errors.Is(err, boom) {
		t.Fatalf("expected boom with non-transactional cleanup, got %v", err)
	}
	if _, _, err := (&database.Resource{Base: customBeginRes{nilCtx: true, tx: trackedTx}}).Begin(ctx, uow.EffectiveOptions{Transactional: true}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("expected ErrOptionsInvalid on nil ctx, got %v", err)
	}
	if rolledBack != 2 || released != 1 {
		t.Fatalf("cleanupBaseTx counts rolledBack=%d released=%d, want 2, 1", rolledBack, released)
	}

	// Local drain error and Outbox flush error in BeforeCommit.
	_, _, authCtx := setupSQLiteEvents(t, "ev_res_outbox_fail")
	localFailErr := errors.New("local-handler-boom")
	type localEv struct{}
	errBus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4}, local.Handler{
		Event:  localEv{},
		Handle: func(context.Context, any) error { return localFailErr },
	})
	if err != nil {
		t.Fatal(err)
	}
	resLocalFail := &database.Resource{Base: stubBaseResource{tx: &stubTx{}}, Local: errBus}
	localMgr, err := uow.NewManager(resLocalFail, uow.DefaultOptions{
		DefaultTimeout:      2 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = localMgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return errBus.Enqueue(txCtx, localEv{})
	})
	if !errors.Is(err, localFailErr) {
		t.Fatalf("expected local drain error, got %v", err)
	}

	outboxFailErr := errors.New("outbox-append-boom")
	evReg, err := distributed.NewRegistry(distributed.Schema{Type: "books.created", Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := outbox.NewPublisher(evReg, failingOutboxStore{err: outboxFailErr})
	if err != nil {
		t.Fatal(err)
	}
	resOutboxFail := &database.Resource{Base: stubBaseResource{tx: &stubTx{}}, Publisher: pub}
	uowMgr, err := uow.NewManager(resOutboxFail, uow.DefaultOptions{
		DefaultTimeout:      2 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = uowMgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		env, _ := makeEnvelope(t, "ev-fail-flush")
		return pub.Publish(txCtx, env)
	})
	if !errors.Is(err, outboxFailErr) {
		t.Fatalf("expected outbox flush error in BeforeCommit, got %v", err)
	}
}

type trackingTx struct {
	onRollback func()
	onRelease  func()
}

func (t *trackingTx) Commit(context.Context) error { return nil }
func (t *trackingTx) Rollback(context.Context) error {
	if t.onRollback != nil {
		t.onRollback()
	}
	return nil
}
func (t *trackingTx) Release(context.Context) error {
	if t.onRelease != nil {
		t.onRelease()
	}
	return nil
}

type customBeginRes struct {
	nilCtx bool
	tx     uow.Transaction
	err    error
}

func (c customBeginRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if c.nilCtx {
		return nil, c.tx, c.err
	}
	return ctx, c.tx, c.err
}

type failingOutboxStore struct{ err error }

func (f failingOutboxStore) Append(context.Context, distributed.Envelope, []byte) error { return f.err }
func (f failingOutboxStore) Claim(context.Context, string, outbox.Policy) (*outbox.Claim, error) {
	return nil, f.err
}
func (f failingOutboxStore) Complete(context.Context, outbox.Claim, bool, time.Duration, string) error {
	return f.err
}

func setupSQLiteEvents(t *testing.T, name string) (*sql.DB, uow.UnitOfWorkManager, context.Context) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), name+".db")
	sqlRes, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlRes.Pool().Close() })
	db := sqlRes.Pool()
	sources := migration.JoinFS(map[string]fs.FS{
		"events": database.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "events", Directory: "events"}}); err != nil {
		t.Fatalf("Apply events migrations: %v", err)
	}
	mgr, err := uow.NewManager(sqlRes, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	resolver, err := tenancy.NewResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return user, "t1", true
	}, staticTenantAuthority{})
	if err != nil {
		t.Fatalf("tenancy.NewResolver: %v", err)
	}
	reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  staticTenantAuthority{},
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("scope.NewRegistry: %v", err)
	}
	resolved, err := resolver.Resolve(ctx, "t1", "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	bound, err := reg.Bind(resolved, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return db, mgr, bound
}

func makeEnvelope(t *testing.T, id string) (distributed.Envelope, []byte) {
	t.Helper()
	env := distributed.Envelope{
		ID:            id,
		Type:          "books.created",
		SchemaVersion: 1,
		OccurredAt:    time.Now().UTC().Truncate(time.Millisecond),
		TenantID:      "t1",
		ScopeKind:     "tenant",
		ScopeID:       "t1",
		Producer:      "bookstore",
		CorrelationID: "trace-1",
		Payload:       json.RawMessage(`{"id":"b1"}`),
	}
	raw, err := distributed.Encode(env)
	if err != nil {
		t.Fatalf("distributed.Encode: %v", err)
	}
	return env, raw
}

func TestStoreOutboxAndInboxFullLifecycle(t *testing.T) {
	db, mgr, authCtx := setupSQLiteEvents(t, "ev_store_lifecycle")
	policy := outbox.Policy{
		Lease:          2 * time.Second,
		SendTimeout:    2 * time.Second,
		RetryInitial:   50 * time.Millisecond,
		RetryMax:       500 * time.Millisecond,
		MaxAttempts:    2,
		JitterFraction: 0,
	}

	// Constructor validation.
	if _, err := database.NewStore(nil, dbport.SQLiteDialect, policy); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for nil db, got %v", err)
	}
	if _, err := database.NewStore(db, dbport.SQLiteDialect, outbox.Policy{}); err == nil {
		t.Fatalf("expected error for invalid policy")
	}
	if _, err := database.NewBoundedStore(db, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 0, Inbox: 1}); !errors.Is(err, database.ErrCapacity) {
		t.Fatalf("expected ErrCapacity for non-positive Outbox capacity, got %v", err)
	}
	if _, err := database.NewBoundedStore(nil, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 1, Inbox: 1}); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for nil db in bounded store, got %v", err)
	}

	store, err := database.NewBoundedStore(db, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 1, Inbox: 1})
	if err != nil {
		t.Fatalf("NewBoundedStore: %v", err)
	}

	env1, raw1 := makeEnvelope(t, "ev-1")
	env2, raw2 := makeEnvelope(t, "ev-2")

	// Append guards: tampered raw, missing scope, missing UOW.
	if err := store.Append(authCtx, env1, []byte("bad")); !errors.Is(err, inbox.ErrContentConflict) {
		t.Fatalf("expected ErrContentConflict, got %v", err)
	}
	if err := store.Append(context.Background(), env1, raw1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without scope, got %v", err)
	}
	if err := store.Append(authCtx, env1, raw1); err == nil {
		t.Fatalf("expected UOW error outside Within")
	}

	// Append within writable UOW succeeds; second hits ErrCapacity.
	err = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Append(txCtx, env1, raw1); err != nil {
			return err
		}
		if err := store.Append(txCtx, env2, raw2); !errors.Is(err, database.ErrCapacity) {
			t.Fatalf("expected ErrCapacity on 2nd outbox row, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Within Append: %v", err)
	}

	// Claim guards + claim + fail once (retry) + claim again + complete dead + lease lost.
	if _, err := store.Claim(authCtx, "", policy); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for empty worker, got %v", err)
	}
	otherPolicy := policy
	otherPolicy.MaxAttempts = 9
	if _, err := store.Claim(authCtx, "w1", otherPolicy); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable for mismatched policy, got %v", err)
	}
	c1, err := store.Claim(authCtx, "w1", policy)
	if err != nil || c1 == nil || c1.Envelope.ID != "ev-1" || c1.Attempts != 1 {
		t.Fatalf("Claim #1: %+v err=%v", c1, err)
	}
	if cEmpty, err := store.Claim(authCtx, "w2", policy); err != nil || cEmpty != nil {
		t.Fatalf("Claim while locked: %+v err=%v", cEmpty, err)
	}
	if err := store.Complete(authCtx, *c1, false, 0, "TRANSIENT"); err != nil {
		t.Fatalf("Complete retry: %v", err)
	}
	if err := store.Complete(authCtx, *c1, true, 0, ""); !errors.Is(err, outbox.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on stale token, got %v", err)
	}
	c2, err := store.Claim(authCtx, "w1", policy)
	if err != nil || c2 == nil || c2.Attempts != 2 {
		t.Fatalf("Claim #2: %+v err=%v", c2, err)
	}
	if err := store.Complete(authCtx, *c2, false, 0, "FATAL"); err != nil {
		t.Fatalf("Complete dead: %v", err)
	}
	// Exhausted dead-sweep check: put row back as pending with attempts=2 and call Claim.
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_events_outbox SET state='pending' WHERE event_id='ev-1'`)
	if cDead, err := store.Claim(authCtx, "w1", policy); err != nil || cDead != nil {
		t.Fatalf("Claim after max attempts: %+v err=%v", cDead, err)
	}

	// Verify success Complete path on a fresh store.
	db2, mgr2, authCtx2 := setupSQLiteEvents(t, "ev_store_ok")
	store2, err := database.NewStore(db2, dbport.SQLiteDialect, policy)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := mgr2.Within(authCtx2, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store2.Append(txCtx, env1, raw1)
	}); err != nil {
		t.Fatalf("Append store2: %v", err)
	}
	okClaim, err := store2.Claim(authCtx2, "w1", policy)
	if err != nil || okClaim == nil {
		t.Fatalf("Claim store2: %v", err)
	}
	if err := store2.Complete(authCtx2, *okClaim, true, 0, ""); err != nil {
		t.Fatalf("Complete sent: %v", err)
	}

	// --- Inbox lifecycle ---
	if err := store.Persist(authCtx, "", env1, raw1, "bookstore"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Persist empty group: %v", err)
	}
	if err := store.Persist(authCtx, "grp", env1, []byte("bad"), "bookstore"); !errors.Is(err, inbox.ErrContentConflict) {
		t.Fatalf("Persist bad raw: %v", err)
	}
	if err := store.Persist(authCtx, "grp", env1, raw1, "bookstore"); err != nil {
		t.Fatalf("Persist ev-1: %v", err)
	}
	if err := store.Persist(authCtx, "grp", env1, raw1, "bookstore"); err != nil {
		t.Fatalf("Persist duplicate ev-1: %v", err)
	}
	tampered := env1
	tampered.Payload = json.RawMessage(`{"id":"tampered"}`)
	tamperedRaw, _ := distributed.Encode(tampered)
	if err := store.Persist(authCtx, "grp", tampered, tamperedRaw, "bookstore"); !errors.Is(err, inbox.ErrContentConflict) {
		t.Fatalf("Persist conflict expected ErrContentConflict, got %v", err)
	}
	if err := store.Persist(authCtx, "grp", env2, raw2, "bookstore"); !errors.Is(err, database.ErrCapacity) {
		t.Fatalf("Persist ev-2 expected ErrCapacity, got %v", err)
	}

	cand, err := store.Candidate(authCtx, "grp")
	if err != nil || cand == nil || cand.ID != "ev-1" {
		t.Fatalf("Candidate: %+v err=%v", cand, err)
	}
	if emptyCand, err := store.Candidate(authCtx, "other-grp"); err != nil || emptyCand != nil {
		t.Fatalf("Candidate empty: %+v err=%v", emptyCand, err)
	}
	if err := store.Retry(authCtx, *cand, 0, 0); !errors.Is(err, inbox.ErrUnavailable) {
		t.Fatalf("Retry invalid maxAttempts: %v", err)
	}
	if err := store.Retry(authCtx, *cand, 3, 0); err != nil {
		t.Fatalf("Retry #1: %v", err)
	}
	cand2, err := store.Candidate(authCtx, "grp")
	if err != nil || cand2 == nil || cand2.Version != cand.Version+1 {
		t.Fatalf("Candidate after retry: %+v err=%v", cand2, err)
	}

	if _, err := store.Lock(authCtx, *cand2); err == nil {
		t.Fatalf("Lock outside UOW should fail")
	}
	if err := store.Processed(authCtx, *cand2); err == nil {
		t.Fatalf("Processed outside UOW should fail")
	}

	err = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		stale := *cand2
		stale.Version = 999
		if locked, err := store.Lock(txCtx, stale); err != nil || locked {
			t.Fatalf("Lock stale version: locked=%v err=%v", locked, err)
		}
		badFp := *cand2
		badFp.Fingerprint = []byte("wrong")
		if _, err := store.Lock(txCtx, badFp); !errors.Is(err, inbox.ErrContentConflict) {
			t.Fatalf("Lock bad fingerprint expected ErrContentConflict, got %v", err)
		}
		locked, err := store.Lock(txCtx, *cand2)
		if err != nil || !locked {
			t.Fatalf("Lock valid: locked=%v err=%v", locked, err)
		}
		if err := store.Processed(txCtx, *cand2); err != nil {
			return err
		}
		if err := store.Processed(txCtx, *cand2); !errors.Is(err, inbox.ErrContentConflict) {
			t.Fatalf("double Processed expected ErrContentConflict, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Within Lock/Processed: %v", err)
	}

	// Verify Retry transitions to 'dead' when attempts+1 >= maxAttempts.
	if err := store2.Persist(authCtx2, "grp2", env2, raw2, "bookstore"); err != nil {
		t.Fatalf("Persist store2: %v", err)
	}
	cDeadCand, err := store2.Candidate(authCtx2, "grp2")
	if err != nil || cDeadCand == nil {
		t.Fatalf("Candidate store2: %v", err)
	}
	if err := store2.Retry(authCtx2, *cDeadCand, 1, 0); err != nil {
		t.Fatalf("Retry to dead: %v", err)
	}
	if afterDead, err := store2.Candidate(authCtx2, "grp2"); err != nil || afterDead != nil {
		t.Fatalf("expected no pending candidate after dead transition, got %+v err=%v", afterDead, err)
	}

	// Verify Postgres dialect lockClause & Retry set_config path fails cleanly against SQLite (exercises PG branches).
	pgStore, err := database.NewStore(db2, dbport.PostgresDialect, policy)
	if err != nil {
		t.Fatalf("NewStore PG: %v", err)
	}
	_, _ = pgStore.Claim(authCtx2, "w1", policy)
	_ = pgStore.Retry(authCtx2, *cDeadCand, 2, 0)

	// Verify closed DB error paths on Claim, Complete, Persist, Candidate, Retry.
	_ = db2.Close()
	if _, err := store2.Claim(authCtx2, "w1", policy); err == nil {
		t.Fatalf("Claim on closed DB should fail")
	}
	if err := store2.Complete(authCtx2, *okClaim, true, 0, ""); err == nil {
		t.Fatalf("Complete on closed DB should fail")
	}
	if err := store2.Persist(authCtx2, "grp2", env2, raw2, "bookstore"); err == nil {
		t.Fatalf("Persist on closed DB should fail")
	}
	if _, err := store2.Candidate(authCtx2, "grp2"); err == nil {
		t.Fatalf("Candidate on closed DB should fail")
	}
	if err := store2.Retry(authCtx2, *cDeadCand, 2, 0); err == nil {
		t.Fatalf("Retry on closed DB should fail")
	}
}

func TestStorePurgeAndErrorEdges(t *testing.T) {
	policy := outbox.Policy{
		Lease:          2 * time.Second,
		SendTimeout:    2 * time.Second,
		RetryInitial:   50 * time.Millisecond,
		RetryMax:       500 * time.Millisecond,
		MaxAttempts:    2,
		JitterFraction: 0,
	}

	// Purge validation errors: nil store, nil ctx.
	var nilStore *database.Store
	if _, err := nilStore.Purge(context.Background(), time.Now(), time.Now()); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("nilStore.Purge = %v", err)
	}

	db, mgr, authCtx := setupSQLiteEvents(t, "ev_purge_full")
	store, err := database.NewBoundedStore(db, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 2, Inbox: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Purge(nil, time.Now(), time.Now()); !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("Purge nil ctx = %v", err)
	}

	// Append + send one outbox row, persist + process one inbox row.
	env1, raw1 := makeEnvelope(t, "ev-purge-1")
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Append(txCtx, env1, raw1)
	}); err != nil {
		t.Fatal(err)
	}
	c1, err := store.Claim(authCtx, "w1", policy)
	if err != nil || c1 == nil {
		t.Fatalf("Claim: %+v %v", c1, err)
	}
	if err := store.Complete(authCtx, *c1, true, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Persist(authCtx, "grp", env1, raw1, "bookstore"); err != nil {
		t.Fatal(err)
	}
	cand, err := store.Candidate(authCtx, "grp")
	if err != nil || cand == nil {
		t.Fatalf("Candidate: %+v %v", cand, err)
	}
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		ok, err := store.Lock(txCtx, *cand)
		if err != nil || !ok {
			return errors.New("lock failed")
		}
		return store.Processed(txCtx, *cand)
	}); err != nil {
		t.Fatal(err)
	}

	// Purge both outbox and inbox rows using a future cutoff.
	future := time.Now().UTC().Add(time.Hour)
	deleted, err := store.Purge(authCtx, future, future)
	if err != nil || deleted != 2 {
		t.Fatalf("Purge = (%d, %v), want (2, nil)", deleted, err)
	}

	// MySQL dialect uses pangolin_events_outbox + " FOR UPDATE SKIP LOCKED", exercising lockClause() non-SQLite branch!
	mysqlStore, err := database.NewStore(db, dbport.MySQLDialect, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mysqlStore.Claim(authCtx, "w1", policy); err == nil {
		t.Fatal("expected SQLite syntax error on MySQL FOR UPDATE SKIP LOCKED")
	}

	// Corrupt envelope bytes in outbox triggers distributed.Decode error in Claim.
	if _, err := db.ExecContext(authCtx, `INSERT INTO pangolin_events_outbox(event_id,tenant_id,scope_kind,scope_id,envelope,next_attempt_at,created_at) VALUES('bad-ev','t1','tenant','t1',X'626164','2020-01-01T00:00:00Z','2020-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(authCtx, "w1", policy); err == nil {
		t.Fatal("expected Decode error on corrupt outbox envelope")
	}

	// Non-DB UOW manager exercises dbport.Current(ctx) errors in Append, Lock, Processed.
	noDBMgr, err := uow.NewManager(stubBaseResource{tx: minimalTx{}}, uow.DefaultOptions{
		DefaultTimeout:      2 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = noDBMgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Append(txCtx, env1, raw1); err == nil {
			t.Fatal("expected dbport.Current error in Append")
		}
		return nil
	})
	_ = noDBMgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.Lock(txCtx, *cand); err == nil {
			t.Fatal("expected dbport.Current error in Lock")
		}
		return nil
	})
	_ = noDBMgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Processed(txCtx, *cand); err == nil {
			t.Fatal("expected dbport.Current error in Processed")
		}
		return nil
	})

	// Processed with mismatched scope inside a valid DB UOW returns scope.ErrDenied.
	wrongScopeCand := *cand
	wrongScopeCand.Envelope.TenantID = "other-tenant"
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Processed(txCtx, wrongScopeCand); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("Processed mismatched scope = %v, want ErrDenied", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Lock with un-encodable envelope when matching DB row exists triggers distributed.Encode error.
	env2, raw2 := makeEnvelope(t, "ev-lock-enc")
	if err := store.Persist(authCtx, "grp", env2, raw2, "bookstore"); err != nil {
		t.Fatal(err)
	}
	cand2, err := store.Candidate(authCtx, "grp")
	if err != nil || cand2 == nil {
		t.Fatalf("Candidate2: %+v %v", cand2, err)
	}
	badEnvCand := *cand2
	badEnvCand.Envelope.Type = ""
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.Lock(txCtx, badEnvCand); err == nil {
			t.Fatal("expected distributed.Encode error in Lock")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Dropped queue_counters triggers counter update error paths in Append (bounded & unbounded), Persist (bounded & unbounded), and Purge (outbox & inbox).
	dbCnt, mgrCnt, authCnt := setupSQLiteEvents(t, "ev_drop_counters")
	boundedCnt, _ := database.NewBoundedStore(dbCnt, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 5, Inbox: 5})
	unboundedCnt, _ := database.NewStore(dbCnt, dbport.SQLiteDialect, policy)
	// Seed one sent outbox row and one processed inbox row BEFORE dropping queue_counters.
	if err := mgrCnt.Within(authCnt, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return boundedCnt.Append(txCtx, env1, raw1)
	}); err != nil {
		t.Fatal(err)
	}
	cc, _ := boundedCnt.Claim(authCnt, "w1", policy)
	_ = boundedCnt.Complete(authCnt, *cc, true, 0, "")
	_ = boundedCnt.Persist(authCnt, "grp", env1, raw1, "bookstore")
	cnd, _ := boundedCnt.Candidate(authCnt, "grp")
	_ = mgrCnt.Within(authCnt, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, _ = boundedCnt.Lock(txCtx, *cnd)
		return boundedCnt.Processed(txCtx, *cnd)
	})
	if _, err := dbCnt.ExecContext(authCnt, `DROP TABLE pangolin_events_queue_counters`); err != nil {
		t.Fatal(err)
	}
	_ = mgrCnt.Within(authCnt, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := boundedCnt.Append(txCtx, env2, raw2); err == nil {
			t.Fatal("expected bounded Append counter error")
		}
		return nil
	})
	_ = mgrCnt.Within(authCnt, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := unboundedCnt.Append(txCtx, env2, raw2); err == nil {
			t.Fatal("expected unbounded Append counter error")
		}
		return nil
	})
	if err := boundedCnt.Persist(authCnt, "grp", env2, raw2, "bookstore"); err == nil {
		t.Fatal("expected bounded Persist counter error")
	}
	if err := unboundedCnt.Persist(authCnt, "grp", env2, raw2, "bookstore"); err == nil {
		t.Fatal("expected unbounded Persist counter error")
	}
	if _, err := boundedCnt.Purge(authCnt, future, time.Time{}); err == nil {
		t.Fatal("expected Purge outbox counter error")
	}
	if _, err := boundedCnt.Purge(authCnt, time.Time{}, future); err == nil {
		t.Fatal("expected Purge inbox counter error")
	}

	// Dropped outbox & inbox tables trigger SQL error paths in Claim, Persist, Lock, Retry, Purge.
	dbDrop, mgrDrop, authDrop := setupSQLiteEvents(t, "ev_drop_tables")
	sDrop, _ := database.NewStore(dbDrop, dbport.SQLiteDialect, policy)
	_, _ = dbDrop.ExecContext(authDrop, `DROP TABLE pangolin_events_outbox`)
	_, _ = dbDrop.ExecContext(authDrop, `DROP TABLE pangolin_events_inbox`)
	if _, err := sDrop.Claim(authDrop, "w1", policy); err == nil {
		t.Fatal("expected Claim error on dropped outbox")
	}
	if err := sDrop.Persist(authDrop, "grp", env1, raw1, "bookstore"); err == nil {
		t.Fatal("expected Persist error on dropped inbox")
	}
	if err := sDrop.Retry(authDrop, *cand, 2, 0); err == nil {
		t.Fatal("expected Retry error on dropped inbox")
	}
	if _, err := sDrop.Purge(authDrop, future, time.Time{}); err == nil {
		t.Fatal("expected Purge outbox delete error")
	}
	if _, err := sDrop.Purge(authDrop, time.Time{}, future); err == nil {
		t.Fatal("expected Purge inbox delete error")
	}
	_ = mgrDrop.Within(authDrop, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := sDrop.Lock(txCtx, *cand); err == nil {
			t.Fatal("expected Lock error on dropped inbox")
		}
		return nil
	})
	_ = dbDrop.Close()
	if _, err := sDrop.Purge(authDrop, future, future); err == nil {
		t.Fatal("expected Purge BeginTx error on closed DB")
	}
}

func TestStoreSentinelClockDeterministicLease(t *testing.T) {
	fake := clock.NewSentinelFake()
	db, mgr, authCtx := setupSQLiteEvents(t, "ev_sentinel_clock")
	policy := outbox.Policy{
		Lease:          5 * time.Minute,
		SendTimeout:    time.Second,
		RetryInitial:   time.Minute,
		RetryMax:       10 * time.Minute,
		MaxAttempts:    3,
		JitterFraction: 0,
	}
	store, err := database.NewStore(db, dbport.SQLiteDialect, policy, database.WithClock(fake), database.WithClock(nil))
	if err != nil {
		t.Fatal(err)
	}
	env, err := distributed.NewEnvelope(authCtx, "bookstore", "book.created", 1, json.RawMessage(`{"id":"sc1"}`),
		distributed.WithEventID("evt-sentinel-1"),
		distributed.WithCorrelationID("corr-sc1"),
		distributed.WithClock(fake),
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := distributed.Encode(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Append(txCtx, env, raw)
	}); err != nil {
		t.Fatal(err)
	}
	// Claim at T=2099-01-01T00:00:00Z succeeds; immediate second claim returns nil because lease lasts 5m.
	claim1, err := store.Claim(authCtx, "worker-1", policy)
	if err != nil || claim1 == nil {
		t.Fatalf("first claim = (%v, %v)", claim1, err)
	}
	if claim2, err := store.Claim(authCtx, "worker-2", policy); err != nil || claim2 != nil {
		t.Fatalf("expected nil claim while leased, got (%v, %v)", claim2, err)
	}
	// Advance 4m59s: still leased!
	fake.Advance(4*time.Minute + 59*time.Second)
	if claim3, err := store.Claim(authCtx, "worker-2", policy); err != nil || claim3 != nil {
		t.Fatalf("expected nil claim before lease expiry, got (%v, %v)", claim3, err)
	}
	// Advance 2s past 5m lease: deterministic reclaim with ZERO wall-clock sleep!
	fake.Advance(2 * time.Second)
	claim4, err := store.Claim(authCtx, "worker-2", policy)
	if err != nil || claim4 == nil || claim4.Token == claim1.Token {
		t.Fatalf("expected reclaimed job with new token after Advance, got (%v, %v)", claim4, err)
	}
	if err := store.Complete(authCtx, *claim4, true, 0, ""); err != nil {
		t.Fatal(err)
	}
}
