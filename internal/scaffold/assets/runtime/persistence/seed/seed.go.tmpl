// Package seed executes modular, Entity-First, dialect-neutral, idempotent data
// seeding in Module DAG topological order.
//
// In multi-tenant deployments, each tenant target is detached from any outer
// UOW and receives a freshly bound, trusted security/scope.ScopeRef via a
// controlled ScopeBinder. Seed contributors work with strongly-typed domain
// entities and repository ports (EnsureEntities[T, K]) rather than raw
// dialect-specific SQL scripts, ensuring compile-time entity safety and
// configuration-driven portability across PostgreSQL, MySQL, and SQLite.
package seed

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrInvalidContributor reports a contributor with missing name/fn or unknown module.
	ErrInvalidContributor = errors.New("SEED_INVALID_CONTRIBUTOR")
	// ErrDuplicateContributor reports two contributors sharing the same name.
	ErrDuplicateContributor = errors.New("SEED_DUPLICATE_CONTRIBUTOR")
	// ErrMissingScopeBinder reports a scoped target run without a trusted ScopeBinder.
	ErrMissingScopeBinder = errors.New("SEED_MISSING_SCOPE_BINDER")
	// ErrInvalidEntity reports an entity that failed domain validation or
	// versioned entity invariants (e.g. Version <= 0) before seeding.
	ErrInvalidEntity = errors.New("SEED_INVALID_ENTITY")
)

// ScopeBinder installs a trusted ScopeRef binding into ctx for each tenant/scope target.
// *scope.Resolver satisfies this interface directly.
type ScopeBinder interface {
	Bind(ctx context.Context, ref scope.ScopeRef) (context.Context, error)
}

// Target identifies one seeding scope (for example a specific tenant or org scope).
type Target struct {
	Name  string
	Scope scope.ScopeRef
}

// TenantTarget builds a Target for a tenant's root scope.
func TenantTarget(tenantID string) Target {
	return Target{
		Name: tenantID,
		Scope: scope.ScopeRef{
			TenantID: tenantID,
			Kind:     "tenant",
			ID:       tenantID,
		},
	}
}

// Context carries the bound operation context, target, deterministic UTC clock,
// configured SQL dialect, and optional DI resolver into a Contributor.
type Context struct {
	ctx      context.Context
	target   Target
	clock    clock.Clock
	dialect  database.Dialect
	services di.Resolver
}

func (c Context) Context() context.Context  { return c.ctx }
func (c Context) Target() Target            { return c.target }
func (c Context) Dialect() database.Dialect { return c.dialect }
func (c Context) Services() di.Resolver     { return c.services }
func (c Context) Now() time.Time {
	return clock.Effective(c.clock).Now().UTC()
}

// Contributor registers one idempotent seed unit owned by Module.
type Contributor struct {
	Name   string
	Module string
	Order  int
	Seed   func(Context) error
}

// StepRecord records one planned or executed contributor run.
type StepRecord struct {
	Target      string
	Scope       scope.ScopeRef
	Module      string
	Contributor string
	DryRun      bool
}

// Report summarizes a Runner.Run invocation.
type Report struct {
	Steps []StepRecord
}

// Options configures a seeding Runner.
type Options struct {
	// Plan optionally supplies the Module DAG topological order. When set,
	// contributors execute strictly in Plan.Ordered module order.
	Plan *module.Plan
	// ModuleOrder optionally supplies an explicit module order when Plan is nil.
	ModuleOrder []string
	// Binder binds each Target.Scope into a trusted security/scope context.
	// Required whenever any Target has a non-empty Scope.
	Binder ScopeBinder
	// UOW optionally wraps each contributor execution in an independent
	// ReadWrite Unit of Work.
	UOW uow.UnitOfWorkManager
	// Dialect carries the configured SQL dialect (resolved from config/resource).
	Dialect database.Dialect
	// Clock optionally supplies a deterministic UTC time source for seeding.
	Clock clock.Clock
	// Services optionally exposes the sealed DI resolver to seed contributors.
	Services di.Resolver
	// DryRun plans all steps without executing Contributor.Seed functions.
	DryRun bool
	// FilterModule optionally restricts execution to a single module name.
	FilterModule string
}

