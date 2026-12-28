package cel

import (
	"fmt"
	"math"
	"strings"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

// ColumnSpec maps one allowlisted CEL field to a physical SQL column and its
// nullability flag so SQL 3-valued NULL logic matches in-memory CEL semantics.
type ColumnSpec struct {
	Column   string
	Nullable bool
	Type     Type
}

// ColumnMap strictly allowlists fields permitted in SQL predicate transpilation.
type ColumnMap map[string]ColumnSpec

// SQLPredicate is a validated, dialect-neutral predicate compiled from a pure
// boolean CEL Program. Apply attaches it directly to database.WhereBuilder.
type SQLPredicate struct {
	SQLTranspilable bool
	applyFn         func(*database.WhereBuilder)
}

// Apply attaches the compiled parameterized predicate to wb.
func (sp *SQLPredicate) Apply(wb *database.WhereBuilder) {
	if sp == nil || !sp.SQLTranspilable || sp.applyFn == nil || wb == nil {
		return
	}
	sp.applyFn(wb)
}

// ToSQL renders the predicate clause and positional arguments for dialect d.
func (sp *SQLPredicate) ToSQL(d database.Dialect) (string, []any, error) {
	if sp == nil || !sp.SQLTranspilable {
		return "", nil, ErrNotSQLTranspilable
	}
	wb := database.NewWhereBuilder(d, "")
	sp.Apply(wb)
	return wb.Build()
}

// CompilePredicateSQL compiles a boolean CEL Program into a dialect-neutral
// parameterized SQLPredicate. Non-allowlisted fields, matches(), arithmetic,
// comprehensions, and non-literal string patterns fail closed with
// ErrNotSQLTranspilable (never returning an approximate SQL translation).
func CompilePredicateSQL(prog *Program, cols ColumnMap) (*SQLPredicate, error) {
	if prog == nil || prog.root == nil {
		return &SQLPredicate{SQLTranspilable: false}, ErrNotSQLTranspilable
	}
	if prog.OutputType.Kind != KindBool && prog.OutputType.Kind != KindDyn {
		return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: predicate must return bool, got %s", ErrNotSQLTranspilable, prog.OutputType)
	}
	if len(cols) == 0 {
		return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: empty column allowlist", ErrNotSQLTranspilable)
	}
	applyFn, err := transpileExpr(prog.root, cols, false)
	if err != nil {
		return &SQLPredicate{SQLTranspilable: false}, err
	}
	return &SQLPredicate{SQLTranspilable: true, applyFn: applyFn}, nil
}

func transpileExpr(e expr, cols ColumnMap, negated bool) (func(*database.WhereBuilder), error) {
	switch n := e.(type) {
	case *litExpr:
		b, ok := n.val.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: expected bool literal", ErrNotSQLTranspilable)
		}
		if negated {
			b = !b
		}
		return func(w *database.WhereBuilder) {
			if b {
				w.AlwaysTrue()
			} else {
				w.AlwaysFalse()
			}
		}, nil
	case *identExpr, *selectExpr:
		col, ok := resolveField(n, cols)
		if !ok {
			return nil, fmt.Errorf("%w: identifier is not an allowlisted column", ErrNotSQLTranspilable)
		}
		if col.Type.Kind != KindBool {
			return nil, fmt.Errorf("%w: bare column %q must have bool type", ErrNotSQLTranspilable, col.Column)
		}
		if negated {
			if col.Nullable {
				return nil, fmt.Errorf("%w: negated bool column %q has incompatible NULL semantics", ErrNotSQLTranspilable, col.Column)
			}
			return func(w *database.WhereBuilder) { w.Eq(col.Column, false) }, nil
		}
		return func(w *database.WhereBuilder) { w.Eq(col.Column, true) }, nil
	case *unaryExpr:
		if n.op != tokNot {
			return nil, fmt.Errorf("%w: unary operator not SQL-transpilable", ErrNotSQLTranspilable)
		}
		return transpileExpr(n.operand, cols, !negated)
	case *binaryExpr:
		if n.op == tokAnd || n.op == tokOr {
			leftFn, err := transpileExpr(n.left, cols, negated)
			if err != nil {
				return nil, err
			}
			rightFn, err := transpileExpr(n.right, cols, negated)
			if err != nil {
				return nil, err
			}
			// Apply De Morgan's law cleanly when negated.
			isAnd := n.op == tokAnd
			if negated {
				isAnd = !isAnd
			}
			if isAnd {
				return func(w *database.WhereBuilder) {
					w.And(func(sub *database.WhereBuilder) {
						leftFn(sub)
						rightFn(sub)
					})
				}, nil
			}
			return func(w *database.WhereBuilder) {
				w.Or(leftFn, rightFn)
			}, nil
		}
		return transpileCompare(n, cols, negated)
	case *callExpr:
		return transpileStringMethod(n, cols, negated)
	default:
		return nil, fmt.Errorf("%w: unsupported AST node %T for SQL transpilation", ErrNotSQLTranspilable, e)
	}
}

