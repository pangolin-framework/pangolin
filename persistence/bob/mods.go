package bob

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/bob/clause"
	"github.com/stephenafamo/bob/expr"
)

// Whereable is any bob query type that accepts WHERE clauses (SELECT, UPDATE,
// DELETE across psql/mysql/sqlite dialects).
type Whereable interface {
	AppendWhere(e ...any)
}

// WriteGuardHook enforces that the active Unit of Work is ReadWrite before
// sending any write statement (and marks the context with write query intent
// for RETURNING queries), closing the SQLite read-only write-intent gap.
// Attach this to bob table Insert/Update/Delete hooks.
func WriteGuardHook[T any](ctx context.Context, _ bob.Executor, _ T) (context.Context, error) {
	if err := uow.Check(ctx, true); err != nil {
		return ctx, err
	}
	return WithWriteQueryIntent(ctx), nil
}

// ContextualOwnerMod returns a bob.ContextualModFunc that automatically binds
// the trusted Owner from database.CurrentOwner(ctx) into every query's WHERE
// clause. Missing or untrusted scope bindings fail closed with scope.ErrDenied.
func ContextualOwnerMod[Q Whereable](alias string, mode database.OwnerMode) bob.ContextualModFunc[Q] {
	return func(ctx context.Context, q Q) (context.Context, error) {
		owner, err := database.CurrentOwner(ctx)
		if err != nil {
			return ctx, err
		}
		quote := func(col string) bob.Expression {
			if alias != "" {
				return expr.Quote(alias, col)
			}
			return expr.Quote(col)
		}
		switch mode {
		case database.OwnerModeScopeAware:
			q.AppendWhere(
				expr.OP("=", quote("tenant_id"), expr.Arg(owner.TenantID)),
				expr.OP("=", quote("scope_kind"), expr.Arg(owner.ScopeKind)),
				expr.OP("=", quote("scope_id"), expr.Arg(owner.ScopeID)),
			)
		case database.OwnerModeTenantOnly:
			q.AppendWhere(expr.OP("=", quote("tenant_id"), expr.Arg(owner.TenantID)))
		default:
			return ctx, fmt.Errorf("%w: unknown OwnerMode %d", database.ErrInvalidQuerySpec, mode)
		}
		return ctx, nil
	}
}

// ContextualSoftDeleteMod returns a bob.ContextualModFunc that appends
// "<alias>.<deletedAtCol> IS NULL" whenever
// datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) is true. Attach this to
// bob query/table ContextualMods to prevent DataFilter escape.
func ContextualSoftDeleteMod[Q Whereable](alias, deletedAtCol string) bob.ContextualModFunc[Q] {
	if deletedAtCol == "" {
		deletedAtCol = "deleted_at"
	}
	return func(ctx context.Context, q Q) (context.Context, error) {
		if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
			return ctx, nil
		}
		var col bob.Expression
		if alias != "" {
			col = expr.Quote(alias, deletedAtCol)
		} else {
			col = expr.Quote(deletedAtCol)
		}
		q.AppendWhere(expr.Join{Exprs: []bob.Expression{col, expr.Raw("IS NULL")}, Sep: " "})
		return ctx, nil
	}
}

// ContextualFilterMod attaches any custom typed datafilter F to a bob query.
// When datafilter.IsEnabled[F](ctx) is true, predicate() is appended to WHERE.
func ContextualFilterMod[F any, Q Whereable](predicate func() bob.Expression) bob.ContextualModFunc[Q] {
	return func(ctx context.Context, q Q) (context.Context, error) {
		if !datafilter.IsEnabled[F](ctx) || predicate == nil {
			return ctx, nil
		}
		q.AppendWhere(predicate())
		return ctx, nil
	}
}

// Ensure *clause.Where satisfies Whereable at compile time.
var _ Whereable = (*clause.Where)(nil)
