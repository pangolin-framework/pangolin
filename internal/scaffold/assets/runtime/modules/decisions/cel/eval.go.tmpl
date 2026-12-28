package cel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ErrEval      = errors.New("CEL_EVAL_ERROR")
	ErrOverflow  = errors.New("CEL_ARITHMETIC_OVERFLOW")
	ErrDivByZero = errors.New("CEL_DIVIDE_BY_ZERO")
	ErrBudget    = errors.New("CEL_EVAL_BUDGET_EXCEEDED")
)

type evaluator struct {
	ctx    context.Context
	steps  int
	maxSt  int
	limits CostLimits
}

// Eval evaluates p against vars with context cancellation and step-budget guards.
func (p *Program) Eval(ctx context.Context, vars map[string]any) (any, error) {
	if p == nil || p.root == nil {
		return nil, ErrInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ev := &evaluator{ctx: ctx, maxSt: p.Limits.MaxEvalSteps, limits: p.Limits}
	return ev.eval(p.root, vars)
}

func (ev *evaluator) step() error {
	ev.steps++
	if ev.steps > ev.maxSt {
		return ErrBudget
	}
	if ev.steps&63 == 0 {
		if err := ev.ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (ev *evaluator) eval(e expr, env map[string]any) (any, error) {
	if err := ev.step(); err != nil {
		return nil, err
	}
	switch n := e.(type) {
	case *litExpr:
		return n.val, nil
	case *identExpr:
		v, ok := env[n.name]
		if !ok {
			return nil, fmt.Errorf("%w: missing variable %q", ErrEval, n.name)
		}
		return normalizeValue(v), nil
	case *selectExpr:
		target, err := ev.eval(n.target, env)
		if err != nil {
			return nil, err
		}
		m, ok := target.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: cannot select %q on %T", ErrEval, n.field, target)
		}
		v, exists := m[n.field]
		if !exists {
			return nil, nil
		}
		return normalizeValue(v), nil
	case *hasExpr:
		target, err := ev.eval(n.target, env)
		if err != nil {
			return nil, err
		}
		m, ok := target.(map[string]any)
		if !ok {
			return false, nil
		}
		v, exists := m[n.field]
		return exists && v != nil, nil
	case *indexExpr:
		target, err := ev.eval(n.target, env)
		if err != nil {
			return nil, err
		}
		idx, err := ev.eval(n.index, env)
		if err != nil {
			return nil, err
		}
		switch tv := target.(type) {
		case []any:
			i, ok := asInt(idx)
			if !ok || i < 0 || int(i) >= len(tv) {
				return nil, fmt.Errorf("%w: list index out of range", ErrEval)
			}
			return normalizeValue(tv[i]), nil
		case map[string]any:
			ks, ok := idx.(string)
			if !ok {
				return nil, fmt.Errorf("%w: map key must be string", ErrEval)
			}
			v, exists := tv[ks]
			if !exists {
				return nil, fmt.Errorf("%w: map key %q not found", ErrEval, ks)
			}
			return normalizeValue(v), nil
		default:
			return nil, fmt.Errorf("%w: cannot index %T", ErrEval, target)
		}
	case *listExpr:
		out := make([]any, len(n.elems))
		for i, el := range n.elems {
			v, err := ev.eval(el, env)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case *mapExpr:
		out := make(map[string]any, len(n.entries))
		for _, ent := range n.entries {
			k, err := ev.eval(ent.key, env)
			if err != nil {
				return nil, err
			}
			v, err := ev.eval(ent.val, env)
			if err != nil {
				return nil, err
			}
			ks, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("%w: map key must be string, got %T", ErrEval, k)
			}
			out[ks] = v
		}
		return out, nil
	case *unaryExpr:
		v, err := ev.eval(n.operand, env)
		if err != nil {
			return nil, err
		}
		if n.op == tokNot {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: '!' expects bool, got %T", ErrEval, v)
			}
			return !b, nil
		}
		switch tv := v.(type) {
		case int64:
			if tv == math.MinInt64 {
				return nil, ErrOverflow
			}
			return -tv, nil
		case float64:
			return -tv, nil
		default:
			return nil, fmt.Errorf("%w: unary '-' expects numeric, got %T", ErrEval, v)
		}
	case *binaryExpr:
		return ev.evalBinary(n, env)
	case *ternaryExpr:
		cv, err := ev.eval(n.cond, env)
		if err != nil {
			return nil, err
		}
		b, ok := cv.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: ternary condition expects bool, got %T", ErrEval, cv)
		}
		if b {
			return ev.eval(n.yes, env)
		}
		return ev.eval(n.no, env)
	case *callExpr:
		return ev.evalCall(n, env)
	case *compExpr:
		return ev.evalComp(n, env)
	}
	return nil, fmt.Errorf("%w: unsupported expression node", ErrEval)
}

