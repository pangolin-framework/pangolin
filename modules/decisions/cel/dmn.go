package cel

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// HitPolicy controls how matching DMN decision table rules are aggregated.
type HitPolicy string

const (
	HitUnique    HitPolicy = "unique"
	HitAny       HitPolicy = "any"
	HitFirst     HitPolicy = "first"
	HitRuleOrder HitPolicy = "rule_order"
	HitCollect   HitPolicy = "collect"
)

// CollectOp selects the aggregation operator when HitPolicy is HitCollect.
type CollectOp string

const (
	CollectList  CollectOp = "list"
	CollectSum   CollectOp = "sum"
	CollectMin   CollectOp = "min"
	CollectMax   CollectOp = "max"
	CollectCount CollectOp = "count"
)

// TableRule is one row in a DecisionTableSpec.
type TableRule struct {
	Inputs  []string `json:"inputs"`
	Outputs []any    `json:"outputs"`
	Note    string   `json:"note,omitempty"`
}

// DecisionTableSpec defines a DMN-style decision table with unary tests.
type DecisionTableSpec struct {
	HitPolicy HitPolicy   `json:"hit_policy"`
	CollectOp CollectOp   `json:"collect_op,omitempty"`
	Inputs    []string    `json:"inputs"`
	Outputs   []string    `json:"outputs"`
	Rules     []TableRule `json:"rules"`
}

// Overlap reports two rules whose input cells can simultaneously match.
type Overlap struct {
	RuleA int    `json:"rule_a"`
	RuleB int    `json:"rule_b"`
	Hint  string `json:"hint"`
}

// Gap reports an uncovered value or numeric interval detected statically.
type Gap struct {
	Column string `json:"column"`
	Range  string `json:"range"`
}

// AnalysisReport summarizes static overlap and gap checks on a decision table.
type AnalysisReport struct {
	Overlaps []Overlap `json:"overlaps,omitempty"`
	Gaps     []Gap     `json:"gaps,omitempty"`
}

type numInterval struct {
	lo, hi   float64
	loClosed bool
	hiClosed bool
}

type unaryTestKind int

const (
	utAny unaryTestKind = iota
	utValues
	utIntervals
	utNot
)

type unaryTest struct {
	raw       string
	kind      unaryTestKind
	values    []any
	intervals []numInterval
	inner     *unaryTest
}

type compiledRule struct {
	tests   []unaryTest
	outputs []any
}

// CompiledTable is a validated, analyzed DMN decision table ready to evaluate.
type CompiledTable struct {
	Spec     DecisionTableSpec
	Env      *TypeEnv
	Rules    []compiledRule
	Analysis AnalysisReport
}