// Runner coordinates ordered, idempotent seeding across modules and targets.
type Runner struct {
	opts         Options
	moduleRank   map[string]int
	contributors []Contributor
	seenNames    map[string]struct{}
}

// NewRunner creates a Runner configured with opts.
func NewRunner(opts Options) *Runner {
	rank := map[string]int{}
	if opts.Plan != nil {
		for i, m := range opts.Plan.Ordered {
			rank[m.Name] = i
		}
	} else {
		for i, name := range opts.ModuleOrder {
			rank[name] = i
		}
	}
	return &Runner{
		opts:       opts,
		moduleRank: rank,
		seenNames:  map[string]struct{}{},
	}
}

// Register adds a Contributor to the runner.
func (r *Runner) Register(c Contributor) error {
	name := strings.TrimSpace(c.Name)
	mod := strings.TrimSpace(c.Module)
	if name == "" || mod == "" || c.Seed == nil {
		return fmt.Errorf("%w: contributor requires non-empty Name, Module, and Seed function", ErrInvalidContributor)
	}
	if _, dup := r.seenNames[name]; dup {
		return fmt.Errorf("%w: duplicate seed contributor %q", ErrDuplicateContributor, name)
	}
	if len(r.moduleRank) > 0 {
		if _, ok := r.moduleRank[mod]; !ok {
			return fmt.Errorf("%w: module %q is not present in the module DAG plan", ErrInvalidContributor, mod)
		}
	}
	c.Name = name
	c.Module = mod
	r.seenNames[name] = struct{}{}
	r.contributors = append(r.contributors, c)
	return nil
}

