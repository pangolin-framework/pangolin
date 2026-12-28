package cel

import (
	"fmt"
	"regexp"
	"time"
)

// Program is a compiled, statically type-checked, cost-budgeted CEL expression.
type Program struct {
	Source     string
	OutputType Type
	Cost       int
	Limits     CostLimits
	root       expr
}

// Compile parses, statically type-checks, compiles literal regexes, and
// enforces static worst-case cost limits on source.
func Compile(source string, opts CompileOptions) (*Program, error) {
	limits := opts.Limits.normalized()
	env := opts.Env
	if env == nil {
		if opts.AllowDyn {
			env = NewDynamicEnv()
		} else {
			env = NewTypeEnv()
		}
	}
	ast, err := parse(source, limits)
	if err != nil {
		return nil, err
	}
	c := &checker{env: env, limits: limits, allowDyn: opts.AllowDyn || env.allowDyn}
	outType, err := c.check(ast)
	if err != nil {
		return nil, err
	}
	if opts.OutputType != nil && !opts.OutputType.Compatible(outType) {
		l, col, ec := ast.span()
		return nil, diagErr("TYPE_MISMATCH", fmt.Sprintf("expression returns %s, expected %s", outType, *opts.OutputType), "", l, col, ec)
	}
	cost := estimateCost(ast, limits)
	if cost > limits.MaxCost {
		return nil, fmt.Errorf("%w: static cost %d exceeds budget %d", ErrCostExceeded, cost, limits.MaxCost)
	}
	return &Program{
		Source:     source,
		OutputType: outType,
		Cost:       cost,
		Limits:     limits,
		root:       ast,
	}, nil
}

type checker struct {
	env      *TypeEnv
	limits   CostLimits
	allowDyn bool
}