// CompileDecisionTable parses every unary test cell, statically type-checks
// against env, runs overlap and gap analysis, and blocks overlaps on HitUnique.
func CompileDecisionTable(spec DecisionTableSpec, env *TypeEnv) (*CompiledTable, error) {
	if env == nil {
		return nil, diagErr("TABLE_ENV", "environment is required for decision table", "", 0, 0, 0)
	}
	switch spec.HitPolicy {
	case HitUnique, HitAny, HitFirst, HitRuleOrder, HitCollect:
	default:
		return nil, diagErr("TABLE_HIT_POLICY", fmt.Sprintf("invalid hit policy %q", spec.HitPolicy), "/hit_policy", 0, 0, 0)
	}
	if spec.HitPolicy == HitCollect {
		switch spec.CollectOp {
		case "", CollectList, CollectSum, CollectMin, CollectMax, CollectCount:
		default:
			return nil, diagErr("TABLE_COLLECT_OP", fmt.Sprintf("invalid collect op %q", spec.CollectOp), "/collect_op", 0, 0, 0)
		}
	}
	if len(spec.Inputs) == 0 || len(spec.Outputs) == 0 {
		return nil, diagErr("TABLE_SHAPE", "decision table requires at least one input and output column", "", 0, 0, 0)
	}
	inTypes := make([]Type, len(spec.Inputs))
	for i, col := range spec.Inputs {
		t, ok := env.Lookup(col)
		if !ok {
			return nil, diagErr("UNKNOWN_FIELD", fmt.Sprintf("input column %q not declared in schema", col), fmt.Sprintf("/inputs/%d", i), 0, 0, 0)
		}
		inTypes[i] = t
	}
	var diags []Diagnostic
	rules := make([]compiledRule, 0, len(spec.Rules))
	for ri, r := range spec.Rules {
		if len(r.Inputs) != len(spec.Inputs) {
			diags = append(diags, Diagnostic{
				Code:        "TABLE_ARITY",
				Message:     fmt.Sprintf("rule %d has %d inputs, expected %d", ri, len(r.Inputs), len(spec.Inputs)),
				JSONPointer: fmt.Sprintf("/rules/%d/inputs", ri),
			})
			continue
		}
		if len(r.Outputs) != len(spec.Outputs) {
			diags = append(diags, Diagnostic{
				Code:        "TABLE_ARITY",
				Message:     fmt.Sprintf("rule %d has %d outputs, expected %d", ri, len(r.Outputs), len(spec.Outputs)),
				JSONPointer: fmt.Sprintf("/rules/%d/outputs", ri),
			})
			continue
		}
		tests := make([]unaryTest, len(r.Inputs))
		for ci, cell := range r.Inputs {
			ut, err := parseUnaryTest(cell, inTypes[ci])
			if err != nil {
				diags = append(diags, Diagnostic{
					Code:        "TABLE_CELL",
					Message:     err.Error(),
					JSONPointer: fmt.Sprintf("/rules/%d/inputs/%d", ri, ci),
				})
				continue
			}
			tests[ci] = ut
		}
		rules = append(rules, compiledRule{tests: tests, outputs: r.Outputs})
	}
	if len(diags) > 0 {
		return nil, &CompileError{Diagnostics: diags}
	}
	ct := &CompiledTable{Spec: spec, Env: env.Clone(), Rules: rules}
	ct.Analysis = AnalyzeTable(ct)
	if spec.HitPolicy == HitUnique && len(ct.Analysis.Overlaps) > 0 {
		ov := ct.Analysis.Overlaps[0]
		return nil, diagErr("TABLE_OVERLAP", fmt.Sprintf("unique hit policy violated: rules %d and %d overlap (%s)", ov.RuleA, ov.RuleB, ov.Hint), fmt.Sprintf("/rules/%d", ov.RuleB), 0, 0, 0)
	}
	return ct, nil
}

func parseUnaryTest(raw string, colType Type) (unaryTest, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "-" || s == "*" {
		return unaryTest{raw: s, kind: utAny}, nil
	}
	if strings.HasPrefix(strings.ToLower(s), "not(") && strings.HasSuffix(s, ")") {
		innerStr := s[4 : len(s)-1]
		inner, err := parseUnaryTest(innerStr, colType)
		if err != nil {
			return unaryTest{}, err
		}
		return unaryTest{raw: s, kind: utNot, inner: &inner}, nil
	}
	parts := splitTopLevelCSV(s)
	if colType.IsNumeric() {
		var intervals []numInterval
		for _, p := range parts {
			iv, err := parseNumericUnary(strings.TrimSpace(p))
			if err != nil {
				return unaryTest{}, err
			}
			intervals = append(intervals, iv)
		}
		return unaryTest{raw: s, kind: utIntervals, intervals: intervals}, nil
	}
	var vals []any
	for _, p := range parts {
		v, err := parseTypedLiteral(strings.TrimSpace(p), colType)
		if err != nil {
			return unaryTest{}, err
		}
		vals = append(vals, v)
	}
	return unaryTest{raw: s, kind: utValues, values: vals}, nil
}