// Ordered returns contributors sorted deterministically by Module DAG rank,
// then Contributor.Order, then Contributor.Name.
func (r *Runner) Ordered() []Contributor {
	out := make([]Contributor, 0, len(r.contributors))
	filter := strings.TrimSpace(r.opts.FilterModule)
	for _, c := range r.contributors {
		if filter != "" && c.Module != filter {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, oki := r.moduleRank[out[i].Module]
		rj, okj := r.moduleRank[out[j].Module]
		if oki && okj && ri != rj {
			return ri < rj
		}
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Run executes all registered contributors in Module DAG order for each target.
// Each target is detached from any outer UOW and bound to its own trusted
// ScopeRef via Options.Binder before running contributors.
func (r *Runner) Run(ctx context.Context, targets ...Target) (Report, error) {
	if ctx == nil {
		return Report{}, errors.New("seed: context required")
	}
	if len(targets) == 0 {
		targets = []Target{{Name: "host"}}
	}
	ordered := r.Ordered()
	report := Report{Steps: make([]StepRecord, 0, len(targets)*len(ordered))}

	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		targetName := target.Name
		if targetName == "" {
			targetName = target.Scope.TenantID
		}
		hasScope := target.Scope.TenantID != "" || target.Scope.Kind != "" || target.Scope.ID != ""
		targetCtx := uow.Detach(ctx)
		if hasScope && !r.opts.DryRun {
			if r.opts.Binder == nil {
				return report, fmt.Errorf("%w: target %q specifies scope %+v without a ScopeBinder", ErrMissingScopeBinder, targetName, target.Scope)
			}
			var err error
			targetCtx, err = r.opts.Binder.Bind(targetCtx, target.Scope)
			if err != nil {
				return report, fmt.Errorf("seed bind target %q: %w", targetName, err)
			}
		}

		for _, c := range ordered {
			if err := targetCtx.Err(); err != nil {
				return report, err
			}
			rec := StepRecord{
				Target:      targetName,
				Scope:       target.Scope,
				Module:      c.Module,
				Contributor: c.Name,
				DryRun:      r.opts.DryRun,
			}
			if !r.opts.DryRun {
				runFn := func(runCtx context.Context) error {
					if r.opts.UOW != nil {
						runCtx = runnerUOWVar.With(runCtx, r.opts.UOW)
					}
					return c.Seed(Context{
						ctx:      runCtx,
						target:   target,
						clock:    r.opts.Clock,
						dialect:  r.opts.Dialect,
						services: r.opts.Services,
					})
				}
				var err error
				if r.opts.UOW != nil {
					err = r.opts.UOW.Within(targetCtx, uow.Options{Mode: uow.ReadWrite}, runFn)
				} else {
					err = runFn(targetCtx)
				}
				if err != nil {
					return report, fmt.Errorf("seed %s (%s) for target %q: %w", c.Name, c.Module, targetName, err)
				}
			}
			report.Steps = append(report.Steps, rec)
		}
	}
	return report, nil
}

// EntityStore is a strongly-typed, dialect-neutral repository port implemented
// by domain modules for Entity-First seeding.
type EntityStore[T any, K comparable] interface {
	ExistsByKey(ctx context.Context, key K) (bool, error)
	Create(ctx context.Context, entity T) error
}

// EnsureResult reports how many entities were created vs skipped idempotently.
type EnsureResult struct {
	Created  int
	Skipped  int
	Restored int
}

// EnsureOption customizes EnsureEntities behavior.
type EnsureOption[T any, K comparable] func(*ensureConfig[T, K])

type ensureConfig[T any, K comparable] struct {
	restoreFn func(ctx context.Context, key K, entity T) (bool, error)
}

// WithRestoreSoftDeleted enables restoring a matching soft-deleted entity
// instead of skipping it when T implements domain.SoftDeleteEntity.
// restoreFn should restore the soft-deleted row if present and return true.
func WithRestoreSoftDeleted[T any, K comparable](restoreFn func(ctx context.Context, key K, entity T) (bool, error)) EnsureOption[T, K] {
	return func(c *ensureConfig[T, K]) {
		c.restoreFn = restoreFn
	}
}

var (
	softDeleteType = reflect.TypeFor[domain.SoftDeleteEntity]()
	runnerUOWVar   = ambient.New[uow.UnitOfWorkManager]()
)

type conflictSafeStore[T any] interface {
	CreateIfNotExists(ctx context.Context, entity T) (created bool, err error)
}

func isSoftDeleteType[T any]() bool {
	t := reflect.TypeFor[T]()
	if t == nil {
		return false
	}
	if t.Implements(softDeleteType) {
		return true
	}
	return t.Kind() != reflect.Ptr && reflect.PointerTo(t).Implements(softDeleteType)
}

func validateEntity[T any](entity T) error {
	val := any(entity)
	if val == nil {
		return fmt.Errorf("%w: nil entity", ErrInvalidEntity)
	}
	rv := reflect.ValueOf(entity)
	if rv.Kind() == reflect.Ptr && rv.IsNil() {
		return fmt.Errorf("%w: nil entity pointer", ErrInvalidEntity)
	}
	var ptrVal any
	if rv.Kind() != reflect.Ptr {
		ptr := reflect.New(rv.Type())
		ptr.Elem().Set(rv)
		ptrVal = ptr.Interface()
	}
	if ve, ok := val.(domain.VersionedEntity); ok {
		if err := domain.ValidateExpectedVersion(ve.CurrentVersion()); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidEntity, err)
		}
	} else if ptrVal != nil {
		if ve, ok := ptrVal.(domain.VersionedEntity); ok {
			if err := domain.ValidateExpectedVersion(ve.CurrentVersion()); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidEntity, err)
			}
		}
	}
	if validatable, ok := val.(domain.Validatable); ok {
		if err := validatable.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidEntity, err)
		}
	} else if ptrVal != nil {
		if validatable, ok := ptrVal.(domain.Validatable); ok {
			if err := validatable.Validate(); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidEntity, err)
			}
		}
	}
	return nil
}