func (ev *evaluator) evalBinary(n *binaryExpr, env map[string]any) (any, error) {
	if n.op == tokAnd {
		lv, lerr := ev.eval(n.left, env)
		if lerr == nil {
			if lb, ok := lv.(bool); ok && !lb {
				return false, nil
			}
		}
		rv, rerr := ev.eval(n.right, env)
		if rerr == nil {
			if rb, ok := rv.(bool); ok && !rb {
				return false, nil
			}
		}
		if lerr != nil {
			return nil, lerr
		}
		if rerr != nil {
			return nil, rerr
		}
		lb, lok := lv.(bool)
		rb, rok := rv.(bool)
		if !lok || !rok {
			return nil, fmt.Errorf("%w: '&&' requires bool operands", ErrEval)
		}
		return lb && rb, nil
	}
	if n.op == tokOr {
		lv, lerr := ev.eval(n.left, env)
		if lerr == nil {
			if lb, ok := lv.(bool); ok && lb {
				return true, nil
			}
		}
		rv, rerr := ev.eval(n.right, env)
		if rerr == nil {
			if rb, ok := rv.(bool); ok && rb {
				return true, nil
			}
		}
		if lerr != nil {
			return nil, lerr
		}
		if rerr != nil {
			return nil, rerr
		}
		lb, lok := lv.(bool)
		rb, rok := rv.(bool)
		if !lok || !rok {
			return nil, fmt.Errorf("%w: '||' requires bool operands", ErrEval)
		}
		return lb || rb, nil
	}

	lv, err := ev.eval(n.left, env)
	if err != nil {
		return nil, err
	}
	rv, err := ev.eval(n.right, env)
	if err != nil {
		return nil, err
	}
	switch n.op {
	case tokEq:
		return valuesEqual(lv, rv), nil
	case tokNeq:
		return !valuesEqual(lv, rv), nil
	case tokLt, tokLte, tokGt, tokGte:
		if lf, ok := lv.(float64); ok && math.IsNaN(lf) {
			return false, nil
		}
		if rf, ok := rv.(float64); ok && math.IsNaN(rf) {
			return false, nil
		}
		cmp, err := compareValues(lv, rv)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case tokLt:
			return cmp < 0, nil
		case tokLte:
			return cmp <= 0, nil
		case tokGt:
			return cmp > 0, nil
		default:
			return cmp >= 0, nil
		}
	case tokIn:
		switch col := rv.(type) {
		case []any:
			for _, item := range col {
				if valuesEqual(lv, item) {
					return true, nil
				}
			}
			return false, nil
		case map[string]any:
			ks, ok := lv.(string)
			if !ok {
				return false, nil
			}
			_, exists := col[ks]
			return exists, nil
		default:
			return nil, fmt.Errorf("%w: 'in' requires list or map", ErrEval)
		}
	case tokPlus:
		return evalPlus(lv, rv, ev.limits)
	case tokMinus:
		return evalMinus(lv, rv)
	case tokStar:
		return evalMul(lv, rv)
	case tokSlash:
		return evalDiv(lv, rv)
	case tokPercent:
		return evalMod(lv, rv)
	}
	return nil, fmt.Errorf("%w: unsupported binary op", ErrEval)
}