func (c *checker) check(e expr) (Type, error) {
	l, col, ec := e.span()
	switch n := e.(type) {
	case *litExpr:
		return n.typ(), nil
	case *identExpr:
		if t, ok := c.env.Lookup(n.name); ok {
			n.setType(t)
			return t, nil
		}
		if c.allowDyn {
			n.setType(TypeDyn)
			return TypeDyn, nil
		}
		return Type{}, diagErr("UNKNOWN_IDENT", fmt.Sprintf("unknown identifier %q", n.name), "", l, col, ec)
	case *selectExpr:
		tt, err := c.check(n.target)
		if err != nil {
			return Type{}, err
		}
		if tt.Kind == KindObject && tt.Fields != nil {
			ft, ok := tt.Fields[n.field]
			if !ok {
				return Type{}, diagErr("UNKNOWN_FIELD", fmt.Sprintf("unknown field %q on object", n.field), "", l, col, ec)
			}
			n.setType(ft)
			return ft, nil
		}
		if tt.Kind == KindMap && tt.Val != nil {
			t := *tt.Val
			t.Nullable = true
			n.setType(t)
			return t, nil
		}
		if tt.Kind == KindDyn || c.allowDyn {
			n.setType(TypeDyn)
			return TypeDyn, nil
		}
		return Type{}, diagErr("INVALID_SELECT", fmt.Sprintf("cannot select field %q on type %s", n.field, tt), "", l, col, ec)
	case *hasExpr:
		tt, err := c.check(n.target)
		if err != nil {
			return Type{}, err
		}
		if tt.Kind != KindObject && tt.Kind != KindMap && tt.Kind != KindDyn {
			return Type{}, diagErr("INVALID_HAS", fmt.Sprintf("has() target must be object or map, got %s", tt), "", l, col, ec)
		}
		n.setType(TypeBool)
		return TypeBool, nil
	case *indexExpr:
		tt, err := c.check(n.target)
		if err != nil {
			return Type{}, err
		}
		it, err := c.check(n.index)
		if err != nil {
			return Type{}, err
		}
		switch tt.Kind {
		case KindList:
			if it.Kind != KindInt && it.Kind != KindUint && it.Kind != KindDyn {
				return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("list index must be int/uint, got %s", it), "", l, col, ec)
			}
			elem := TypeDyn
			if tt.Elem != nil {
				elem = *tt.Elem
			}
			n.setType(elem)
			return elem, nil
		case KindMap:
			val := TypeDyn
			if tt.Val != nil {
				val = *tt.Val
			}
			n.setType(val)
			return val, nil
		case KindObject:
			if it.Kind != KindString && it.Kind != KindDyn {
				return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("object index must be string, got %s", it), "", l, col, ec)
			}
			n.setType(TypeDyn)
			return TypeDyn, nil
		case KindDyn:
			n.setType(TypeDyn)
			return TypeDyn, nil
		default:
			return Type{}, diagErr("INVALID_INDEX", fmt.Sprintf("cannot index type %s", tt), "", l, col, ec)
		}
	case *listExpr:
		var elem Type
		for i, el := range n.elems {
			et, err := c.check(el)
			if err != nil {
				return Type{}, err
			}
			if i == 0 {
				elem = et
			} else if !elem.Compatible(et) {
				elem = TypeDyn
			}
		}
		if len(n.elems) == 0 {
			elem = TypeDyn
		}
		t := ListType(elem)
		n.setType(t)
		return t, nil
	case *mapExpr:
		kt, vt := TypeDyn, TypeDyn
		for i, ent := range n.entries {
			ek, err := c.check(ent.key)
			if err != nil {
				return Type{}, err
			}
			ev, err := c.check(ent.val)
			if err != nil {
				return Type{}, err
			}
			if i == 0 {
				kt, vt = ek, ev
			} else {
				if !kt.Compatible(ek) {
					kt = TypeDyn
				}
				if !vt.Compatible(ev) {
					vt = TypeDyn
				}
			}
		}
		t := MapType(kt, vt)
		n.setType(t)
		return t, nil
	case *unaryExpr:
		ot, err := c.check(n.operand)
		if err != nil {
			return Type{}, err
		}
		if n.op == tokNot {
			if ot.Kind != KindBool && ot.Kind != KindDyn {
				return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("'!' requires bool, got %s", ot), "", l, col, ec)
			}
			n.setType(TypeBool)
			return TypeBool, nil
		}
		if !ot.IsNumeric() && ot.Kind != KindDyn {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("unary '-' requires numeric type, got %s", ot), "", l, col, ec)
		}
		if ot.Kind == KindUint {
			return Type{}, diagErr("TYPE_MISMATCH", "unary '-' not allowed on uint", "", l, col, ec)
		}
		n.setType(ot)
		return ot, nil
	case *binaryExpr:
		lt, err := c.check(n.left)
		if err != nil {
			return Type{}, err
		}
		rt, err := c.check(n.right)
		if err != nil {
			return Type{}, err
		}
		t, err := c.checkBinary(n.op, lt, rt, l, col, ec)
		if err != nil {
			return Type{}, err
		}
		n.setType(t)
		return t, nil
	case *ternaryExpr:
		ct, err := c.check(n.cond)
		if err != nil {
			return Type{}, err
		}
		if ct.Kind != KindBool && ct.Kind != KindDyn {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("ternary condition must be bool, got %s", ct), "", l, col, ec)
		}
		yt, err := c.check(n.yes)
		if err != nil {
			return Type{}, err
		}
		nt, err := c.check(n.no)
		if err != nil {
			return Type{}, err
		}
		if yt.Compatible(nt) {
			res := yt
			if nt.Nullable || nt.Kind == KindNull {
				res.Nullable = true
			}
			if yt.Kind == KindNull {
				res = nt
				res.Nullable = true
			}
			n.setType(res)
			return res, nil
		}
		if c.allowDyn {
			n.setType(TypeDyn)
			return TypeDyn, nil
		}
		return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("ternary branches incompatible: %s vs %s", yt, nt), "", l, col, ec)
	case *callExpr:
		t, err := c.checkCall(n)
		if err != nil {
			return Type{}, err
		}
		n.setType(t)
		return t, nil
	case *compExpr:
		tt, err := c.check(n.target)
		if err != nil {
			return Type{}, err
		}
		if tt.Kind != KindList && tt.Kind != KindMap && tt.Kind != KindDyn {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("macro %s requires list or map, got %s", n.macro, tt), "", l, col, ec)
		}
		varType := TypeDyn
		if tt.Kind == KindList && tt.Elem != nil {
			varType = *tt.Elem
		} else if tt.Kind == KindMap && tt.Key != nil {
			varType = *tt.Key
		}
		subEnv := c.env.Clone()
		subEnv.Declare(n.varNam, varType)
		subC := &checker{env: subEnv, limits: c.limits, allowDyn: c.allowDyn}
		bt, err := subC.check(n.body)
		if err != nil {
			return Type{}, err
		}
		switch n.macro {
		case "all", "exists", "exists_one", "filter":
			if bt.Kind != KindBool && bt.Kind != KindDyn {
				return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("macro %s body must return bool, got %s", n.macro, bt), "", l, col, ec)
			}
			if n.macro == "filter" {
				out := ListType(varType)
				n.setType(out)
				return out, nil
			}
			n.setType(TypeBool)
			return TypeBool, nil
		case "map":
			out := ListType(bt)
			n.setType(out)
			return out, nil
		}
	}
	return Type{}, diagErr("INTERNAL", "unsupported AST node", "", l, col, ec)
}

