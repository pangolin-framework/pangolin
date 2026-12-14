package application

import (
	"context"
	"encoding/json"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// IdempotencyExecutor matches *idempotency.Store while keeping the application
// layer free of concrete database adapter imports.
type IdempotencyExecutor interface {
	Execute(ctx context.Context, operation, key string, body []byte, work func(context.Context) ([]byte, error)) ([]byte, bool, error)
}

// AuthzTiming selects where Runner evaluates Permission relative to the unit
// of work. Configuration errors (missing Authorizer, ResourcePolicy without
// Permission, invalid idempotency or UOW options, invalid timing) always fail
// closed before a UOW is opened, whatever the timing.
type AuthzTiming uint8

const (
	// AuthzTimingDefault inherits Runner.AuthzTiming; when that is also the
	// default it resolves to AuthzTimingInUOW.
	AuthzTimingDefault AuthzTiming = iota
	// AuthzTimingInUOW evaluates Permission and the optional ResourcePolicy
	// inside the admitted UOW, with the transaction context, before
	// idempotency replay and work. Authorizers reading through
	// database.Current(ctx) or locking live rows share the UOW snapshot.
	AuthzTimingInUOW
	// AuthzTimingBeforeUOW evaluates Permission before opening the UOW and
	// only the ResourcePolicy (when set) inside it (v0.8.1 behavior).
	AuthzTimingBeforeUOW
	// AuthzTimingBeforeAndInUOW rejects early before opening the UOW and
	// re-evaluates Permission plus the optional ResourcePolicy inside it.
	AuthzTimingBeforeAndInUOW
)

// Valid reports whether t is a known timing.
func (t AuthzTiming) Valid() bool { return t <= AuthzTimingBeforeAndInUOW }

// Runner is a single DI-injectable operation runner combining UOW admission,
// authorization policy checks and optional command idempotency.
type Runner struct {
	Manager     uow.UnitOfWorkManager
	Authorizer  policy.Authorizer
	Idempotency IdempotencyExecutor
	// AuthzTiming is the default authorization timing for all operations;
	// CommandSpec/QuerySpec.AuthzTiming overrides it per operation.
	AuthzTiming AuthzTiming
}

// RunnerOption configures a Runner at construction.
type RunnerOption func(*Runner) error

// WithAuthzTiming sets the Runner default authorization timing.
func WithAuthzTiming(timing AuthzTiming) RunnerOption {
	return func(r *Runner) error {
		if !timing.Valid() {
			return uow.ErrOptionsInvalid
		}
		r.AuthzTiming = timing
		return nil
	}
}

// NewRunner creates a Runner with a required UnitOfWorkManager and optional
// Authorizer and IdempotencyExecutor. Attempting a permissioned or idempotent
// operation without the corresponding dependency fails closed.
func NewRunner(manager uow.UnitOfWorkManager, authorizer policy.Authorizer, idempotency IdempotencyExecutor, opts ...RunnerOption) (*Runner, error) {
	if isNilInterface(manager) {
		return nil, uow.ErrOptionsInvalid
	}
	r := &Runner{Manager: manager, Authorizer: authorizer, Idempotency: idempotency}
	for _, opt := range opts {
		if opt == nil {
			return nil, uow.ErrOptionsInvalid
		}
		if err := opt(r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// CommandSpec declares the authorization, UOW and optional idempotency policy
// of one command execution.
type CommandSpec struct {
	Permission     string
	ResourcePolicy policy.ResourcePolicy
	Options        *uow.Options
	IdempotencyOp  string
	IdempotencyKey string
	Fingerprint    []byte
	// AuthzTiming overrides Runner.AuthzTiming for this operation.
	AuthzTiming AuthzTiming
}

// QuerySpec declares the authorization and UOW policy of one query execution.
type QuerySpec struct {
	Permission     string
	ResourcePolicy policy.ResourcePolicy
	Options        *uow.Options
	// AuthzTiming overrides Runner.AuthzTiming for this operation.
	AuthzTiming AuthzTiming
}

func resolveAuthzTiming(runner, spec AuthzTiming) (AuthzTiming, error) {
	if !runner.Valid() || !spec.Valid() {
		return 0, uow.ErrOptionsInvalid
	}
	timing := spec
	if timing == AuthzTimingDefault {
		timing = runner
	}
	if timing == AuthzTimingDefault {
		timing = AuthzTimingInUOW
	}
	return timing, nil
}

// authzPlan holds the validated authorization decision points of one call.
type authzPlan struct {
	authorizer policy.Authorizer
	permission string
	resource   policy.ResourcePolicy
	timing     AuthzTiming
}

// planAuthz validates the authorization configuration without evaluating it.
func planAuthz(r *Runner, permission string, resource policy.ResourcePolicy, specTiming AuthzTiming) (authzPlan, error) {
	if resource != nil && permission == "" {
		return authzPlan{}, scope.ErrDenied
	}
	timing, err := resolveAuthzTiming(r.AuthzTiming, specTiming)
	if err != nil {
		return authzPlan{}, err
	}
	if permission != "" && isNilInterface(r.Authorizer) {
		return authzPlan{}, scope.ErrDenied
	}
	return authzPlan{authorizer: r.Authorizer, permission: permission, resource: resource, timing: timing}, nil
}

// before evaluates the entry permission outside the UOW when the timing asks.
func (p authzPlan) before(ctx context.Context) error {
	if p.permission == "" || (p.timing != AuthzTimingBeforeUOW && p.timing != AuthzTimingBeforeAndInUOW) {
		return nil
	}
	return policy.Require(ctx, p.authorizer, p.permission, nil)
}

// inside evaluates authorization with the UOW transaction context.
func (p authzPlan) inside(ctx context.Context) error {
	if p.permission == "" {
		return nil
	}
	if p.timing == AuthzTimingBeforeUOW && p.resource == nil {
		return nil
	}
	return policy.Require(ctx, p.authorizer, p.permission, p.resource)
}

// RunCommand executes work under a ReadWrite transactional unit of work
// (honoring compatible spec.Options overrides), enforcing authorization at the
// resolved AuthzTiming and optional command idempotency with JSON replay.
// Inside the UOW, authorization always precedes idempotency replay, so a
// revoked principal never replays an earlier stored result. Any missing
// Authorizer for a Permission or missing IdempotencyExecutor for an idempotent
// spec fails closed before the UOW is opened.
func RunCommand[T any](ctx context.Context, r *Runner, spec CommandSpec, work func(context.Context) (T, error)) (T, error) {
	var zero T
	if r == nil || isNilInterface(r.Manager) || isNilInterface(ctx) || work == nil {
		return zero, uow.ErrOptionsInvalid
	}
	plan, err := planAuthz(r, spec.Permission, spec.ResourcePolicy, spec.AuthzTiming)
	if err != nil {
		return zero, err
	}
	useIdempotency := spec.IdempotencyOp != "" || spec.IdempotencyKey != "" || len(spec.Fingerprint) > 0
	if useIdempotency {
		if isNilInterface(r.Idempotency) || spec.IdempotencyOp == "" || spec.IdempotencyKey == "" {
			return zero, uow.ErrOptionsInvalid
		}
	}
	opts := uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}
	if spec.Options != nil {
		opts = *spec.Options
		if opts.Mode == uow.AccessDefault {
			opts.Mode = uow.ReadWrite
		}
		if opts.Transaction == uow.TransactionAuto {
			opts.Transaction = uow.Transactional
		}
		if opts.Mode != uow.ReadWrite || opts.Transaction != uow.Transactional {
			return zero, uow.ErrOptionsInvalid
		}
	}
	if err := plan.before(ctx); err != nil {
		return zero, err
	}

	return executeResult(ctx, r.Manager, opts, func(c context.Context) (T, error) {
		var empty T
		if err := plan.inside(c); err != nil {
			return empty, err
		}
		if !useIdempotency {
			return work(c)
		}
		fingerprint := spec.Fingerprint
		if len(fingerprint) == 0 {
			fingerprint = []byte("{}")
		}
		var fresh T
		raw, replayed, err := r.Idempotency.Execute(c, spec.IdempotencyOp, spec.IdempotencyKey, fingerprint, func(ic context.Context) ([]byte, error) {
			val, workErr := work(ic)
			if workErr != nil {
				return nil, workErr
			}
			encoded, marshalErr := json.Marshal(val)
			if marshalErr != nil {
				return nil, marshalErr
			}
			fresh = val
			return encoded, nil
		})
		if err != nil {
			return empty, err
		}
		if !replayed {
			return fresh, nil
		}
		var out T
		if err := json.Unmarshal(raw, &out); err != nil {
			return empty, err
		}
		return out, nil
	})
}

// RunQuery executes work under a ReadOnly unit of work (honoring compatible
// spec.Options overrides) with fail-closed authorization evaluated at the
// resolved AuthzTiming.
func RunQuery[T any](ctx context.Context, r *Runner, spec QuerySpec, work func(context.Context) (T, error)) (T, error) {
	var zero T
	if r == nil || isNilInterface(r.Manager) || isNilInterface(ctx) || work == nil {
		return zero, uow.ErrOptionsInvalid
	}
	plan, err := planAuthz(r, spec.Permission, spec.ResourcePolicy, spec.AuthzTiming)
	if err != nil {
		return zero, err
	}
	opts := uow.Options{Mode: uow.ReadOnly}
	if spec.Options != nil {
		opts = *spec.Options
		if opts.Mode == uow.AccessDefault {
			opts.Mode = uow.ReadOnly
		}
		if opts.Mode != uow.ReadOnly {
			return zero, uow.ErrOptionsInvalid
		}
	}
	if err := plan.before(ctx); err != nil {
		return zero, err
	}

	return executeResult(ctx, r.Manager, opts, func(c context.Context) (T, error) {
		var empty T
		if err := plan.inside(c); err != nil {
			return empty, err
		}
		return work(c)
	})
}