func splitTopLevelCSV(s string) []string {
	var out []string
	start := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

func parseNumericUnary(p string) (numInterval, error) {
	if (strings.HasPrefix(p, "[") || strings.HasPrefix(p, "(")) &&
		(strings.HasSuffix(p, "]") || strings.HasSuffix(p, ")")) &&
		strings.Contains(p, "..") {
		loClosed := p[0] == '['
		hiClosed := p[len(p)-1] == ']'
		body := p[1 : len(p)-1]
		loStr, hiStr, ok := strings.Cut(body, "..")
		if !ok {
			return numInterval{}, fmt.Errorf("invalid interval %q", p)
		}
		lo, err := strconv.ParseFloat(strings.TrimSpace(loStr), 64)
		if err != nil || math.IsNaN(lo) || math.IsInf(lo, 0) {
			return numInterval{}, fmt.Errorf("invalid interval lower bound %q", loStr)
		}
		hi, err := strconv.ParseFloat(strings.TrimSpace(hiStr), 64)
		if err != nil || math.IsNaN(hi) || math.IsInf(hi, 0) {
			return numInterval{}, fmt.Errorf("invalid interval upper bound %q", hiStr)
		}
		if lo > hi || (lo == hi && (!loClosed || !hiClosed)) {
			return numInterval{}, fmt.Errorf("empty interval %q", p)
		}
		return numInterval{lo: lo, hi: hi, loClosed: loClosed, hiClosed: hiClosed}, nil
	}
	for _, op := range []string{"<=", ">=", "==", "!=", "<", ">"} {
		if strings.HasPrefix(p, op) {
			num, err := strconv.ParseFloat(strings.TrimSpace(p[len(op):]), 64)
			if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
				return numInterval{}, fmt.Errorf("invalid numeric bound %q", p)
			}
			switch op {
			case "<=":
				return numInterval{lo: math.Inf(-1), hi: num, hiClosed: true}, nil
			case "<":
				return numInterval{lo: math.Inf(-1), hi: num}, nil
			case ">=":
				return numInterval{lo: num, loClosed: true, hi: math.Inf(1)}, nil
			case ">":
				return numInterval{lo: num, hi: math.Inf(1)}, nil
			case "==":
				return numInterval{lo: num, hi: num, loClosed: true, hiClosed: true}, nil
			default:
				return numInterval{}, fmt.Errorf("use not(%v) instead of !=", num)
			}
		}
	}
	num, err := strconv.ParseFloat(p, 64)
	if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
		return numInterval{}, fmt.Errorf("invalid numeric literal %q", p)
	}
	return numInterval{lo: num, hi: num, loClosed: true, hiClosed: true}, nil
}

func parseTypedLiteral(p string, colType Type) (any, error) {
	if p == "null" {
		if !colType.Nullable && colType.Kind != KindNull && colType.Kind != KindDyn {
			return nil, fmt.Errorf("null not allowed for non-nullable column %s", colType)
		}
		return nil, nil
	}
	switch colType.Kind {
	case KindBool:
		b, err := strconv.ParseBool(p)
		if err != nil {
			return nil, fmt.Errorf("expected bool literal, got %q", p)
		}
		return b, nil
	case KindString, KindDyn:
		if len(p) >= 2 && ((p[0] == '"' && p[len(p)-1] == '"') || (p[0] == '\'' && p[len(p)-1] == '\'')) {
			s := p[1 : len(p)-1]
			if len(colType.Enum) > 0 {
				found := false
				for _, e := range colType.Enum {
					if es, ok := e.(string); ok && es == s {
						found = true
						break
					}
				}
				if !found {
					return nil, fmt.Errorf("string %q is not in column enum", s)
				}
			}
			return s, nil
		}
		return nil, fmt.Errorf("expected quoted string literal, got %q", p)
	default:
		return nil, fmt.Errorf("unsupported decision table column type %s", colType)
	}
}