func resolveField(e expr, cols ColumnMap) (ColumnSpec, bool) {
	switch n := e.(type) {
	case *identExpr:
		spec, ok := cols[n.name]
		if !ok || strings.TrimSpace(spec.Column) == "" {
			return ColumnSpec{}, false
		}
		return spec, true
	case *selectExpr:
		path, ok := flattenSelect(n)
		if !ok {
			return ColumnSpec{}, false
		}
		spec, ok := cols[path]
		if !ok || strings.TrimSpace(spec.Column) == "" {
			return ColumnSpec{}, false
		}
		return spec, true
	default:
		return ColumnSpec{}, false
	}
}

func flattenSelect(s *selectExpr) (string, bool) {
	switch t := s.target.(type) {
	case *identExpr:
		return t.name + "." + s.field, true
	case *selectExpr:
		p, ok := flattenSelect(t)
		if !ok {
			return "", false
		}
		return p + "." + s.field, true
	default:
		return "", false
	}
}

func transpileCompare(n *binaryExpr, cols ColumnMap, negated bool) (func(*database.WhereBuilder), error) {
	col, ok := resolveField(n.left, cols)
	if !ok {
		return nil, fmt.Errorf("%w: left operand is not an allowlisted column", ErrNotSQLTranspilable)
	}
	op := n.op
	if negated {
		switch op {
		case tokEq:
			op = tokNeq
		case tokNeq:
			op = tokEq
		case tokLt:
			op = tokGte
		case tokLte:
			op = tokGt
		case tokGt:
			op = tokLte
		case tokGte:
			op = tokLt
		case tokIn:
			return transpileIn(col, n.right, true)
		default:
			return nil, fmt.Errorf("%w: operator cannot be negated in SQL", ErrNotSQLTranspilable)
		}
	}
	if op == tokIn {
		return transpileIn(col, n.right, false)
	}
	litVal, ok := extractLiteral(n.right)
	if !ok {
		return nil, fmt.Errorf("%w: right operand must be a literal value", ErrNotSQLTranspilable)
	}
	// Null comparisons.
	if litVal == nil {
		if op == tokEq {
			return func(w *database.WhereBuilder) { w.IsNull(col.Column) }, nil
		}
		if op == tokNeq {
			return func(w *database.WhereBuilder) { w.IsNotNull(col.Column) }, nil
		}
		return nil, fmt.Errorf("%w: ordering comparison with null not allowed", ErrNotSQLTranspilable)
	}
	val := litVal
	switch op {
	case tokEq:
		return func(w *database.WhereBuilder) { w.Eq(col.Column, val) }, nil
	case tokNeq:
		// Pitfall #2: In SQL 3-valued logic, NULL <> 'VIP' evaluates to UNKNOWN
		// (excluded), whereas CEL evaluates null != 'VIP' as true.
		if col.Nullable {
			return func(w *database.WhereBuilder) {
				w.Or(
					func(b *database.WhereBuilder) { b.IsNull(col.Column) },
					func(b *database.WhereBuilder) { b.Neq(col.Column, val) },
				)
			}, nil
		}
		return func(w *database.WhereBuilder) { w.Neq(col.Column, val) }, nil
	case tokLt:
		return func(w *database.WhereBuilder) { w.Lt(col.Column, val) }, nil
	case tokLte:
		return func(w *database.WhereBuilder) { w.Lte(col.Column, val) }, nil
	case tokGt:
		return func(w *database.WhereBuilder) { w.Gt(col.Column, val) }, nil
	case tokGte:
		return func(w *database.WhereBuilder) { w.Gte(col.Column, val) }, nil
	default:
		return nil, fmt.Errorf("%w: unsupported SQL comparison operator", ErrNotSQLTranspilable)
	}
}

