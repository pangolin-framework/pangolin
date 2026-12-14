package bob

import (
	"context"
	"fmt"
	"io"
	"reflect"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/bob/clause"
	"github.com/stephenafamo/bob/expr"
)

// groupedConditions renders one or more WHERE expressions joined by AND inside
// explicit parentheses so caller OR predicates can never weaken tenant, scope,
// soft-delete, or business-filter isolation through SQL operator precedence.
type groupedConditions []any

func (g groupedConditions) WriteSQL(ctx context.Context, w io.StringWriter, d bob.Dialect, start int) ([]any, error) {
	return bob.ExpressSlice(ctx, w, d, start, g, "(", " AND ", ")")
}

var clauseWhereType = reflect.TypeFor[clause.Where]()

func extractWhere(q any) (*clause.Where, bool) {
	if q == nil {
		return nil, false
	}
	if w, ok := q.(*clause.Where); ok {
		return w, w != nil
	}
	rv := reflect.ValueOf(q)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return nil, false
	}
	return findWhereInStruct(rv.Elem())
}

func findWhereInStruct(rv reflect.Value) (*clause.Where, bool) {
	if rv.Kind() != reflect.Struct {
		return nil, false
	}
	rt := rv.Type()
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Field(i)
		sf := rt.Field(i)
		if sf.Type == clauseWhereType && f.CanAddr() && f.Addr().CanInterface() {
			return f.Addr().Interface().(*clause.Where), true
		}
		if sf.Anonymous {
			ft := sf.Type
			if ft.Kind() == reflect.Ptr && !f.IsNil() {
				if f.CanInterface() {
					if w, ok := f.Interface().(*clause.Where); ok {
						return w, true
					}
				}
				if w, ok := findWhereInStruct(f.Elem()); ok {
					return w, true
				}
			} else if ft.Kind() == reflect.Struct {
				if w, ok := findWhereInStruct(f); ok {
					return w, true
				}
			}
		}
	}
	return nil, false
}

func appendIsolatedWhere(q Whereable, preds ...any) {
	if len(preds) == 0 {
		return
	}
	if w, ok := extractWhere(q); ok && len(w.Conditions) > 0 {
		for i, cond := range w.Conditions {
			if _, alreadyGrouped := cond.(groupedConditions); !alreadyGrouped {
				w.Conditions[i] = groupedConditions{cond}
			}
		}
	}
	q.AppendWhere(groupedConditions(preds))
}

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

// RowLockGuardMod guards a bob SELECT carrying a row lock (for example
// sm.ForUpdate() / sm.ForShare()). It fails closed unless the active Unit of
// Work is ReadWrite and marks the returned context with write query intent, so
// Executor.QueryContext routes through database.Executor.QueryWrite. SQLite
// renders no lock clause, so this guard is what keeps a ReadOnly UOW from
// silently reading without the intended writer serialization. When the mod is
// applied by bob at build time the ReadWrite check still runs; pass the
// returned context to bob.One/All/Cursor to also carry the write intent.
func RowLockGuardMod[Q any]() bob.ContextualModFunc[Q] {
	return func(ctx context.Context, _ Q) (context.Context, error) {
		if err := uow.Check(ctx, true); err != nil {
			return ctx, err
		}
		return WithWriteQueryIntent(ctx), nil
	}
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
			appendIsolatedWhere(q,
				expr.OP("=", quote("tenant_id"), expr.Arg(owner.TenantID)),
				expr.OP("=", quote("scope_kind"), expr.Arg(owner.ScopeKind)),
				expr.OP("=", quote("scope_id"), expr.Arg(owner.ScopeID)),
			)
		case database.OwnerModeTenantOnly:
			appendIsolatedWhere(q, expr.OP("=", quote("tenant_id"), expr.Arg(owner.TenantID)))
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
		appendIsolatedWhere(q, expr.Join{Exprs: []bob.Expression{col, expr.Raw("IS NULL")}, Sep: " "})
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
		pred := predicate()
		if pred == nil {
			return ctx, nil
		}
		appendIsolatedWhere(q, pred)
		return ctx, nil
	}
}

// Ensure *clause.Where satisfies Whereable at compile time.
var _ Whereable = (*clause.Where)(nil)
