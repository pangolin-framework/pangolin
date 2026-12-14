package application

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// recordingAuthorizer records whether each check ran inside an admitted UOW.
type recordingAuthorizer struct {
	allow  atomic.Bool
	inside atomic.Int32
	before atomic.Int32
}

func (a *recordingAuthorizer) Authorize(ctx context.Context, _ string) error {
	if _, ok := uow.Current(ctx); ok {
		a.inside.Add(1)
	} else {
		a.before.Add(1)
	}
	if !a.allow.Load() {
		return scope.ErrDenied
	}
	return nil
}

func (a *recordingAuthorizer) counts() (int32, int32) { return a.before.Load(), a.inside.Load() }

func (a *recordingAuthorizer) reset() { a.before.Store(0); a.inside.Store(0) }

// uowOnlyAuthorizer models a DB-backed authorizer that reads through the
// active UOW executor and therefore fails outside one.
type uowOnlyAuthorizer struct{}

func (uowOnlyAuthorizer) Authorize(ctx context.Context, _ string) error {
	if err := uow.Check(ctx, false); err != nil {
		return err
	}
	return nil
}

type countingIdempotency struct {
	inner    *fakeIdempotency
	executes int
}

func (c *countingIdempotency) Execute(ctx context.Context, op, key string, body []byte, work func(context.Context) ([]byte, error)) ([]byte, bool, error) {
	c.executes++
	return c.inner.Execute(ctx, op, key, body, work)
}