func transpileIn(col ColumnSpec, right expr, negated bool) (func(*database.WhereBuilder), error) {
	list, ok := right.(*listExpr)
	if !ok {
		return nil, fmt.Errorf("%w: 'in' requires literal list for SQL transpilation", ErrNotSQLTranspilable)
	}
	var vals []any
	hasNull := false
	for _, el := range list.elems {
		litVal, ok := extractLiteral(el)
		if !ok {
			return nil, fmt.Errorf("%w: 'in' list elements must be literals", ErrNotSQLTranspilable)
		}
		if litVal == nil {
			hasNull = true
			continue
		}
		vals = append(vals, litVal)
	}
	if !negated {
		if !hasNull {
			return func(w *database.WhereBuilder) { w.In(col.Column, vals...) }, nil
		}
		if len(vals) == 0 {
			return func(w *database.WhereBuilder) { w.IsNull(col.Column) }, nil
		}
		return func(w *database.WhereBuilder) {
			w.Or(
				func(b *database.WhereBuilder) { b.IsNull(col.Column) },
				func(b *database.WhereBuilder) { b.In(col.Column, vals...) },
			)
		}, nil
	}
	// Negated IN: match CEL 2-valued semantics for nullable columns.
	if len(vals) == 0 {
		if hasNull {
			return func(w *database.WhereBuilder) { w.IsNotNull(col.Column) }, nil
		}
		return func(w *database.WhereBuilder) { w.AlwaysTrue() }, nil
	}
	return func(w *database.WhereBuilder) {
		if col.Nullable && !hasNull {
			w.Or(
				func(b *database.WhereBuilder) { b.IsNull(col.Column) },
				func(b *database.WhereBuilder) { b.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) }) },
			)
			return
		}
		if hasNull {
			w.And(func(b *database.WhereBuilder) {
				b.IsNotNull(col.Column)
				b.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) })
			})
			return
		}
		w.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) })
	}, nil
}

func transpileStringMethod(n *callExpr, cols ColumnMap, negated bool) (func(*database.WhereBuilder), error) {
	if n.receiver == nil || len(n.args) != 1 {
		return nil, fmt.Errorf("%w: function %q is not SQL-transpilable", ErrNotSQLTranspilable, n.name)
	}
	col, ok := resolveField(n.receiver, cols)
	if !ok {
		return nil, fmt.Errorf("%w: method receiver is not an allowlisted column", ErrNotSQLTranspilable)
	}
	lit, ok := n.args[0].(*litExpr)
	if !ok {
		return nil, fmt.Errorf("%w: %s argument must be a string literal", ErrNotSQLTranspilable, n.name)
	}
	s, ok := lit.val.(string)
	if !ok {
		return nil, fmt.Errorf("%w: %s argument must be string", ErrNotSQLTranspilable, n.name)
	}
	switch n.name {
	case "contains", "startsWith", "endsWith":
	default:
		return nil, fmt.Errorf("%w: method %q is not SQL-transpilable", ErrNotSQLTranspilable, n.name)
	}
	if negated && col.Nullable {
		return nil, fmt.Errorf("%w: negated %s on nullable column %q has incompatible NULL semantics", ErrNotSQLTranspilable, n.name, col.Column)
	}
	apply := func(w *database.WhereBuilder) { w.MatchLiteral(col.Column, n.name, s) }
	if negated {
		return func(w *database.WhereBuilder) { w.Not(apply) }, nil
	}
	return apply, nil
}