func (c *checker) checkBinary(op tokenKind, lt, rt Type, l, col, ec int) (Type, error) {
	switch op {
	case tokAnd, tokOr:
		if (lt.Kind != KindBool && lt.Kind != KindDyn) || (rt.Kind != KindBool && rt.Kind != KindDyn) {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("logical operator requires bool operands, got %s and %s", lt, rt), "", l, col, ec)
		}
		return TypeBool, nil
	case tokEq, tokNeq:
		return TypeBool, nil
	case tokLt, tokLte, tokGt, tokGte:
		if lt.Kind == KindDyn || rt.Kind == KindDyn {
			return TypeBool, nil
		}
		if (lt.IsNumeric() && rt.IsNumeric()) ||
			(lt.Kind == KindString && rt.Kind == KindString) ||
			(lt.Kind == KindTimestamp && rt.Kind == KindTimestamp) ||
			(lt.Kind == KindDuration && rt.Kind == KindDuration) ||
			(lt.Kind == KindBytes && rt.Kind == KindBytes) ||
			(lt.Kind == KindBool && rt.Kind == KindBool) {
			return TypeBool, nil
		}
		return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("cannot order %s and %s", lt, rt), "", l, col, ec)
	case tokIn:
		if rt.Kind != KindList && rt.Kind != KindMap && rt.Kind != KindObject && rt.Kind != KindDyn {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("'in' requires list/map right operand, got %s", rt), "", l, col, ec)
		}
		return TypeBool, nil
	case tokPlus:
		if lt.Kind == KindDyn || rt.Kind == KindDyn {
			return TypeDyn, nil
		}
		if lt.Kind == KindString && rt.Kind == KindString {
			return TypeString, nil
		}
		if lt.Kind == KindBytes && rt.Kind == KindBytes {
			return TypeBytes, nil
		}
		if lt.Kind == KindList && rt.Kind == KindList {
			return ListType(TypeDyn), nil
		}
		if (lt.Kind == KindTimestamp && rt.Kind == KindDuration) || (lt.Kind == KindDuration && rt.Kind == KindTimestamp) {
			return TypeTimestamp, nil
		}
		if lt.Kind == KindDuration && rt.Kind == KindDuration {
			return TypeDuration, nil
		}
		if lt.IsNumeric() && rt.IsNumeric() {
			return promoteNumeric(lt, rt), nil
		}
		return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("invalid '+' operands %s and %s", lt, rt), "", l, col, ec)
	case tokMinus:
		if lt.Kind == KindDyn || rt.Kind == KindDyn {
			return TypeDyn, nil
		}
		if lt.Kind == KindTimestamp && rt.Kind == KindTimestamp {
			return TypeDuration, nil
		}
		if lt.Kind == KindTimestamp && rt.Kind == KindDuration {
			return TypeTimestamp, nil
		}
		if lt.Kind == KindDuration && rt.Kind == KindDuration {
			return TypeDuration, nil
		}
		if lt.IsNumeric() && rt.IsNumeric() {
			return promoteNumeric(lt, rt), nil
		}
		return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("invalid '-' operands %s and %s", lt, rt), "", l, col, ec)
	case tokStar, tokSlash, tokPercent:
		if lt.Kind == KindDyn || rt.Kind == KindDyn {
			return TypeDyn, nil
		}
		if !lt.IsNumeric() || !rt.IsNumeric() {
			return Type{}, diagErr("TYPE_MISMATCH", fmt.Sprintf("arithmetic requires numeric operands, got %s and %s", lt, rt), "", l, col, ec)
		}
		if op == tokPercent && (lt.Kind == KindDouble || rt.Kind == KindDouble) {
			return Type{}, diagErr("TYPE_MISMATCH", "'%' is only valid for integers", "", l, col, ec)
		}
		return promoteNumeric(lt, rt), nil
	}
	return Type{}, diagErr("INTERNAL", "unknown binary operator", "", l, col, ec)
}

