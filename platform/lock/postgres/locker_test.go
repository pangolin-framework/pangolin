package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/lock"
)

// fakePGDriver simulates PostgreSQL session advisory locks for unit tests.
type fakePGState struct {
	mu          sync.Mutex
	held        map[int64]int // advKey -> connID
	fences      map[string]int64
	nextConnID  int
	closedConns int
	failAcquire error
	failRenew   error
	failUnlock  error
	unlockFalse bool
}

type fakePGDriver struct{ state *fakePGState }

func (d *fakePGDriver) Open(string) (driver.Conn, error) {
	d.state.mu.Lock()
	defer d.state.mu.Unlock()
	d.state.nextConnID++
	return &fakePGConn{state: d.state, id: d.state.nextConnID}, nil
}

type fakePGConn struct {
	state *fakePGState
	id    int
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *fakePGConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func (c *fakePGConn) Close() error {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	c.state.closedConns++
	for k, owner := range c.state.held {
		if owner == c.id {
			delete(c.state.held, k)
		}
	}
	return nil
}

func (c *fakePGConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "pg_advisory_unlock") {
		c.state.mu.Lock()
		defer c.state.mu.Unlock()
		key := args[0].Value.(int64)
		if c.state.held[key] == c.id {
			delete(c.state.held, key)
		}
		return driver.RowsAffected(1), nil
	}
	return driver.RowsAffected(0), nil
}