// CompileTablePredicateSQL compiles a single-output boolean DMN decision table
// (HitUnique, HitAny, or HitFirst with <= 16 rules) into a dialect-neutral
// parameterized SQLPredicate matching in-memory CompiledTable.Eval semantics,
// including SQL 3-valued NULL handling.
func CompileTablePredicateSQL(ct *CompiledTable, cols ColumnMap) (*SQLPredicate, error) {
	if ct == nil || len(cols) == 0 {
		return &SQLPredicate{SQLTranspilable: false}, ErrNotSQLTranspilable
	}
	if len(ct.Spec.Outputs) != 1 {
		return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: decision table must have exactly 1 output column", ErrNotSQLTranspilable)
	}
	switch ct.Spec.HitPolicy {
	case HitUnique, HitAny, HitFirst:
	default:
		return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: hit policy %q is not SQL-transpilable", ErrNotSQLTranspilable, ct.Spec.HitPolicy)
	}
	if ct.Spec.HitPolicy == HitFirst && len(ct.Rules) > 16 {
		return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: HitFirst SQL transpilation limited to 16 rules", ErrNotSQLTranspilable)
	}
	colSpecs := make([]ColumnSpec, len(ct.Spec.Inputs))
	for i, name := range ct.Spec.Inputs {
		spec, ok := cols[name]
		if !ok || strings.TrimSpace(spec.Column) == "" {
			return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: input column %q not in allowlist", ErrNotSQLTranspilable, name)
		}
		colSpecs[i] = spec
	}
	rulePos := make([]func(*database.WhereBuilder), len(ct.Rules))
	ruleNeg := make([]func(*database.WhereBuilder), len(ct.Rules))
	ruleVal := make([]bool, len(ct.Rules))
	for ri, r := range ct.Rules {
		b, ok := r.outputs[0].(bool)
		if !ok {
			return &SQLPredicate{SQLTranspilable: false}, fmt.Errorf("%w: rule %d output must be bool", ErrNotSQLTranspilable, ri)
		}
		ruleVal[ri] = b
		pos, err := transpileTableRule(r.tests, colSpecs, false)
		if err != nil {
			return &SQLPredicate{SQLTranspilable: false}, err
		}
		rulePos[ri] = pos
		if ct.Spec.HitPolicy == HitFirst {
			neg, err := transpileTableRule(r.tests, colSpecs, true)
			if err != nil {
				return &SQLPredicate{SQLTranspilable: false}, err
			}
			ruleNeg[ri] = neg
		}
	}
	var branches []func(*database.WhereBuilder)
	for ri, outTrue := range ruleVal {
		if !outTrue {
			continue
		}
		if ct.Spec.HitPolicy != HitFirst || ri == 0 {
			branches = append(branches, rulePos[ri])
			continue
		}
		idx := ri
		branches = append(branches, func(w *database.WhereBuilder) {
			w.And(func(sub *database.WhereBuilder) {
				rulePos[idx](sub)
				for prev := 0; prev < idx; prev++ {
					ruleNeg[prev](sub)
				}
			})
		})
	}
	if len(branches) == 0 {
		return &SQLPredicate{
			SQLTranspilable: true,
			applyFn:         func(w *database.WhereBuilder) { w.AlwaysFalse() },
		}, nil
	}
	if len(branches) == 1 {
		return &SQLPredicate{SQLTranspilable: true, applyFn: branches[0]}, nil
	}
	return &SQLPredicate{
		SQLTranspilable: true,
		applyFn:         func(w *database.WhereBuilder) { w.Or(branches...) },
	}, nil
}

func transpileTableRule(tests []unaryTest, cols []ColumnSpec, negated bool) (func(*database.WhereBuilder), error) {
	parts := make([]func(*database.WhereBuilder), 0, len(tests))
	for i, ut := range tests {
		fn, err := transpileUnaryTest(ut, cols[i], negated)
		if err != nil {
			return nil, err
		}
		parts = append(parts, fn)
	}
	if len(parts) == 0 {
		return func(w *database.WhereBuilder) {
			if negated {
				w.AlwaysFalse()
			} else {
				w.AlwaysTrue()
			}
		}, nil
	}
	if negated {
		// De Morgan: NOT(a AND b) == (NOT a OR NOT b)
		return func(w *database.WhereBuilder) { w.Or(parts...) }, nil
	}
	return func(w *database.WhereBuilder) {
		w.And(func(sub *database.WhereBuilder) {
			for _, p := range parts {
				p(sub)
			}
		})
	}, nil
}