func promoteNumeric(a, b Type) Type {
	if a.Kind == KindDouble || b.Kind == KindDouble {
		return TypeDouble
	}
	if a.Kind == KindUint && b.Kind == KindUint {
		return TypeUint
	}
	return TypeInt
}

func (c *checker) checkCall(n *callExpr) (Type, error) {
	l, col, ec := n.span()
	var recvT Type
	if n.receiver != nil {
		var err error
		recvT, err = c.check(n.receiver)
		if err != nil {
			return Type{}, err
		}
	}
	argTs := make([]Type, len(n.args))
	for i, a := range n.args {
		t, err := c.check(a)
		if err != nil {
			return Type{}, err
		}
		argTs[i] = t
	}
	if n.receiver != nil {
		switch n.name {
		case "contains", "startsWith", "endsWith":
			if len(argTs) != 1 || (recvT.Kind != KindString && recvT.Kind != KindDyn) || (argTs[0].Kind != KindString && argTs[0].Kind != KindDyn) {
				return Type{}, diagErr("CALL_SIGNATURE", n.name+" requires string.method(string)", "", l, col, ec)
			}
			return TypeBool, nil
		case "matches":
			if len(argTs) != 1 || (recvT.Kind != KindString && recvT.Kind != KindDyn) || (argTs[0].Kind != KindString && argTs[0].Kind != KindDyn) {
				return Type{}, diagErr("CALL_SIGNATURE", "matches requires string.matches(string)", "", l, col, ec)
			}
			if lit, ok := n.args[0].(*litExpr); ok {
				pat, _ := lit.val.(string)
				re, err := regexp.Compile(pat)
				if err != nil {
					return Type{}, diagErr("INVALID_REGEX", fmt.Sprintf("invalid regex %q: %v", pat, err), "", l, col, ec)
				}
				n.compiled = re
			}
			return TypeBool, nil
		case "size":
			if len(argTs) != 0 || (recvT.Kind != KindString && recvT.Kind != KindBytes && recvT.Kind != KindList && recvT.Kind != KindMap && recvT.Kind != KindDyn) {
				return Type{}, diagErr("CALL_SIGNATURE", "size() takes no args on string/bytes/list/map", "", l, col, ec)
			}
			return TypeInt, nil
		case "lower", "upper", "trim":
			if len(argTs) != 0 || (recvT.Kind != KindString && recvT.Kind != KindDyn) {
				return Type{}, diagErr("CALL_SIGNATURE", n.name+"() takes no args on string", "", l, col, ec)
			}
			return TypeString, nil
		default:
			return Type{}, diagErr("UNKNOWN_METHOD", fmt.Sprintf("unknown method %q", n.name), "", l, col, ec)
		}
	}
	switch n.name {
	case "size":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "size(x) takes 1 argument", "", l, col, ec)
		}
		return TypeInt, nil
	case "int":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "int(x) takes 1 argument", "", l, col, ec)
		}
		return TypeInt, nil
	case "uint":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "uint(x) takes 1 argument", "", l, col, ec)
		}
		return TypeUint, nil
	case "double":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "double(x) takes 1 argument", "", l, col, ec)
		}
		return TypeDouble, nil
	case "string":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "string(x) takes 1 argument", "", l, col, ec)
		}
		return TypeString, nil
	case "bool":
		if len(argTs) != 1 {
			return Type{}, diagErr("CALL_SIGNATURE", "bool(x) takes 1 argument", "", l, col, ec)
		}
		return TypeBool, nil
	case "timestamp":
		if len(argTs) != 1 || (argTs[0].Kind != KindString && argTs[0].Kind != KindTimestamp && argTs[0].Kind != KindDyn) {
			return Type{}, diagErr("CALL_SIGNATURE", "timestamp(s) takes 1 RFC3339 string argument", "", l, col, ec)
		}
		if lit, ok := n.args[0].(*litExpr); ok {
			s, _ := lit.val.(string)
			if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
				return Type{}, diagErr("INVALID_TIMESTAMP", fmt.Sprintf("invalid RFC3339 timestamp %q", s), "", l, col, ec)
			}
		}
		return TypeTimestamp, nil
	case "duration":
		if len(argTs) != 1 || (argTs[0].Kind != KindString && argTs[0].Kind != KindDuration && argTs[0].Kind != KindDyn) {
			return Type{}, diagErr("CALL_SIGNATURE", "duration(s) takes 1 Go duration string argument", "", l, col, ec)
		}
		if lit, ok := n.args[0].(*litExpr); ok {
			s, _ := lit.val.(string)
			if _, err := time.ParseDuration(s); err != nil {
				return Type{}, diagErr("INVALID_DURATION", fmt.Sprintf("invalid duration %q", s), "", l, col, ec)
			}
		}
		return TypeDuration, nil
	case "matches":
		if len(argTs) != 2 || (argTs[0].Kind != KindString && argTs[0].Kind != KindDyn) || (argTs[1].Kind != KindString && argTs[1].Kind != KindDyn) {
			return Type{}, diagErr("CALL_SIGNATURE", "matches(target, pattern) takes 2 string arguments", "", l, col, ec)
		}
		if lit, ok := n.args[1].(*litExpr); ok {
			pat, _ := lit.val.(string)
			re, err := regexp.Compile(pat)
			if err != nil {
				return Type{}, diagErr("INVALID_REGEX", fmt.Sprintf("invalid regex %q: %v", pat, err), "", l, col, ec)
			}
			n.compiled = re
		}
		return TypeBool, nil
	default:
		return Type{}, diagErr("UNKNOWN_FUNC", fmt.Sprintf("unknown function %q", n.name), "", l, col, ec)
	}
}