func evalPlus(lv, rv any, limits CostLimits) (any, error) {
	if ls, ok := lv.(string); ok {
		rs, ok2 := rv.(string)
		if !ok2 {
			return nil, fmt.Errorf("%w: cannot add string and %T", ErrEval, rv)
		}
		if len(ls)+len(rs) > limits.MaxStringBytes {
			return nil, ErrBudget
		}
		return ls + rs, nil
	}
	if lb, ok := lv.([]byte); ok {
		rb, ok2 := rv.([]byte)
		if !ok2 {
			return nil, fmt.Errorf("%w: cannot add bytes and %T", ErrEval, rv)
		}
		if len(lb)+len(rb) > limits.MaxStringBytes {
			return nil, ErrBudget
		}
		out := make([]byte, len(lb)+len(rb))
		copy(out, lb)
		copy(out[len(lb):], rb)
		return out, nil
	}
	if ll, ok := lv.([]any); ok {
		rl, ok2 := rv.([]any)
		if !ok2 {
			return nil, fmt.Errorf("%w: cannot concat list and %T", ErrEval, rv)
		}
		if len(ll)+len(rl) > limits.MaxListSize {
			return nil, ErrBudget
		}
		out := make([]any, 0, len(ll)+len(rl))
		out = append(out, ll...)
		out = append(out, rl...)
		return out, nil
	}
	if lt, ok := lv.(time.Time); ok {
		if rd, ok2 := rv.(time.Duration); ok2 {
			return lt.Add(rd), nil
		}
	}
	if ld, ok := lv.(time.Duration); ok {
		if rt, ok2 := rv.(time.Time); ok2 {
			return rt.Add(ld), nil
		}
		if rd, ok2 := rv.(time.Duration); ok2 {
			return ld + rd, nil
		}
	}
	if li, lok := lv.(int64); lok {
		if ri, rok := rv.(int64); rok {
			if (ri > 0 && li > math.MaxInt64-ri) || (ri < 0 && li < math.MinInt64-ri) {
				return nil, ErrOverflow
			}
			return li + ri, nil
		}
	}
	if lu, lok := lv.(uint64); lok {
		if ru, rok := rv.(uint64); rok {
			if ru > math.MaxUint64-lu {
				return nil, ErrOverflow
			}
			return lu + ru, nil
		}
	}
	lf, lok := asFloat(lv)
	rf, rok := asFloat(rv)
	if lok && rok {
		return lf + rf, nil
	}
	return nil, fmt.Errorf("%w: invalid '+' operands %T and %T", ErrEval, lv, rv)
}

func evalMinus(lv, rv any) (any, error) {
	if lt, ok := lv.(time.Time); ok {
		if rt, ok2 := rv.(time.Time); ok2 {
			return lt.Sub(rt), nil
		}
		if rd, ok2 := rv.(time.Duration); ok2 {
			return lt.Add(-rd), nil
		}
	}
	if ld, ok := lv.(time.Duration); ok {
		if rd, ok2 := rv.(time.Duration); ok2 {
			return ld - rd, nil
		}
	}
	if li, lok := lv.(int64); lok {
		if ri, rok := rv.(int64); rok {
			if (ri > 0 && li < math.MinInt64+ri) || (ri < 0 && li > math.MaxInt64+ri) {
				return nil, ErrOverflow
			}
			return li - ri, nil
		}
	}
	if lu, lok := lv.(uint64); lok {
		if ru, rok := rv.(uint64); rok {
			if ru > lu {
				return nil, ErrOverflow
			}
			return lu - ru, nil
		}
	}
	lf, lok := asFloat(lv)
	rf, rok := asFloat(rv)
	if lok && rok {
		return lf - rf, nil
	}
	return nil, fmt.Errorf("%w: invalid '-' operands %T and %T", ErrEval, lv, rv)
}

func evalMul(lv, rv any) (any, error) {
	if li, lok := lv.(int64); lok {
		if ri, rok := rv.(int64); rok {
			if li == 0 || ri == 0 {
				return int64(0), nil
			}
			res := li * ri
			if res/li != ri {
				return nil, ErrOverflow
			}
			return res, nil
		}
	}
	if lu, lok := lv.(uint64); lok {
		if ru, rok := rv.(uint64); rok {
			if lu == 0 || ru == 0 {
				return uint64(0), nil
			}
			res := lu * ru
			if res/lu != ru {
				return nil, ErrOverflow
			}
			return res, nil
		}
	}
	lf, lok := asFloat(lv)
	rf, rok := asFloat(rv)
	if lok && rok {
		return lf * rf, nil
	}
	return nil, fmt.Errorf("%w: invalid '*' operands %T and %T", ErrEval, lv, rv)
}

func evalDiv(lv, rv any) (any, error) {
	if li, lok := lv.(int64); lok {
		if ri, rok := rv.(int64); rok {
			if ri == 0 {
				return nil, ErrDivByZero
			}
			if li == math.MinInt64 && ri == -1 {
				return nil, ErrOverflow
			}
			return li / ri, nil
		}
	}
	if lu, lok := lv.(uint64); lok {
		if ru, rok := rv.(uint64); rok {
			if ru == 0 {
				return nil, ErrDivByZero
			}
			return lu / ru, nil
		}
	}
	lf, lok := asFloat(lv)
	rf, rok := asFloat(rv)
	if lok && rok {
		if rf == 0 {
			return nil, ErrDivByZero
		}
		return lf / rf, nil
	}
	return nil, fmt.Errorf("%w: invalid '/' operands %T and %T", ErrEval, lv, rv)
}