func transpileUnaryTest(ut unaryTest, col ColumnSpec, negated bool) (func(*database.WhereBuilder), error) {
	switch ut.kind {
	case utAny:
		return func(w *database.WhereBuilder) {
			if negated {
				w.AlwaysFalse()
			} else {
				w.AlwaysTrue()
			}
		}, nil
	case utNot:
		if ut.inner == nil {
			return nil, ErrNotSQLTranspilable
		}
		return transpileUnaryTest(*ut.inner, col, !negated)
	case utValues:
		var vals []any
		hasNull := false
		for _, v := range ut.values {
			if v == nil {
				hasNull = true
				continue
			}
			vals = append(vals, v)
		}
		if !negated {
			if len(vals) == 0 && hasNull {
				return func(w *database.WhereBuilder) { w.IsNull(col.Column) }, nil
			}
			if len(vals) == 0 {
				return func(w *database.WhereBuilder) { w.AlwaysFalse() }, nil
			}
			if hasNull {
				return func(w *database.WhereBuilder) {
					w.Or(
						func(b *database.WhereBuilder) { b.IsNull(col.Column) },
						func(b *database.WhereBuilder) { b.In(col.Column, vals...) },
					)
				}, nil
			}
			return func(w *database.WhereBuilder) { w.In(col.Column, vals...) }, nil
		}
		if len(vals) == 0 {
			if hasNull {
				return func(w *database.WhereBuilder) { w.IsNotNull(col.Column) }, nil
			}
			return func(w *database.WhereBuilder) { w.AlwaysTrue() }, nil
		}
		return func(w *database.WhereBuilder) {
			if hasNull {
				w.And(func(b *database.WhereBuilder) {
					b.IsNotNull(col.Column)
					b.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) })
				})
				return
			}
			if col.Nullable {
				w.Or(
					func(b *database.WhereBuilder) { b.IsNull(col.Column) },
					func(b *database.WhereBuilder) { b.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) }) },
				)
				return
			}
			w.Not(func(nb *database.WhereBuilder) { nb.In(col.Column, vals...) })
		}, nil
	case utIntervals:
		if len(ut.intervals) == 0 {
			return func(w *database.WhereBuilder) {
				if negated {
					w.AlwaysTrue()
				} else {
					w.AlwaysFalse()
				}
			}, nil
		}
		branches := make([]func(*database.WhereBuilder), 0, len(ut.intervals))
		for _, iv := range ut.intervals {
			interval := iv
			branches = append(branches, func(w *database.WhereBuilder) {
				applyInterval(w, col.Column, interval)
			})
		}
		if !negated {
			return func(w *database.WhereBuilder) {
				w.And(func(b *database.WhereBuilder) {
					if col.Nullable {
						b.IsNotNull(col.Column)
					}
					if len(branches) == 1 {
						branches[0](b)
					} else {
						b.Or(branches...)
					}
				})
			}, nil
		}
		// Negated numeric interval: NULL fails interval match so NOT(interval) matches NULL.
		return func(w *database.WhereBuilder) {
			if col.Nullable {
				w.Or(
					func(b *database.WhereBuilder) { b.IsNull(col.Column) },
					func(b *database.WhereBuilder) { b.Not(func(nb *database.WhereBuilder) { nb.Or(branches...) }) },
				)
				return
			}
			w.Not(func(nb *database.WhereBuilder) { nb.Or(branches...) })
		}, nil
	default:
		return nil, ErrNotSQLTranspilable
	}
}

func extractLiteral(e expr) (any, bool) {
	switch n := e.(type) {
	case *litExpr:
		return n.val, true
	case *unaryExpr:
		if n.op != tokMinus {
			return nil, false
		}
		lit, ok := n.operand.(*litExpr)
		if !ok {
			return nil, false
		}
		switch v := lit.val.(type) {
		case int64:
			if v == math.MinInt64 {
				return nil, false
			}
			return -v, true
		case float64:
			return -v, true
		default:
			return nil, false
		}
	default:
		return nil, false
	}
}

func applyInterval(w *database.WhereBuilder, col string, iv numInterval) {
	isNegInf := math.IsInf(iv.lo, -1)
	isPosInf := math.IsInf(iv.hi, 1)
	if iv.lo == iv.hi && iv.loClosed && iv.hiClosed && !isNegInf && !isPosInf {
		w.Eq(col, iv.lo)
		return
	}
	w.And(func(b *database.WhereBuilder) {
		if !isNegInf {
			if iv.loClosed {
				b.Gte(col, iv.lo)
			} else {
				b.Gt(col, iv.lo)
			}
		}
		if !isPosInf {
			if iv.hiClosed {
				b.Lte(col, iv.hi)
			} else {
				b.Lt(col, iv.hi)
			}
		}
		if isNegInf && isPosInf {
			b.AlwaysTrue()
		}
	})
}
