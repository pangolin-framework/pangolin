package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type errDriverConnector struct{ err error }

func (c errDriverConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.err }
func (c errDriverConnector) Driver() driver.Driver                        { return nil }

func validJobsPolicy() jobs.Policy {
	return jobs.Policy{
		Lease:            5 * time.Second,
		ExecutionTimeout: 3 * time.Second,
		CleanupTimeout:   time.Second,
		PollInterval:     50 * time.Millisecond,
		RetryInitial:     50 * time.Millisecond,
		RetryMax:         500 * time.Millisecond,
		Retention:        time.Hour,
		MaxAttempts:      2,
		Concurrency:      1,
		BatchSize:        1,
		MaxPending:       10,
	}
}

func TestJobsPostgresCapacityErrorsAndProvisionGuards(t *testing.T) {
	type coded interface {
		Code() string
		HTTPStatus() int
	}
	for _, tc := range []struct {
		code string
		want error
	}{
		{errCodeCapacityExceeded, jobs.ErrCapacity},
		{errCodeUnprovisioned, ErrCapacityUnprovisioned},
		{errCodeConfigConflict, ErrCapacityConfigConflict},
		{errCodeCapacityRequired, ErrCapacityRequired},
		{errCodeUpgradeRequired, ErrCapacityUpgradeRequired},
	} {
		got := capacityOf(&pgconn.PgError{Code: tc.code})
		if !errors.Is(got, tc.want) {
			t.Fatalf("capacityOf(%s) = %v, want %v", tc.code, got, tc.want)
		}
		if c, ok := tc.want.(coded); !ok || c.Code() == "" || c.HTTPStatus() < 400 || tc.want.Error() == "" {
			t.Fatalf("unexpected error contract for %v", tc.want)
		}
	}
	other := errors.New("other")
	if !errors.Is(capacityOf(other), other) {
		t.Fatal("capacityOf altered non-PG error")
	}

	ctx := context.Background()
	if err := ProvisionQueue(ctx, nil, 10, "install"); err == nil {
		t.Fatal("nil db accepted")
	}
	fakeDB := sql.OpenDB(errDriverConnector{err: errors.New("offline")})
	defer fakeDB.Close()
	if err := ProvisionQueue(ctx, fakeDB, 10, "bad"); err == nil {
		t.Fatal("invalid action accepted")
	}
	if err := ProvisionQueue(ctx, fakeDB, 0, "install"); !errors.Is(err, jobs.ErrCapacity) {
		t.Fatalf("non-positive capacity: %v", err)
	}
	if err := ProvisionQueue(ctx, fakeDB, 10, "resize"); err == nil {
		t.Fatal("expected db error from offline ProvisionQueue")
	}
}

func TestJobsPostgresStoreGuardsAndClosedPool(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgres://fixture:fixture@127.0.0.1:1/closed?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()

	reg, err := jobs.NewRegistry(1024, jobs.Definition{
		Type: "mail.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := validJobsPolicy()
	allow := func(context.Context, string) error { return nil }
	deny := func(context.Context, string) error { return scope.ErrDenied }

	if _, err := NewStore(nil, reg, pol, allow); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewStore(pool, reg, jobs.Policy{}, allow); err == nil {
		t.Fatal("invalid policy accepted")
	}
	st, err := NewStore(pool, reg, pol, allow, WithClock(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := clock.NewSentinelFake()
	clkSt, err := NewStore(pool, reg, pol, allow, WithClock(fake))
	if err != nil {
		t.Fatal(err)
	}
	if !clkSt.now().Equal(clock.SentinelTime) {
		t.Fatalf("WithClock now = %v, want %v", clkSt.now(), clock.SentinelTime)
	}
	fake.Advance(time.Minute)
	if !clkSt.now().Equal(clock.SentinelTime.Add(time.Minute)) {
		t.Fatalf("WithClock advanced now = %v", clkSt.now())
	}
	denySt, _ := NewStore(pool, reg, pol, deny)

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	bound, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	j := jobs.Job{
		ID: "j1", Type: "mail.send", Version: 1,
		Owner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Actor: scope.PrincipalRef{Kind: "user", ID: "alice"},
		DueAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Hour),
		Payload: json.RawMessage(`{}`),
	}
	badJ := j
	badJ.Type = "unknown"
	claim := jobs.Claim{Job: j, Token: "tok", Attempts: 2}

	for _, fn := range []func() error{
		func() error { return st.Enqueue(ctx, j) },
		func() error { return denySt.Enqueue(bound, j) },
		func() error { return st.Enqueue(bound, badJ) },
		func() error { return st.Enqueue(bound, j) },
		func() error { _, e := st.Claim(ctx, ""); return e },
		func() error { _, e := st.Claim(ctx, "w1"); return e },
		func() error { return st.Finish(ctx, claim, true, 0, "") },
		func() error { return st.Finish(ctx, claim, false, time.Second, "boom") },
		func() error { _, e := st.Cancelled(ctx, claim); return e },
		func() error { return st.Release(ctx, claim) },
		func() error { return denySt.Cancel(bound, j.ID, "tr") },
		func() error { return st.Cancel(ctx, j.ID, "tr") },
		func() error { return st.Cancel(bound, j.ID, "tr") },
		func() error { return st.Replay(bound, j.ID, "tr") },
		func() error { _, e := st.Purge(ctx); return e },
		func() error { _, e := st.Stats(ctx); return e },
	} {
		if err := fn(); err == nil {
			t.Fatal("expected guard/closed-pool error")
		}
	}
}