func evalMod(lv, rv any) (any, error) {
	if li, lok := lv.(int64); lok {
		if ri, rok := rv.(int64); rok {
			if ri == 0 {
				return nil, ErrDivByZero
			}
			return li % ri, nil
		}
	}
	if lu, lok := lv.(uint64); lok {
		if ru, rok := rv.(uint64); rok {
			if ru == 0 {
				return nil, ErrDivByZero
			}
			return lu % ru, nil
		}
	}
	return nil, fmt.Errorf("%w: invalid '%%' operands %T and %T", ErrEval, lv, rv)
}

func (ev *evaluator) evalCall(n *callExpr, env map[string]any) (any, error) {
	var recv any
	var err error
	if n.receiver != nil {
		recv, err = ev.eval(n.receiver, env)
		if err != nil {
			return nil, err
		}
	}
	args := make([]any, len(n.args))
	for i, a := range n.args {
		args[i], err = ev.eval(a, env)
		if err != nil {
			return nil, err
		}
	}
	if n.receiver != nil {
		switch n.name {
		case "contains":
			rs, ok := recv.(string)
			sub, ok2 := args[0].(string)
			if !ok || !ok2 {
				return nil, fmt.Errorf("%w: contains expects strings", ErrEval)
			}
			return strings.Contains(rs, sub), nil
		case "startsWith":
			rs, ok := recv.(string)
			sub, ok2 := args[0].(string)
			if !ok || !ok2 {
				return nil, fmt.Errorf("%w: startsWith expects strings", ErrEval)
			}
			return strings.HasPrefix(rs, sub), nil
		case "endsWith":
			rs, ok := recv.(string)
			sub, ok2 := args[0].(string)
			if !ok || !ok2 {
				return nil, fmt.Errorf("%w: endsWith expects strings", ErrEval)
			}
			return strings.HasSuffix(rs, sub), nil
		case "matches":
			rs, ok := recv.(string)
			pat, ok2 := args[0].(string)
			if !ok || !ok2 {
				return nil, fmt.Errorf("%w: matches expects strings", ErrEval)
			}
			return matchRE(n.compiled, rs, pat, ev.limits.MaxStringBytes)
		case "size":
			return evalSize(recv)
		case "lower":
			s, ok := recv.(string)
			if !ok {
				return nil, fmt.Errorf("%w: lower expects string", ErrEval)
			}
			return strings.ToLower(s), nil
		case "upper":
			s, ok := recv.(string)
			if !ok {
				return nil, fmt.Errorf("%w: upper expects string", ErrEval)
			}
			return strings.ToUpper(s), nil
		case "trim":
			s, ok := recv.(string)
			if !ok {
				return nil, fmt.Errorf("%w: trim expects string", ErrEval)
			}
			return strings.TrimSpace(s), nil
		}
	}
	switch n.name {
	case "size":
		return evalSize(args[0])
	case "int":
		return toInt(args[0])
	case "uint":
		return toUint(args[0])
	case "double":
		f, ok := asFloat(args[0])
		if ok {
			return f, nil
		}
		if s, sok := args[0].(string); sok {
			return strconv.ParseFloat(s, 64)
		}
		return nil, fmt.Errorf("%w: cannot convert %T to double", ErrEval, args[0])
	case "string":
		switch tv := args[0].(type) {
		case string:
			return tv, nil
		case time.Time:
			return tv.UTC().Format(time.RFC3339Nano), nil
		case time.Duration:
			return tv.String(), nil
		default:
			return fmt.Sprint(tv), nil
		}
	case "bool":
		switch tv := args[0].(type) {
		case bool:
			return tv, nil
		case string:
			return strconv.ParseBool(tv)
		default:
			return nil, fmt.Errorf("%w: cannot convert %T to bool", ErrEval, args[0])
		}
	case "timestamp":
		if ts, ok := args[0].(time.Time); ok {
			return ts, nil
		}
		s, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("%w: timestamp expects string", ErrEval)
		}
		return time.Parse(time.RFC3339Nano, s)
	case "duration":
		if d, ok := args[0].(time.Duration); ok {
			return d, nil
		}
		s, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("%w: duration expects string", ErrEval)
		}
		return time.ParseDuration(s)
	case "matches":
		rs, ok := args[0].(string)
		pat, ok2 := args[1].(string)
		if !ok || !ok2 {
			return nil, fmt.Errorf("%w: matches expects strings", ErrEval)
		}
		return matchRE(n.compiled, rs, pat, ev.limits.MaxStringBytes)
	}
	return nil, fmt.Errorf("%w: unknown call %q", ErrEval, n.name)
}

