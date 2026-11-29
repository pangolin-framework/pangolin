// Package seed executes modular, idempotent data seeding in Module DAG
// topological order. In multi-tenant deployments, each tenant target receives a
// freshly bound, trusted security/scope.ScopeRef via a controlled ScopeBinder
// (and an optional independent ReadWrite UOW), preventing cross-tenant leakage.
package seed

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/module"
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

// Contributor registers one idempotent seed unit owned by Module.
type Contributor struct {
	Name   string
	Module string
	Order  int
	Seed   func(ctx context.Context, target Target) error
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
					return c.Seed(runCtx, target)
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