func (ut unaryTest) match(val any) bool {
	switch ut.kind {
	case utAny:
		return true
	case utNot:
		return !ut.inner.match(val)
	case utIntervals:
		f, ok := asFloat(val)
		if !ok {
			return false
		}
		for _, iv := range ut.intervals {
			if intervalContains(iv, f) {
				return true
			}
		}
		return false
	case utValues:
		for _, want := range ut.values {
			if valuesEqual(val, want) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func intervalContains(iv numInterval, x float64) bool {
	if math.IsNaN(x) {
		return false
	}
	if x < iv.lo || (x == iv.lo && !iv.loClosed) {
		return false
	}
	if x > iv.hi || (x == iv.hi && !iv.hiClosed) {
		return false
	}
	return true
}

// complement returns the gaps in the union, including isolated endpoints.
func complement(cover []numInterval) []numInterval {
	if len(cover) == 0 {
		return []numInterval{{lo: math.Inf(-1), hi: math.Inf(1)}}
	}
	sorted := make([]numInterval, len(cover))
	copy(sorted, cover)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].lo != sorted[j].lo {
			return sorted[i].lo < sorted[j].lo
		}
		if sorted[i].loClosed != sorted[j].loClosed {
			return sorted[i].loClosed
		}
		return sorted[i].hi < sorted[j].hi
	})
	merged := []numInterval{sorted[0]}
	for _, iv := range sorted[1:] {
		last := &merged[len(merged)-1]
		if iv.lo < last.hi || (iv.lo == last.hi && (last.hiClosed || iv.loClosed)) {
			if iv.hi > last.hi || (iv.hi == last.hi && iv.hiClosed) {
				last.hi = iv.hi
				last.hiClosed = iv.hiClosed
			}
			continue
		}
		merged = append(merged, iv)
	}
	var gaps []numInterval
	lo, closed := math.Inf(-1), false
	for _, iv := range merged {
		if lo < iv.lo || (lo == iv.lo && closed && !iv.loClosed) {
			gaps = append(gaps, numInterval{lo: lo, loClosed: closed, hi: iv.lo, hiClosed: !iv.loClosed})
		}
		lo, closed = iv.hi, !iv.hiClosed
	}
	if !math.IsInf(lo, 1) {
		gaps = append(gaps, numInterval{lo: lo, loClosed: closed, hi: math.Inf(1)})
	}
	return gaps
}

func numericIntervals(ut unaryTest) []numInterval {
	switch ut.kind {
	case utAny:
		return complement(nil)
	case utNot:
		return complement(numericIntervals(*ut.inner))
	default:
		return ut.intervals
	}
}

// A real interval can be nonempty while containing no representable integer.
func hasNumber(iv numInterval, t Type) bool {
	lo, hi := iv.lo, iv.hi
	if !iv.loClosed {
		lo = math.Nextafter(lo, math.Inf(1))
	}
	if !iv.hiClosed {
		hi = math.Nextafter(hi, math.Inf(-1))
	}
	switch t.Kind {
	case KindUint:
		return max(math.Ceil(lo), 0) <= min(hi, float64(math.MaxUint64))
	case KindInt:
		return max(math.Ceil(lo), float64(math.MinInt64)) <= min(hi, float64(math.MaxInt64))
	default:
		return lo <= hi
	}
}