// EnsureEntities idempotently seeds strongly-typed domain entities T through
// store without any dialect-specific SQL.
//
// Guarantees:
//   - Validates every entity (domain.VersionedEntity Version >= 1 and
//     domain.Validatable) before touching storage.
//   - When T implements domain.SoftDeleteEntity, checks existence with
//     datafilter.Disable[domain.SoftDeleteEntity] so intentionally soft-deleted
//     records are treated as already seeded (preventing unique constraint
//     collisions or resurrecting admin-deleted rows), unless
//     WithRestoreSoftDeleted is explicitly provided.
//   - Treats concurrent database.IsUniqueViolation errors across PostgreSQL,
//     MySQL, and SQLite as idempotent skips.
func EnsureEntities[T any, K comparable](
	ctx context.Context,
	store EntityStore[T, K],
	entities []T,
	keyOf func(T) K,
	opts ...EnsureOption[T, K],
) (EnsureResult, error) {
	if store == nil {
		return EnsureResult{}, fmt.Errorf("%w: nil EntityStore", ErrInvalidEntity)
	}
	if keyOf == nil {
		return EnsureResult{}, fmt.Errorf("%w: nil keyOf selector", ErrInvalidEntity)
	}
	cfg := ensureConfig[T, K]{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	softDeletable := isSoftDeleteType[T]()
	var res EnsureResult

	for _, entity := range entities {
		if err := validateEntity(entity); err != nil {
			return res, err
		}
		key := keyOf(entity)

		var exists bool
		var err error
		if softDeletable {
			// Check existence including soft-deleted rows so re-seeding never
			// collides with unique constraints or silently resurrects deleted data.
			err = datafilter.Disable[domain.SoftDeleteEntity](ctx, func(allCtx context.Context) error {
				var checkErr error
				exists, checkErr = store.ExistsByKey(allCtx, key)
				return checkErr
			})
		} else {
			exists, err = store.ExistsByKey(ctx, key)
		}
		if err != nil {
			return res, fmt.Errorf("seed check existence for key %v: %w", key, err)
		}
		if exists {
			if softDeletable && cfg.restoreFn != nil {
				var restored bool
				rErr := datafilter.Disable[domain.SoftDeleteEntity](ctx, func(allCtx context.Context) error {
					var fnErr error
					restored, fnErr = cfg.restoreFn(allCtx, key, entity)
					return fnErr
				})
				if rErr != nil {
					return res, fmt.Errorf("seed restore soft-deleted key %v: %w", key, rErr)
				}
				if restored {
					res.Restored++
					continue
				}
			}
			res.Skipped++
			continue
		}

		if safeStore, ok := store.(conflictSafeStore[T]); ok {
			created, err := safeStore.CreateIfNotExists(ctx, entity)
			if err != nil {
				return res, fmt.Errorf("seed create entity key %v: %w", key, err)
			}
			if created {
				res.Created++
			} else {
				res.Skipped++
			}
			continue
		}

		if mgr, ok := runnerUOWVar.Current(ctx); ok && mgr != nil {
			var createErr error
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(createCtx context.Context) error {
				createErr = store.Create(createCtx, entity)
				return createErr
			})
			if err != nil {
				if database.IsUniqueViolation(createErr) || database.IsUniqueViolation(err) {
					res.Skipped++
					continue
				}
				return res, fmt.Errorf("seed create entity key %v: %w", key, err)
			}
			res.Created++
			continue
		}

		if err := store.Create(ctx, entity); err != nil {
			if database.IsUniqueViolation(err) {
				if activeUOW, inUOW := uow.Current(ctx); inUOW {
					if saveErr := activeUOW.SaveChanges(ctx); errors.Is(saveErr, uow.ErrRollbackOnly) {
						return res, fmt.Errorf("seed create entity key %v poisoned active UOW on unique violation: %w", key, err)
					}
				}
				res.Skipped++
				continue
			}
			return res, fmt.Errorf("seed create entity key %v: %w", key, err)
		}
		res.Created++
	}
	return res, nil
}