func matchRE(pre *regexp.Regexp, target, pat string, maxBytes int) (bool, error) {
	if len(pat) > maxBytes || len(target) > maxBytes*4 {
		return false, ErrBudget
	}
	if pre != nil {
		return pre.MatchString(target), nil
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return false, fmt.Errorf("%w: invalid regex: %v", ErrEval, err)
	}
	return re.MatchString(target), nil
}

func evalSize(v any) (int64, error) {
	switch tv := v.(type) {
	case string:
		return int64(len([]rune(tv))), nil
	case []byte:
		return int64(len(tv)), nil
	case []any:
		return int64(len(tv)), nil
	case map[string]any:
		return int64(len(tv)), nil
	default:
		return 0, fmt.Errorf("%w: size unsupported for %T", ErrEval, v)
	}
}

func (ev *evaluator) evalComp(n *compExpr, env map[string]any) (any, error) {
	col, err := ev.eval(n.target, env)
	if err != nil {
		return nil, err
	}
	var items []any
	switch tv := col.(type) {
	case []any:
		items = tv
	case map[string]any:
		keys := slices.Sorted(maps.Keys(tv))
		items = make([]any, 0, len(keys))
		for _, k := range keys {
			items = append(items, k)
		}
	default:
		return nil, fmt.Errorf("%w: macro %s requires list or map", ErrEval, n.macro)
	}
	if len(items) > ev.limits.MaxListSize {
		return nil, ErrBudget
	}
	sub := make(map[string]any, len(env)+1)
	for k, v := range env {
		sub[k] = v
	}
	switch n.macro {
	case "all":
		for _, item := range items {
			sub[n.varNam] = item
			v, err := ev.eval(n.body, sub)
			if err != nil {
				return nil, err
			}
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: all() body must return bool", ErrEval)
			}
			if !b {
				return false, nil
			}
		}
		return true, nil
	case "exists":
		for _, item := range items {
			sub[n.varNam] = item
			v, err := ev.eval(n.body, sub)
			if err != nil {
				return nil, err
			}
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: exists() body must return bool", ErrEval)
			}
			if b {
				return true, nil
			}
		}
		return false, nil
	case "exists_one":
		count := 0
		for _, item := range items {
			sub[n.varNam] = item
			v, err := ev.eval(n.body, sub)
			if err != nil {
				return nil, err
			}
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: exists_one() body must return bool", ErrEval)
			}
			if b {
				count++
				if count > 1 {
					return false, nil
				}
			}
		}
		return count == 1, nil
	case "filter":
		out := make([]any, 0)
		for _, item := range items {
			sub[n.varNam] = item
			v, err := ev.eval(n.body, sub)
			if err != nil {
				return nil, err
			}
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: filter() body must return bool", ErrEval)
			}
			if b {
				out = append(out, item)
			}
		}
		return out, nil
	case "map":
		out := make([]any, 0, len(items))
		for _, item := range items {
			sub[n.varNam] = item
			v, err := ev.eval(n.body, sub)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: unknown macro %q", ErrEval, n.macro)
}

func normalizeValue(v any) any {
	switch tv := v.(type) {
	case int:
		return int64(tv)
	case int8:
		return int64(tv)
	case int16:
		return int64(tv)
	case int32:
		return int64(tv)
	case uint:
		return uint64(tv)
	case uint8:
		return uint64(tv)
	case uint16:
		return uint64(tv)
	case uint32:
		return uint64(tv)
	case float32:
		return float64(tv)
	default:
		return v
	}
}

func asInt(v any) (int64, bool) {
	switch tv := normalizeValue(v).(type) {
	case int64:
		return tv, true
	case uint64:
		if tv <= math.MaxInt64 {
			return int64(tv), true
		}
	}
	return 0, false
}