func estimateCost(e expr, limits CostLimits) int {
	switch n := e.(type) {
	case *litExpr, *identExpr:
		return 1
	case *selectExpr:
		return 1 + estimateCost(n.target, limits)
	case *hasExpr:
		return 2 + estimateCost(n.target, limits)
	case *indexExpr:
		return 2 + estimateCost(n.target, limits) + estimateCost(n.index, limits)
	case *unaryExpr:
		return 1 + estimateCost(n.operand, limits)
	case *binaryExpr:
		return 1 + estimateCost(n.left, limits) + estimateCost(n.right, limits)
	case *ternaryExpr:
		return 1 + estimateCost(n.cond, limits) + max(estimateCost(n.yes, limits), estimateCost(n.no, limits))
	case *listExpr:
		cost := 1
		for _, el := range n.elems {
			cost += estimateCost(el, limits)
		}
		return cost
	case *mapExpr:
		cost := 1
		for _, ent := range n.entries {
			cost += estimateCost(ent.key, limits) + estimateCost(ent.val, limits)
		}
		return cost
	case *callExpr:
		cost := 2
		if n.name == "matches" {
			cost = 25
		} else if n.name == "contains" || n.name == "startsWith" || n.name == "endsWith" {
			cost = 5
		}
		if n.receiver != nil {
			cost += estimateCost(n.receiver, limits)
		}
		for _, a := range n.args {
			cost += estimateCost(a, limits)
		}
		return cost
	case *compExpr:
		mult := limits.MaxListSize
		if mult > 25 {
			mult = 25
		}
		bodyCost := estimateCost(n.body, limits)
		if bodyCost > limits.MaxCost {
			return limits.MaxCost + 1
		}
		return 2 + estimateCost(n.target, limits) + mult*bodyCost
	default:
		return 1
	}
}