func TestRunnerDefaultAuthorizesInsideUOW(t *testing.T) {
	ctx := boundAppContext(t)
	m, res := newTestManager(t)

	// A UOW-only authorizer works with the default timing, both through
	// NewRunner and a Runner literal.
	viaCtor, err := NewRunner(m, uowOnlyAuthorizer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	literal := &Runner{Manager: m, Authorizer: uowOnlyAuthorizer{}}
	for _, r := range []*Runner{viaCtor, literal} {
		if v, err := RunCommand(ctx, r, CommandSpec{Permission: "books.write"}, func(c context.Context) (int, error) { return 1, uow.Check(c, true) }); err != nil || v != 1 {
			t.Fatalf("RunCommand UOW-only authorizer = %d, %v", v, err)
		}
		if v, err := RunQuery(ctx, r, QuerySpec{Permission: "books.read"}, func(context.Context) (int, error) { return 2, nil }); err != nil || v != 2 {
			t.Fatalf("RunQuery UOW-only authorizer = %d, %v", v, err)
		}
	}
	// The same authorizer fails before a UOW (the v0.8.1 timing).
	legacy, _ := NewRunner(m, uowOnlyAuthorizer{}, nil, WithAuthzTiming(AuthzTimingBeforeUOW))
	if _, err := RunCommand(ctx, legacy, CommandSpec{Permission: "books.write"}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("BeforeUOW with UOW-only authorizer = %v, want ErrRequired", err)
	}

	auth := &recordingAuthorizer{}
	auth.allow.Store(true)
	r, _ := NewRunner(m, auth, nil)
	if _, err := RunCommand(ctx, r, CommandSpec{Permission: "books.write"}, func(context.Context) (int, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	if before, inside := auth.counts(); before != 0 || inside != 1 {
		t.Fatalf("default command authz before=%d inside=%d, want 0/1", before, inside)
	}

	// In-UOW denial rolls back without running work.
	auth.allow.Store(false)
	begins := res.begins
	ran := 0
	if _, err := RunCommand(ctx, r, CommandSpec{Permission: "books.write"}, func(context.Context) (int, error) { ran++; return 1, nil }); !errors.Is(err, scope.ErrDenied) || ran != 0 || res.begins != begins+1 {
		t.Fatalf("in-UOW denial err=%v ran=%d begins=%d->%d", err, ran, begins, res.begins)
	}
	if _, err := RunQuery(ctx, r, QuerySpec{Permission: "books.read"}, func(context.Context) (int, error) { ran++; return 1, nil }); !errors.Is(err, scope.ErrDenied) || ran != 0 {
		t.Fatalf("in-UOW query denial err=%v ran=%d", err, ran)
	}
}

func TestRunnerAuthzTimingMatrix(t *testing.T) {
	ctx := boundAppContext(t)
	m, res := newTestManager(t)
	auth := &recordingAuthorizer{}
	resource := func(context.Context) error { return nil }

	cases := []struct {
		name               string
		runnerTiming       AuthzTiming
		specTiming         AuthzTiming
		withResource       bool
		wantBefore, wantIn int32
	}{
		{"in-uow", AuthzTimingInUOW, AuthzTimingDefault, false, 0, 1},
		{"in-uow-resource", AuthzTimingInUOW, AuthzTimingDefault, true, 0, 1},
		{"before", AuthzTimingBeforeUOW, AuthzTimingDefault, false, 1, 0},
		{"before-resource", AuthzTimingBeforeUOW, AuthzTimingDefault, true, 1, 1},
		{"before-and-in", AuthzTimingBeforeAndInUOW, AuthzTimingDefault, false, 1, 1},
		{"spec-overrides-runner", AuthzTimingBeforeUOW, AuthzTimingInUOW, false, 0, 1},
		{"spec-overrides-default", AuthzTimingDefault, AuthzTimingBeforeAndInUOW, true, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewRunner(m, auth, nil, WithAuthzTiming(tc.runnerTiming))
			if err != nil {
				t.Fatal(err)
			}
			var rp func(context.Context) error
			if tc.withResource {
				rp = resource
			}
			auth.allow.Store(true)
			auth.reset()
			if _, err := RunCommand(ctx, r, CommandSpec{Permission: "p", ResourcePolicy: rp, AuthzTiming: tc.specTiming}, func(context.Context) (int, error) { return 1, nil }); err != nil {
				t.Fatal(err)
			}
			if before, inside := auth.counts(); before != tc.wantBefore || inside != tc.wantIn {
				t.Fatalf("command before=%d inside=%d, want %d/%d", before, inside, tc.wantBefore, tc.wantIn)
			}
			auth.reset()
			if _, err := RunQuery(ctx, r, QuerySpec{Permission: "p", ResourcePolicy: rp, AuthzTiming: tc.specTiming}, func(context.Context) (int, error) { return 1, nil }); err != nil {
				t.Fatal(err)
			}
			if before, inside := auth.counts(); before != tc.wantBefore || inside != tc.wantIn {
				t.Fatalf("query before=%d inside=%d, want %d/%d", before, inside, tc.wantBefore, tc.wantIn)
			}
			// Denial before the UOW never opens it.
			if tc.wantBefore > 0 {
				auth.allow.Store(false)
				begins := res.begins
				if _, err := RunCommand(ctx, r, CommandSpec{Permission: "p", ResourcePolicy: rp, AuthzTiming: tc.specTiming}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, scope.ErrDenied) || res.begins != begins {
					t.Fatalf("early denial err=%v begins %d->%d", err, begins, res.begins)
				}
				if _, err := RunQuery(ctx, r, QuerySpec{Permission: "p", ResourcePolicy: rp, AuthzTiming: tc.specTiming}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, scope.ErrDenied) || res.begins != begins {
					t.Fatalf("early query denial err=%v begins %d->%d", err, begins, res.begins)
				}
			}
		})
	}
}

func TestRunnerRevokedPrincipalCannotReplayIdempotentResult(t *testing.T) {
	ctx := boundAppContext(t)
	m, _ := newTestManager(t)
	auth := &recordingAuthorizer{}
	auth.allow.Store(true)
	idem := &countingIdempotency{inner: &fakeIdempotency{}}
	r, _ := NewRunner(m, auth, idem)
	spec := CommandSpec{Permission: "orders.create", IdempotencyOp: "orders.create", IdempotencyKey: "k1"}
	if v, err := RunCommand(ctx, r, spec, func(context.Context) (string, error) { return "created", nil }); err != nil || v != "created" {
		t.Fatalf("first = %q, %v", v, err)
	}
	auth.allow.Store(false)
	executes := idem.executes
	if v, err := RunCommand(ctx, r, spec, func(context.Context) (string, error) { return "should-not-run", nil }); !errors.Is(err, scope.ErrDenied) || v != "" {
		t.Fatalf("revoked replay = %q, %v", v, err)
	}
	if idem.executes != executes {
		t.Fatalf("idempotency consulted after in-UOW denial: %d -> %d", executes, idem.executes)
	}
}

func TestRunnerAuthzTimingValidation(t *testing.T) {
	ctx := boundAppContext(t)
	m, res := newTestManager(t)
	allow := authorizer(func(context.Context, string) error { return nil })
	if _, err := NewRunner(m, allow, nil, WithAuthzTiming(AuthzTiming(99))); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("invalid runner timing = %v", err)
	}
	if _, err := NewRunner(m, allow, nil, nil); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("nil runner option = %v", err)
	}
	r, _ := NewRunner(m, allow, nil)
	begins := res.begins
	if _, err := RunCommand(ctx, r, CommandSpec{AuthzTiming: AuthzTiming(7)}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("invalid command timing = %v", err)
	}
	if _, err := RunQuery(ctx, r, QuerySpec{Permission: "p", AuthzTiming: AuthzTiming(7)}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("invalid query timing = %v", err)
	}
	corrupt := &Runner{Manager: m, Authorizer: allow, AuthzTiming: AuthzTiming(42)}
	if _, err := RunQuery(ctx, corrupt, QuerySpec{}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("corrupt runner timing = %v", err)
	}
	// Missing authorizer fails closed before the UOW under every timing.
	for _, timing := range []AuthzTiming{AuthzTimingDefault, AuthzTimingInUOW, AuthzTimingBeforeUOW, AuthzTimingBeforeAndInUOW} {
		noAuth := &Runner{Manager: m, AuthzTiming: timing}
		if _, err := RunCommand(ctx, noAuth, CommandSpec{Permission: "p"}, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("timing %d missing authorizer = %v", timing, err)
		}
	}
	if res.begins != begins {
		t.Fatalf("configuration errors opened a UOW: %d -> %d", begins, res.begins)
	}
}