func (c *fakePGConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	switch {
	case strings.Contains(query, "pg_try_advisory_lock"):
		if c.state.failAcquire != nil {
			return nil, c.state.failAcquire
		}
		key := args[0].Value.(int64)
		if _, exists := c.state.held[key]; exists {
			return &singleRow{val: false}, nil
		}
		c.state.held[key] = c.id
		return &singleRow{val: true}, nil
	case strings.Contains(query, "pg_advisory_unlock"):
		if c.state.failUnlock != nil {
			return nil, c.state.failUnlock
		}
		key := args[0].Value.(int64)
		if c.state.unlockFalse || c.state.held[key] != c.id {
			return &singleRow{val: false}, nil
		}
		delete(c.state.held, key)
		return &singleRow{val: true}, nil
	case strings.HasPrefix(query, "SELECT 1"):
		if c.state.failRenew != nil {
			return nil, c.state.failRenew
		}
		return &singleRow{val: int64(1)}, nil
	case strings.Contains(query, "ON CONFLICT (lock_key)"):
		k := args[0].Value.(string)
		c.state.fences[k]++
		return &singleRow{val: c.state.fences[k]}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

type singleRow struct {
	val  any
	done bool
}

func (r *singleRow) Columns() []string { return []string{"v"} }
func (r *singleRow) Close() error      { return nil }
func (r *singleRow) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

func openFakePG(t *testing.T) (*sql.DB, *fakePGState) {
	t.Helper()
	st := &fakePGState{held: map[int64]int{}, fences: map[string]int64{}}
	name := "fakepglock_" + t.Name()
	sql.Register(name, &fakePGDriver{state: st})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, st
}

func TestPostgresLockerLifecycle(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil db, got %v", err)
	}
	db, st := openFakePG(t)
	now := time.Now()
	l, err := New(db,
		WithKeyPrefix("pangolin"),
		WithClock(clock.Func(func() time.Time { return now })),
		WithFencingSource(TableFencing("pangolin.lock_fences")),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// AdvisoryKey determinism and namespace separation.
	if AdvisoryKey("a", "k") == AdvisoryKey("b", "k") {
		t.Fatal("prefix should separate advisory keys")
	}

	lease1, err := l.Acquire(ctx, "job:sync", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if lease1.Key() != "job:sync" || lease1.Token() == "" || lease1.FencingToken() != 1 {
		t.Fatalf("unexpected lease1: key=%q tok=%q fence=%d", lease1.Key(), lease1.Token(), lease1.FencingToken())
	}
	if !lease1.ExpiresAt().Equal(now.Add(10 * time.Second)) {
		t.Fatalf("unexpected expiresAt: %v", lease1.ExpiresAt())
	}

	// Second acquire while held fails with ErrNotAcquired.
	if _, err := l.Acquire(ctx, "job:sync", 10*time.Second); !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("expected ErrNotAcquired, got %v", err)
	}

	// Renew succeeds and extends TTL.
	now = now.Add(4 * time.Second)
	if err := lease1.Renew(ctx, 15*time.Second); err != nil {
		t.Fatalf("renew failed: %v", err)
	}
	if !lease1.ExpiresAt().Equal(now.Add(15 * time.Second)) {
		t.Fatalf("unexpected renewed expiresAt: %v", lease1.ExpiresAt())
	}

	// Release is idempotent.
	if err := lease1.Release(ctx); err != nil {
		t.Fatalf("release failed: %v", err)
	}
	if err := lease1.Release(ctx); err != nil {
		t.Fatalf("second release failed: %v", err)
	}

	// Re-acquire gets fencing token 2.
	lease2, err := l.Acquire(ctx, "job:sync", 5*time.Second)
	if err != nil || lease2.FencingToken() != 2 {
		t.Fatalf("expected fence 2, got lease=%v err=%v", lease2, err)
	}

	// Expired renew fails with ErrLeaseLost and releases conn.
	now = now.Add(6 * time.Second)
	if err := lease2.Renew(ctx, 5*time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on expired renew, got %v", err)
	}

	// Renew connection failure reports ErrLeaseLost.
	lease3, err := l.Acquire(ctx, "job:sync", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st.failRenew = errors.New("conn broken")
	if err := lease3.Renew(ctx, 5*time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on broken conn renew, got %v", err)
	}
	st.failRenew = nil

	// Release after expiry reports ErrLeaseLost.
	lease4, err := l.Acquire(ctx, "job:sync", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	if err := lease4.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on expired release, got %v", err)
	}
}

func TestPostgresLockerErrorsAndDefaultFencing(t *testing.T) {
	db, st := openFakePG(t)
	l, _ := New(db)
	ctx := context.Background()

	if _, err := l.Acquire(nil, "k", time.Second); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("nil ctx: %v", err)
	}
	if _, err := l.Acquire(ctx, "", time.Second); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("empty key: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := l.Acquire(cancelled, "k", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled acquire: %v", err)
	}

	// Default monotonic fencing without custom FencingSource.
	lease, err := l.Acquire(ctx, "default-fence", time.Minute)
	if err != nil || lease.FencingToken() != 1 {
		t.Fatalf("default fence: %v %v", lease, err)
	}
	if err := lease.Renew(ctx, 0); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("zero ttl renew: %v", err)
	}
	if err := lease.Renew(cancelled, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled renew: %v", err)
	}
	if err := lease.Release(nil); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("nil ctx release: %v", err)
	}
	// Release with a canceled context MUST still unlock via context.WithoutCancel!
	if err := lease.Release(cancelled); err != nil {
		t.Fatalf("cancelled release should still unlock cleanly, got %v", err)
	}
	// Re-acquire immediately proves no lock leaked after canceled release.
	leaseRe, err := l.Acquire(ctx, "default-fence", time.Minute)
	if err != nil {
		t.Fatalf("lock leaked after cancelled release: %v", err)
	}

	// Unlock false maps to ErrLeaseLost AND discards the connection (ErrBadConn).
	st.mu.Lock()
	closedBefore := st.closedConns
	st.unlockFalse = true
	st.mu.Unlock()
	if err := leaseRe.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on unlock=false, got %v", err)
	}
	st.mu.Lock()
	closedAfter := st.closedConns
	st.unlockFalse = false
	st.mu.Unlock()
	if closedAfter <= closedBefore {
		t.Fatalf("expected connection discarded via ErrBadConn on unlock=false (before=%d after=%d)", closedBefore, closedAfter)
	}

	// FencingSource failure unlocks and returns error.
	boom := errors.New("fence error")
	lFailFence, _ := New(db, WithFencingSource(func(context.Context, *sql.Conn, string) (uint64, error) {
		return 0, boom
	}))
	if _, err := lFailFence.Acquire(ctx, "fail-fence", time.Minute); !errors.Is(err, boom) {
		t.Fatalf("expected fence boom, got %v", err)
	}
	// Verify advisory lock was released after fencing failure.
	leaseAfter, err := l.Acquire(ctx, "fail-fence", time.Minute)
	if err != nil {
		t.Fatalf("lock leaked after fencing failure: %v", err)
	}
	st.mu.Lock()
	closedBefore = st.closedConns
	st.failUnlock = errors.New("unlock err")
	st.mu.Unlock()
	if err := leaseAfter.Release(ctx); err == nil {
		t.Fatal("expected unlock error")
	}
	st.mu.Lock()
	closedAfter = st.closedConns
	st.failUnlock = nil
	st.mu.Unlock()
	if closedAfter <= closedBefore {
		t.Fatalf("expected connection discarded via ErrBadConn on unlock error (before=%d after=%d)", closedBefore, closedAfter)
	}

	st.failAcquire = errors.New("acquire err")
	if _, err := l.Acquire(ctx, "fail-acq", time.Minute); err == nil {
		t.Fatal("expected acquire error")
	}
}