func toInt(v any) (int64, error) {
	switch tv := normalizeValue(v).(type) {
	case int64:
		return tv, nil
	case uint64:
		if tv > math.MaxInt64 {
			return 0, ErrOverflow
		}
		return int64(tv), nil
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) || tv < float64(math.MinInt64) || tv >= float64(math.MaxInt64) {
			return 0, ErrOverflow
		}
		return int64(tv), nil
	case string:
		return strconv.ParseInt(tv, 10, 64)
	case time.Time:
		return tv.Unix(), nil
	default:
		return 0, fmt.Errorf("%w: cannot convert %T to int", ErrEval, v)
	}
}

func toUint(v any) (uint64, error) {
	switch tv := normalizeValue(v).(type) {
	case uint64:
		return tv, nil
	case int64:
		if tv < 0 {
			return 0, ErrOverflow
		}
		return uint64(tv), nil
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) || tv < 0 || tv >= float64(math.MaxUint64) {
			return 0, ErrOverflow
		}
		return uint64(tv), nil
	case string:
		return strconv.ParseUint(tv, 10, 64)
	default:
		return 0, fmt.Errorf("%w: cannot convert %T to uint", ErrEval, v)
	}
}

func asFloat(v any) (float64, bool) {
	switch tv := normalizeValue(v).(type) {
	case float64:
		return tv, true
	case int64:
		return float64(tv), true
	case uint64:
		return float64(tv), true
	default:
		return 0, false
	}
}

func valuesEqual(a, b any) bool {
	a = normalizeValue(a)
	b = normalizeValue(b)
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if af, aok := asFloat(a); aok {
		if bf, bok := asFloat(b); bok {
			if ai, aInt := a.(int64); aInt {
				if bi, bInt := b.(int64); bInt {
					return ai == bi
				}
			}
			if au, aU := a.(uint64); aU {
				if bu, bU := b.(uint64); bU {
					return au == bu
				}
			}
			return af == bf
		}
	}
	switch av := a.(type) {
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case []byte:
		bv, ok := b.([]byte)
		return ok && bytes.Equal(av, bv)
	case time.Time:
		bv, ok := b.(time.Time)
		return ok && av.Equal(bv)
	case time.Duration:
		bv, ok := b.(time.Duration)
		return ok && av == bv
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !valuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, val := range av {
			other, exists := bv[k]
			if !exists || !valuesEqual(val, other) {
				return false
			}
		}
		return true
	}
	return false
}

func compareValues(a, b any) (int, error) {
	a = normalizeValue(a)
	b = normalizeValue(b)
	if a == nil || b == nil {
		return 0, fmt.Errorf("%w: cannot order null", ErrEval)
	}
	if ai, aok := a.(int64); aok {
		if bi, bok := b.(int64); bok {
			switch {
			case ai < bi:
				return -1, nil
			case ai > bi:
				return 1, nil
			default:
				return 0, nil
			}
		}
	}
	if au, aok := a.(uint64); aok {
		if bu, bok := b.(uint64); bok {
			switch {
			case au < bu:
				return -1, nil
			case au > bu:
				return 1, nil
			default:
				return 0, nil
			}
		}
	}
	if af, aok := asFloat(a); aok {
		if bf, bok := asFloat(b); bok {
			if math.IsNaN(af) || math.IsNaN(bf) {
				return 0, fmt.Errorf("%w: cannot order NaN", ErrEval)
			}
			switch {
			case af < bf:
				return -1, nil
			case af > bf:
				return 1, nil
			default:
				return 0, nil
			}
		}
	}
	if as, aok := a.(string); aok {
		if bs, bok := b.(string); bok {
			return strings.Compare(as, bs), nil
		}
	}
	if ab, aok := a.([]byte); aok {
		if bb, bok := b.([]byte); bok {
			return bytes.Compare(ab, bb), nil
		}
	}
	if at, aok := a.(time.Time); aok {
		if bt, bok := b.(time.Time); bok {
			return at.Compare(bt), nil
		}
	}
	if ad, aok := a.(time.Duration); aok {
		if bd, bok := b.(time.Duration); bok {
			switch {
			case ad < bd:
				return -1, nil
			case ad > bd:
				return 1, nil
			default:
				return 0, nil
			}
		}
	}
	if ab, aok := a.(bool); aok {
		if bb, bok := b.(bool); bok {
			if ab == bb {
				return 0, nil
			}
			if !ab && bb {
				return -1, nil
			}
			return 1, nil
		}
	}
	return 0, fmt.Errorf("%w: incomparable types %T and %T", ErrEval, a, b)
}