func unaryTestsCanOverlap(a, b unaryTest, colType Type) bool {
	if colType.IsNumeric() {
		if colType.Nullable && a.match(nil) && b.match(nil) {
			return true
		}
		left, right := numericIntervals(a), numericIntervals(b)
		for _, x := range left {
			for _, y := range right {
				lo, hi := max(x.lo, y.lo), min(x.hi, y.hi)
				if lo > hi {
					continue
				}
				iv := numInterval{lo: lo, hi: hi, loClosed: intervalContains(x, lo) && intervalContains(y, lo), hiClosed: intervalContains(x, hi) && intervalContains(y, hi)}
				if hasNumber(iv, colType) {
					return true
				}
			}
		}
		return false
	}
	if a.kind == utAny || b.kind == utAny {
		return true
	}
	if a.kind == utNot && a.inner != nil && a.inner.kind == utNot && a.inner.inner != nil {
		return unaryTestsCanOverlap(*a.inner.inner, b, colType)
	}
	if b.kind == utNot && b.inner != nil && b.inner.kind == utNot && b.inner.inner != nil {
		return unaryTestsCanOverlap(a, *b.inner.inner, colType)
	}
	if a.kind == utValues && b.kind == utValues {
		for _, va := range a.values {
			for _, vb := range b.values {
				if valuesEqual(va, vb) {
					return true
				}
			}
		}
		return false
	}
	if a.kind == utNot || b.kind == utNot {
		if colType.Kind == KindBool {
			for _, v := range []bool{false, true} {
				if a.match(v) && b.match(v) {
					return true
				}
			}
			if colType.Nullable && a.match(nil) && b.match(nil) {
				return true
			}
			return false
		}
		if len(colType.Enum) > 0 {
			for _, ev := range colType.Enum {
				if a.match(ev) && b.match(ev) {
					return true
				}
			}
			if colType.Nullable && a.match(nil) && b.match(nil) {
				return true
			}
			return false
		}
		if a.kind == utNot && b.kind == utNot {
			return true
		}
		notUT, other := a, b
		if b.kind == utNot {
			notUT, other = b, a
		}
		if notUT.inner == nil {
			return true
		}
		if notUT.inner.kind == utAny {
			return false
		}
		if other.kind == utValues && notUT.inner.kind == utValues {
			for _, v := range other.values {
				if !notUT.inner.match(v) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

// AnalyzeTable statically checks for overlapping rule pairs and uncovered gaps
// across numeric intervals, booleans, and finite enum domains.
func AnalyzeTable(ct *CompiledTable) AnalysisReport {
	var rep AnalysisReport
	if ct == nil {
		return rep
	}
	colTypes := make([]Type, len(ct.Spec.Inputs))
	for i, name := range ct.Spec.Inputs {
		colTypes[i], _ = ct.Env.Lookup(name)
	}
	// Pairwise rule overlap check across all input columns simultaneously.
	for i := range len(ct.Rules) {
		for j := i + 1; j < len(ct.Rules); j++ {
			allOverlap := true
			for ci := range colTypes {
				if !unaryTestsCanOverlap(ct.Rules[i].tests[ci], ct.Rules[j].tests[ci], colTypes[ci]) {
					allOverlap = false
					break
				}
			}
			if allOverlap {
				rep.Overlaps = append(rep.Overlaps, Overlap{
					RuleA: i,
					RuleB: j,
					Hint:  fmt.Sprintf("rules %d and %d overlap across all input columns", i, j),
				})
			}
		}
	}
	// Per-column static gap check for numeric, bool, and enum domains.
	for ci, name := range ct.Spec.Inputs {
		t := colTypes[ci]
		if t.Kind == KindBool {
			hasTrue, hasFalse := false, false
			for _, r := range ct.Rules {
				if r.tests[ci].match(true) {
					hasTrue = true
				}
				if r.tests[ci].match(false) {
					hasFalse = true
				}
			}
			if !hasFalse {
				rep.Gaps = append(rep.Gaps, Gap{Column: name, Range: "false"})
			}
			if !hasTrue {
				rep.Gaps = append(rep.Gaps, Gap{Column: name, Range: "true"})
			}
		} else if len(t.Enum) > 0 {
			for _, ev := range t.Enum {
				covered := false
				for _, r := range ct.Rules {
					if r.tests[ci].match(ev) {
						covered = true
						break
					}
				}
				if !covered {
					rep.Gaps = append(rep.Gaps, Gap{Column: name, Range: fmt.Sprint(ev)})
				}
			}
		} else if t.IsNumeric() {
			var all []numInterval
			coversNull := false
			for _, r := range ct.Rules {
				ut := r.tests[ci]
				all = append(all, numericIntervals(ut)...)
				coversNull = coversNull || ut.match(nil)
			}
			for _, iv := range complement(all) {
				if hasNumber(iv, t) {
					rep.Gaps = append(rep.Gaps, Gap{Column: name, Range: fmt.Sprintf("%s%v..%v%s", gapLeft(!iv.loClosed), iv.lo, iv.hi, gapRight(!iv.hiClosed))})
				}
			}
			if t.Nullable && !coversNull {
				rep.Gaps = append(rep.Gaps, Gap{Column: name, Range: "null"})
			}
		}
	}
	return rep
}

func gapLeft(prevClosed bool) string {
	if prevClosed {
		return "("
	}
	return "["
}

func gapRight(nextClosed bool) string {
	if nextClosed {
		return ")"
	}
	return "]"
}

// Check the numeric domain before applying negation. Absence is distinct
// from an explicit null on a nullable column. A wildcard accepts either.
func (ut unaryTest) matchInput(value any, present bool, typ Type) bool {
	if typ.IsNumeric() && ut.kind != utAny {
		if !present || (value == nil && !typ.Nullable) {
			return false
		}
		if value != nil {
			n, ok := asFloat(value)
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || !hasNumber(numInterval{lo: n, hi: n, loClosed: true, hiClosed: true}, typ) {
				return false
			}
		}
	}
	return ut.match(value)
}

// Eval evaluates the compiled DMN table against vars and applies its HitPolicy.
func (ct *CompiledTable) Eval(ctx context.Context, vars map[string]any) (any, bool, error) {
	if ct == nil {
		return nil, false, ErrInvalid
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
	}
	var matches [][]any
	for _, r := range ct.Rules {
		ok := true
		for ci, col := range ct.Spec.Inputs {
			val, present := vars[col]
			typ, _ := ct.Env.Lookup(col)
			if !r.tests[ci].matchInput(normalizeValue(val), present, typ) {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, r.outputs)
			if ct.Spec.HitPolicy == HitFirst {
				break
			}
		}
	}
	if len(matches) == 0 {
		if ct.Spec.HitPolicy == HitCollect && ct.Spec.CollectOp == CollectCount {
			return int64(0), true, nil
		}
		if ct.Spec.HitPolicy == HitRuleOrder || (ct.Spec.HitPolicy == HitCollect && (ct.Spec.CollectOp == "" || ct.Spec.CollectOp == CollectList)) {
			return []any{}, true, nil
		}
		return nil, false, nil
	}
	rowObj := func(vals []any) any {
		if len(ct.Spec.Outputs) == 1 {
			return vals[0]
		}
		m := make(map[string]any, len(ct.Spec.Outputs))
		for i, name := range ct.Spec.Outputs {
			m[name] = vals[i]
		}
		return m
	}
	switch ct.Spec.HitPolicy {
	case HitUnique:
		if len(matches) > 1 {
			return nil, false, fmt.Errorf("%w: unique table matched %d rules at runtime", ErrEval, len(matches))
		}
		return rowObj(matches[0]), true, nil
	case HitAny:
		first := rowObj(matches[0])
		for _, m := range matches[1:] {
			if !valuesEqual(first, rowObj(m)) {
				return nil, false, fmt.Errorf("%w: any table matched conflicting outputs", ErrEval)
			}
		}
		return first, true, nil
	case HitFirst:
		return rowObj(matches[0]), true, nil
	case HitRuleOrder:
		out := make([]any, len(matches))
		for i, m := range matches {
			out[i] = rowObj(m)
		}
		return out, true, nil
	case HitCollect:
		switch ct.Spec.CollectOp {
		case "", CollectList:
			out := make([]any, len(matches))
			for i, m := range matches {
				out[i] = rowObj(m)
			}
			return out, true, nil
		case CollectCount:
			return int64(len(matches)), true, nil
		case CollectSum:
			sum := 0.0
			for _, m := range matches {
				f, ok := asFloat(m[0])
				if !ok {
					return nil, false, fmt.Errorf("%w: collect sum requires numeric output", ErrEval)
				}
				sum += f
			}
			return sum, true, nil
		case CollectMin:
			best, ok := asFloat(matches[0][0])
			if !ok {
				return nil, false, fmt.Errorf("%w: collect min requires numeric output", ErrEval)
			}
			for _, m := range matches[1:] {
				f, ok := asFloat(m[0])
				if !ok {
					return nil, false, fmt.Errorf("%w: collect min requires numeric output", ErrEval)
				}
				if f < best {
					best = f
				}
			}
			return best, true, nil
		case CollectMax:
			best, ok := asFloat(matches[0][0])
			if !ok {
				return nil, false, fmt.Errorf("%w: collect max requires numeric output", ErrEval)
			}
			for _, m := range matches[1:] {
				f, ok := asFloat(m[0])
				if !ok {
					return nil, false, fmt.Errorf("%w: collect max requires numeric output", ErrEval)
				}
				if f > best {
					best = f
				}
			}
			return best, true, nil
		}
	}
	return nil, false, fmt.Errorf("%w: unsupported hit policy %q", ErrEval, ct.Spec.HitPolicy)
}