func TestPostgresLockerTTLExpiryTimerAndValidation(t *testing.T) {
	db, _ := openFakePG(t)
	db.SetMaxOpenConns(1) // Pool of 1 proves dropped lease doesn't exhaust pool!
	fake := clock.NewSentinelFake()
	l, err := New(db, WithKeyPrefix("ttl-test"), WithClock(fake))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Dropped lease auto-releases on TTL timer expiry without deadlocking pool.
	l1, err := l.Acquire(ctx, "dropped", 30*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	// Advance virtual clock past TTL so AfterFunc fires synchronously and returns connection to pool.
	fake.Advance(30 * time.Millisecond)
	l2, err := l.Acquire(ctx, "dropped", 200*time.Millisecond)
	if err != nil {
		t.Fatalf("expected re-acquire after timer expiry, got %v", err)
	}
	if err := l1.Renew(ctx, time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on expired l1.Renew, got %v", err)
	}
	if err := l1.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on first l1.Release after timer expiry, got %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("expected idempotent nil on second l1.Release, got %v", err)
	}

	// 2. Renew resets expiration timer so lease stays alive past original TTL.
	if err := l2.Renew(ctx, 250*time.Millisecond); err != nil {
		t.Fatalf("renew failed: %v", err)
	}
	_ = l2.Release(ctx)

	// 3. AdvisoryKey length-prefixed SHA-256 prevents boundary ambiguity.
	if AdvisoryKey("a\x00b", "c") == AdvisoryKey("a", "b\x00c") {
		t.Fatal("length-prefixed SHA-256 should prevent NUL boundary collision")
	}
	if AdvisoryKey("ab", "c") == AdvisoryKey("a", "bc") {
		t.Fatal("length-prefixed SHA-256 should prevent concatenation collision")
	}

	// 4. TableFencing rejects invalid/malicious table identifiers.
	for _, bad := range []string{
		"",
		"a.b.c",
		"fences; DROP TABLE users",
		"1invalid",
		"schema.1bad",
		"schema.\"quoted\"",
		" a.b",
		"a.",
		".b",
		strings.Repeat("a", 64),
	} {
		fn := TableFencing(bad)
		if _, err := fn(ctx, nil, "k"); !errors.Is(err, lock.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for TableFencing(%q), got %v", bad, err)
		}
	}

	// 5. Virtual TimerClock drives AfterFunc TTL expiry without wall-clock sleeps.
	t.Run("virtual-clock-ttl", func(t *testing.T) {
		fake := clock.NewSentinelFake()
		dbVirt, _ := openFakePG(t)
		dbVirt.SetMaxOpenConns(1)
		lVirt, err := New(dbVirt, WithKeyPrefix("virt-ttl"), WithClock(fake))
		if err != nil {
			t.Fatal(err)
		}
		lv1, err := lVirt.Acquire(ctx, "virt-dropped", 10*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !lv1.ExpiresAt().Equal(clock.SentinelTime.Add(10 * time.Minute)) {
			t.Fatalf("lv1 ExpiresAt = %v", lv1.ExpiresAt())
		}
		fake.Advance(10 * time.Minute)
		lv2, err := lVirt.Acquire(ctx, "virt-dropped", 5*time.Minute)
		if err != nil {
			t.Fatalf("re-acquire after virtual TTL expiry failed: %v", err)
		}
		_ = lv2.Release(ctx)
	})
}

// TestRealPostgresAdvisoryLock exercises real PostgreSQL when a Postgres DSN
// (PANGOLIN_POSTGRES_DSN, PANGOLIN_DATABASE_POSTGRES_DSN, or PANGOLIN_M1_APP_DSN) is set.
func TestRealPostgresAdvisoryLock(t *testing.T) {
	dsn := os.Getenv("PANGOLIN_POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("PANGOLIN_DATABASE_POSTGRES_DSN")
	}
	if dsn == "" {
		dsn = os.Getenv("PANGOLIN_M1_APP_DSN")
	}
	if dsn == "" {
		t.Skip("PANGOLIN_POSTGRES_DSN not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(4)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	locker, err := New(db, WithKeyPrefix("pangolin-live-test"))
	if err != nil {
		t.Fatal(err)
	}
	key := "live-lock-" + time.Now().Format("20060102150405.000000")
	l1, err := locker.Acquire(ctx, key, 10*time.Second)
	if err != nil {
		t.Fatalf("live acquire 1 failed: %v", err)
	}
	if _, err := locker.Acquire(ctx, key, 10*time.Second); !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("live contention expected ErrNotAcquired, got %v", err)
	}
	if err := l1.Renew(ctx, 10*time.Second); err != nil {
		t.Fatalf("live renew failed: %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("live release failed: %v", err)
	}
	l2, err := locker.Acquire(ctx, key, 10*time.Second)
	if err != nil {
		t.Fatalf("live re-acquire failed: %v", err)
	}
	_ = l2.Release(ctx)
}
