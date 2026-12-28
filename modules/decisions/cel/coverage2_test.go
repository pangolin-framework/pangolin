package cel_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func TestCELLexerParserCheckerEvalErrors(t *testing.T) {
	ctx := context.Background()
	env, _ := cel.EnvFromJSONSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"n":    map[string]any{"type": "integer"},
			"u":    map[string]any{"type": "integer"},
			"f":    map[string]any{"type": "number"},
			"s":    map[string]any{"type": "string"},
			"b":    map[string]any{"type": "boolean"},
			"arr":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
			"dict": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
		},
	})
	env.Declare("u", cel.TypeUint)
	env.Declare("raw", cel.TypeBytes)
	env.Declare("ts", cel.TypeTimestamp)
	env.Declare("dur", cel.TypeDuration)
	env.Declare("dict", cel.MapType(cel.TypeString, cel.TypeInt))

	vars := map[string]any{
		"n": int64(10), "u": uint64(5), "f": 2.5, "s": "abc", "b": true,
		"raw": []byte("hi"), "arr": []any{int64(1), int64(2)}, "dict": map[string]any{"k": int64(3)},
		"ts":  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		"dur": 2 * time.Minute,
	}
	good := []string{
		`'single\n\t\r\"\\\'' + "!"`,
		`10u + 5u == 15u && 10u - 3u == 7u && 4u * 2u == 8u && 9u / 3u == 3u && 10u % 3u == 1u`,
		`[1, 2] + [3]`,
		`{"a": 1, "b": 2}["a"] == 1`,
		`raw.size() == 2 && dict.size() == 1 && s.matches("a.*c") && matches(s, "^a")`,
		`ts + duration("1m") > ts && ts - dur < ts`,
		`timestamp("2026-12-01T00:00:00Z") == ts`,
		`bool("true") && bool(true) && uint(5) == 5u && uint("7") == 7u && uint(3.0) == 3u`,
		`int(3.9) == 3 && int(5u) == 5 && int(4) == 4 && double(2u) == 2.0 && double("1.5") == 1.5 && string(true) == "true"`,
		`f - 0.5 == 2.0 && f * 2.0 == 5.0 && f / 0.5 == 5.0 && -f == -2.5`,
		`"a" + "b" == "ab" && b"a" + b"b" == b"ab"`,
		`arr.exists_one(x, x == 1)`,
		`arr.all(x, x > 0) // trailing comment`,
	}
	for _, ex := range good {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		if _, err := p.Eval(ctx, vars); err != nil {
			t.Fatalf("Eval(%s): %v", ex, err)
		}
	}
	// Trigger lexer/parser/checker diagnostic errors.
	bad := []string{
		``,
		`"unterminated`,
		`1 +`,
		`(1 + 2`,
		`[1, 2`,
		`{"a": 1`,
		`s.matches("[invalid")`,
		`matches(s, "[invalid")`,
		`timestamp("not-a-time")`,
		`duration("not-a-dur")`,
		`s.unknownMethod()`,
		`unknownFunc(1)`,
		`s.contains(1)`,
		`s.lower(1)`,
		`size(1, 2)`,
		`int()`,
		`uint()`,
		`double()`,
		`string()`,
		`bool()`,
		`timestamp(1)`,
		`duration(1)`,
		`matches(1, 2)`,
		`1 + "a"`,
		`b ? 1 : "no"`,
		`!1`,
		`-"a"`,
		`arr.all(1, true)`,
		`unknown_var == 1`,
		`n.missing_field`,
		`s[0]`,
		strings.Repeat("(", 80) + "1" + strings.Repeat(")", 80),
	}
	for _, ex := range bad {
		if _, err := cel.Compile(ex, cel.CompileOptions{Env: env}); err == nil {
			t.Fatalf("expected compile error for %q", ex)
		}
	}
	// Overflow / div-by-zero / mod-by-zero / context cancel at eval time.
	for _, rt := range []string{`10 / 0`, `10 % 0`, `10u / 0u`, `10u % 0u`, `9223372036854775807 + 1`} {
		p, err := cel.Compile(rt, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile(%s): %v", rt, err)
		}
		if _, err := p.Eval(ctx, vars); err == nil {
			t.Fatalf("expected runtime error for %s", rt)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	pTrue, _ := cel.Compile("true", cel.CompileOptions{Env: env})
	if _, err := pTrue.Eval(cctx, vars); err == nil {
		t.Fatal("expected canceled ctx error")
	}
}

func TestCELDMNGraphSQLAndVersioningCoverage(t *testing.T) {
	ctx := context.Background()
	env := cel.NewTypeEnv().
		Declare("age", cel.TypeInt).
		Declare("tier", cel.Type{Kind: cel.KindString, Nullable: true, Enum: []any{"VIP", "STD"}}).
		Declare("flag", cel.TypeBool)

	// CompileDecisionTable errors + HitUnique/HitAny/HitFirst/Analysis.
	for _, bad := range []cel.DecisionTableSpec{
		{HitPolicy: "bogus", Inputs: []string{"age"}, Outputs: []string{"o"}},
		{HitPolicy: cel.HitFirst},
		{HitPolicy: cel.HitFirst, Inputs: []string{"missing"}, Outputs: []string{"o"}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"1", "2"}, Outputs: []any{true}}}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"1"}, Outputs: []any{true, false}}}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"[50..10]"}, Outputs: []any{true}}}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"tier"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{`"NOPE"`}, Outputs: []any{true}}}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"flag"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"notbool"}, Outputs: []any{true}}}},
		{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"!= 5"}, Outputs: []any{true}}}},
	} {
		if _, err := cel.CompileDecisionTable(bad, env); err == nil {
			t.Fatalf("expected table compile error for %+v", bad)
		} else if err.Error() == "" {
			t.Fatal("empty CompileError.Error")
		}
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{}, nil); err == nil {
		t.Fatal("expected nil env error")
	}
	// HitAny conflicting outputs at runtime.
	anyTbl, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitAny, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..100]"}, Outputs: []any{"a"}},
			{Inputs: []string{"[10..50]"}, Outputs: []any{"b"}},
		},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := anyTbl.Eval(ctx, map[string]any{"age": int64(20)}); err == nil {
		t.Fatal("expected conflicting HitAny error")
	}
	// Gap detection across bool, enum, and numeric domains.
	gapTbl, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"flag", "tier", "age"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{
			{Inputs: []string{"true", `"VIP"`, "[10..20]"}, Outputs: []any{true}},
		},
	}, env)
	if err != nil || len(gapTbl.Analysis.Gaps) == 0 {
		t.Fatalf("expected gaps detected: %+v %v", gapTbl, err)
	}
	// CompileTablePredicateSQL edge cases: all false rules, null-only, HitUnique, invalid.
	allFalse, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"tier"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"null"}, Outputs: []any{false}}},
	}, env)
	cols := cel.ColumnMap{"tier": {Column: "tier", Nullable: true}, "age": {Column: "age"}}
	spFalse, err := cel.CompileTablePredicateSQL(allFalse, cols)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := spFalse.ToSQL(database.SQLiteDialect); err != nil {
		t.Fatal(err)
	}
	// Multi-output table rejected for SQL transpilation.
	multiOut, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"a", "b"},
		Rules: []cel.TableRule{{Inputs: []string{"-"}, Outputs: []any{true, false}}},
	}, env)
	if _, err := cel.CompileTablePredicateSQL(multiOut, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected ErrNotSQLTranspilable for multi-output table")
	}

	// Graph with decision-table node + sub-decision node + cycle/error paths.
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	subSpec, _ := decisions.Define[struct {
		Age int `json:"age"`
	}, bool]("sub.flag")
	subSpec = subSpec.WithFallback(func(_ context.Context, in struct {
		Age int `json:"age"`
	}) (bool, *float64, error) { return in.Age > 0, nil, nil })
	_ = decisions.RegisterSpec(decSvc, subSpec)

	gSpec := cel.DecisionGraphSpec{
		Nodes: []cel.GraphNodeSpec{
			{ID: "n_expr", Kind: cel.NodeExpression, Expression: "age >= 18"},
			{ID: "n_tbl", Kind: cel.NodeDecisionTable, DependsOn: []string{"n_expr"}, Table: &cel.DecisionTableSpec{
				HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"ok"},
				Rules: []cel.TableRule{{Inputs: []string{">= 18"}, Outputs: []any{true}}, {Inputs: []string{"-"}, Outputs: []any{false}}},
			}},
			{ID: "n_sub", Kind: cel.NodeSubDecision, DependsOn: []string{"n_tbl"}, SubDecision: "sub.flag"},
		},
		Output: "n_sub",
	}
	cg, err := cel.CompileDecisionGraph(gSpec, env, cel.DefaultCostLimits())
	if err != nil {
		t.Fatalf("CompileDecisionGraph: %v", err)
	}
	if out, err := cg.Eval(ctx, map[string]any{"age": int64(25)}, decSvc); err != nil || out != true {
		t.Fatalf("graph with sub-decision = (%v, %v)", out, err)
	}
	// Intra-graph dependency cycle & cross-decision cycle & invalid node kind errors.
	if _, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Nodes: []cel.GraphNodeSpec{
			{ID: "a", Kind: cel.NodeExpression, Expression: "true", DependsOn: []string{"b"}},
			{ID: "b", Kind: cel.NodeExpression, Expression: "true", DependsOn: []string{"a"}},
		},
		Output: "a",
	}, env, cel.DefaultCostLimits()); !errors.Is(err, cel.ErrCycle) {
		t.Fatalf("expected intra-graph ErrCycle, got %v", err)
	}
	if err := cel.CheckGraphCycles(map[string]cel.DecisionGraphSpec{
		"g.a": {
			Nodes:  []cel.GraphNodeSpec{{ID: "s", Kind: cel.NodeSubDecision, SubDecision: "g.b"}},
			Output: "s",
		},
		"g.b": {
			Nodes:  []cel.GraphNodeSpec{{ID: "s", Kind: cel.NodeSubDecision, SubDecision: "g.a"}},
			Output: "s",
		},
	}); !errors.Is(err, cel.ErrCycle) {
		t.Fatalf("expected cross-decision ErrCycle, got %v", err)
	}
	if _, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: "bad"}}, Output: "a"}, env, cel.DefaultCostLimits()); err == nil {
		t.Fatal("expected invalid node kind error")
	}

	// Versioning: DMN table + Graph + failing TestGateError.Error() + ValidateDeclaration.
	mgr, _ := cel.NewManager(cel.NewMemoryStore(), clk, cel.DefaultCostLimits(), decSvc)
	schema := map[string]any{"type": "object", "properties": map[string]any{"age": map[string]any{"type": "integer"}}}
	vTbl, err := mgr.SaveDraft(ctx, "t-1", "tbl.dec", schema, cel.RulesetSpec{
		Kind: cel.KindDecisionTable,
		Table: &cel.DecisionTableSpec{
			HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"ok"},
			Rules: []cel.TableRule{{Inputs: []string{">= 18"}, Outputs: []any{true}}, {Inputs: []string{"-"}, Outputs: []any{false}}},
		},
	}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "tbl.dec", CaseID: "tc1", Name: "fail", InputJSON: json.RawMessage(`{"age":10}`), ExpectedOutputJSON: json.RawMessage(`true`)})
	if _, err := mgr.Publish(ctx, "t-1", "tbl.dec", vTbl.Version, schema); err == nil || err.Error() == "" {
		t.Fatalf("expected TestGateError with message, got %v", err)
	}
	// SaveDraft for graph.
	vG, err := mgr.SaveDraft(ctx, "t-1", "grp.dec", schema, cel.RulesetSpec{Kind: cel.KindDecisionGraph, Graph: &gSpec}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "grp.dec", CaseID: "g1", Name: "ok", InputJSON: json.RawMessage(`{"age":20}`), ExpectedOutputJSON: json.RawMessage(`true`)})
	if _, err := mgr.Publish(ctx, "t-1", "grp.dec", vG.Version, schema); err != nil {
		t.Fatalf("Publish graph: %v", err)
	}
	if err := mgr.ValidateDeclaration(decisions.Declaration{Name: "grp.dec"}); err != nil {
		t.Fatal(err)
	}
	// Evaluate published graph version via Manager.Evaluate.
	pvRaw, _ := json.Marshal(vG.Spec)
	evRes := mgr.Evaluate(ctx, decisions.EvalRequest{
		DecisionName: "grp.dec", TenantID: "t-1", ModelVersion: "1",
		VersionPayload: pvRaw, InputJSON: json.RawMessage(`{"age":25}`), InputSchema: schema,
	})
	if evRes.Undetermined != nil {
		t.Fatalf("mgr.Evaluate graph failed: %+v", evRes.Undetermined)
	}
}

func TestCELRound3CoverageBoost(t *testing.T) {
	ctx := context.Background()
	// Type.String(), Compatible, EnvFromJSONSchema rich types, nil TypeEnv guards.
	var nilEnv *cel.TypeEnv
	if _, ok := nilEnv.Lookup("x"); ok {
		t.Fatal("expected false on nil env lookup")
	}
	if nilEnv.Clone() == nil {
		t.Fatal("expected non-nil clone")
	}
	for _, typ := range []cel.Type{
		cel.TypeNull, cel.TypeBool, cel.TypeInt, cel.TypeUint, cel.TypeDouble,
		cel.TypeString, cel.TypeBytes, cel.TypeTimestamp, cel.TypeDuration, cel.TypeDyn,
		cel.ListType(cel.TypeInt), cel.MapType(cel.TypeString, cel.TypeBool),
		cel.ObjectType(map[string]cel.Type{"a": cel.TypeInt}),
	} {
		if typ.String() == "" {
			t.Fatal("empty Type.String")
		}
		_ = typ.Compatible(cel.TypeDyn)
		_ = cel.TypeDyn.Compatible(typ)
		_ = typ.Compatible(typ)
	}
	_ = cel.TypeInt.Compatible(cel.TypeDouble)
	_ = cel.TypeInt.Compatible(cel.TypeString)
	_ = cel.ListType(cel.TypeInt).Compatible(cel.ListType(cel.TypeString))
	_ = cel.MapType(cel.TypeString, cel.TypeInt).Compatible(cel.MapType(cel.TypeString, cel.TypeString))
	_ = cel.ObjectType(map[string]cel.Type{"a": cel.TypeInt}).Compatible(cel.ObjectType(map[string]cel.Type{"a": cel.TypeString}))

	richEnv, err := cel.EnvFromJSONSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"ts":   map[string]any{"type": "string", "format": "date-time"},
			"bin":  map[string]any{"type": "string", "contentEncoding": "base64"},
			"en":   map[string]any{"type": "string", "enum": []any{"A", "B"}},
			"opt":  map[string]any{"type": []any{"string", "null"}},
			"any":  map[string]any{"anyOf": []any{map[string]any{"type": "integer"}, map[string]any{"type": "null"}}},
			"one":  map[string]any{"oneOf": []any{map[string]any{"type": "boolean"}}},
			"obj":  map[string]any{"type": "object", "properties": map[string]any{"sub": map[string]any{"type": "number"}}},
			"list": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"mp":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "boolean"}},
			"unk":  map[string]any{},
		},
	})
	if err != nil {
		t.Fatalf("EnvFromJSONSchema rich: %v", err)
	}

	// normalizeValue, valuesEqual, compareValues across Go numeric/time/bytes/collection types.
	richEnv.Declare("i", cel.TypeInt)
	richEnv.Declare("i2", cel.TypeInt)
	richEnv.Declare("u", cel.TypeUint)
	richEnv.Declare("f", cel.TypeDouble)
	richEnv.Declare("s", cel.TypeString)
	richEnv.Declare("b", cel.TypeBool)
	richEnv.Declare("raw", cel.TypeBytes)
	richEnv.Declare("ts", cel.TypeTimestamp)
	richEnv.Declare("dur", cel.TypeDuration)
	richEnv.Declare("xs", cel.ListType(cel.TypeInt))
	richEnv.Declare("m", cel.MapType(cel.TypeString, cel.TypeInt))
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	vars := map[string]any{
		"i": int(5), "i2": int32(5), "u": uint(5), "f": float32(5.0),
		"s": "hello", "b": true, "raw": []byte("ab"),
		"ts": t0, "dur": time.Second,
		"xs": []any{int64(1), int64(2)}, "m": map[string]any{"k": int64(1)},
		"obj": map[string]any{"sub": json.Number("2.5")},
	}
	exprs := []string{
		`i == i2 && i == u && i == f && u == f`,
		`i < 6 && i <= 5 && i > 4 && i >= 5`,
		`u < 6u && u <= 5u && u > 4u && u >= 5u`,
		`f < 6.0 && f <= 5.0 && f > 4.0 && f >= 5.0`,
		`s < "z" && s <= "hello" && s > "a" && s >= "hello"`,
		`b == true && b != false && !false`,
		`raw == b"ab" && raw < b"ac"`,
		`ts == timestamp("2026-12-01T00:00:00Z") && ts < timestamp("2026-12-02T00:00:00Z")`,
		`dur == duration("1s") && dur < duration("2s")`,
		`[1, 2] == xs && [1, 3] != xs`,
		`{"k": 1} == m && {"k": 2} != m`,
		`null == null && null != i`,
		`s.contains("ell") && s.startsWith("he") && s.endsWith("lo") && s.upper() == "HELLO" && s.lower() == "hello" && (" x ").trim() == "x"`,
		`size(xs) == 2 && size(s) == 5 && size(raw) == 2 && size(m) == 1`,
		`1 in xs && "k" in m`,
		`xs.exists(x, x == 2) && xs.filter(x, x > 1).size() == 1 && xs.map(x, x + 1)[0] == 2`,
		`obj.sub == 2.5`,
		`string(1) == "1" && string(2u) == "2" && string(1.5) == "1.5" && string(ts) != "" && string(dur) != ""`,
		`double(1) == 1.0 && double(1.5) == 1.5`,
		`int("42") == 42`,
		`has(obj.sub) && !has(obj.nope)`,
	}
	for _, ex := range exprs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: richEnv, AllowDyn: true})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		if _, err := p.Eval(ctx, vars); err != nil {
			t.Fatalf("Eval(%s): %v", ex, err)
		}
	}
	// SQL transpiler: nested field, string methods, in-list, table intervals & negation & disjunction.
	sqlEnv := cel.NewTypeEnv().
		Declare("age", cel.TypeInt).
		Declare("score", cel.TypeDouble).
		Declare("name", cel.TypeString).
		Declare("tier", cel.Type{Kind: cel.KindString, Nullable: true}).
		Declare("user", cel.ObjectType(map[string]cel.Type{"profile": cel.ObjectType(map[string]cel.Type{"age": cel.TypeInt})}))
	sqlCols := cel.ColumnMap{
		"age": {Column: "age"}, "score": {Column: "score"}, "name": {Column: "name"},
		"tier": {Column: "tier", Nullable: true}, "user.profile.age": {Column: "profile_age"},
	}
	for _, ex := range []string{
		`user.profile.age >= 18 && age <= 65 && age != 30 && age < 99 && age > 0`,
		`name.contains("a") && name.startsWith("b") && name.endsWith("c")`,
		`tier in ["A", "B"] && !(tier == "C")`,
		`tier == null || tier != null`,
	} {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: sqlEnv})
		if err != nil {
			t.Fatalf("SQL Compile(%s): %v", ex, err)
		}
		sp, err := cel.CompilePredicateSQL(p, sqlCols)
		if err != nil {
			t.Fatalf("CompilePredicateSQL(%s): %v", ex, err)
		}
		if _, _, err := sp.ToSQL(database.PostgresDialect); err != nil {
			t.Fatal(err)
		}
	}
	tblSQL, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"age", "score", "tier"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{
			{Inputs: []string{"(10..20)", "[1.0..2.0)", `"A", "B"`}, Outputs: []any{true}},
			{Inputs: []string{"[20..30]", "(2.0..5.0]", `not("X")`}, Outputs: []any{true}},
			{Inputs: []string{"> 30", "<= 1.0", "-"}, Outputs: []any{false}},
			{Inputs: []string{"< 10", ">= 10.0", "null"}, Outputs: []any{true}},
		},
	}, sqlEnv)
	if err != nil {
		t.Fatalf("CompileDecisionTable sql: %v", err)
	}
	spT, err := cel.CompileTablePredicateSQL(tblSQL, sqlCols)
	if err != nil {
		t.Fatalf("CompileTablePredicateSQL: %v", err)
	}
	if _, _, err := spT.ToSQL(database.MySQLDialect); err != nil {
		t.Fatal(err)
	}
	_ = t1

	// Graph parallel multi-node level + error paths + nil receiver.
	var nilGraph *cel.CompiledGraph
	if _, err := nilGraph.Eval(ctx, nil, nil); !errors.Is(err, cel.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil graph")
	}
	parGraph, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Nodes: []cel.GraphNodeSpec{
			{ID: "n1", Kind: cel.NodeExpression, Expression: "age + 1"},
			{ID: "n2", Kind: cel.NodeExpression, Expression: "age * 2"},
			{ID: "join", Kind: cel.NodeExpression, DependsOn: []string{"n1", "n2"}, Expression: "nodes.n1 + nodes.n2"},
		},
		Output: "join",
	}, sqlEnv, cel.DefaultCostLimits())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := parGraph.Eval(ctx, map[string]any{"age": int64(5)}, nil); err != nil || v != int64(16) {
		t.Fatalf("parallel graph = (%v, %v)", v, err)
	}
	// Parallel level where one node fails (subEval nil) cancels sibling cleanly.
	errGraph, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Nodes: []cel.GraphNodeSpec{
			{ID: "ok", Kind: cel.NodeExpression, Expression: "age + 1"},
			{ID: "bad", Kind: cel.NodeSubDecision, SubDecision: "x.y"},
			{ID: "out", Kind: cel.NodeExpression, DependsOn: []string{"ok", "bad"}, Expression: "true"},
		},
		Output: "out",
	}, sqlEnv, cel.DefaultCostLimits())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := errGraph.Eval(ctx, map[string]any{"age": int64(5)}, nil); err == nil {
		t.Fatal("expected parallel node error")
	}
	for _, badG := range []cel.DecisionGraphSpec{
		{},
		{Nodes: []cel.GraphNodeSpec{{ID: "1bad", Kind: cel.NodeExpression, Expression: "true"}}, Output: "1bad"},
		{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: cel.NodeExpression, Expression: "true"}, {ID: "a", Kind: cel.NodeExpression, Expression: "true"}}, Output: "a"},
		{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: cel.NodeExpression, Expression: "true"}}, Output: "missing"},
		{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: cel.NodeExpression, DependsOn: []string{"missing"}, Expression: "true"}}, Output: "a"},
		{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: cel.NodeDecisionTable}}, Output: "a"},
		{Nodes: []cel.GraphNodeSpec{{ID: "a", Kind: cel.NodeSubDecision, SubDecision: "INVALID"}}, Output: "a"},
	} {
		if _, err := cel.CompileDecisionGraph(badG, sqlEnv, cel.DefaultCostLimits()); err == nil {
			t.Fatalf("expected graph compile error for %+v", badG)
		}
	}

	// Versioning error paths + invalid specs + memory store edge cases.
	clk := clock.NewFake(t0)
	ms := cel.NewMemoryStore()
	mgr, err := cel.NewManager(ms, clk, cel.DefaultCostLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cel.NewManager(nil, clk, cel.DefaultCostLimits(), nil); err == nil {
		t.Fatal("expected nil store error")
	}
	if _, ok, err := mgr.LookupPublished(ctx, "t-1", "none"); err != nil || ok {
		t.Fatalf("LookupPublished missing = (%v, %v)", ok, err)
	}
	if _, err := mgr.SaveDraft(ctx, "t-1", "INVALID", nil, cel.RulesetSpec{}, "a"); err == nil {
		t.Fatal("expected invalid draft name")
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"age": map[string]any{"type": "integer"}}}
	if _, err := mgr.SaveDraft(ctx, "t-1", "e.bad", schema, cel.RulesetSpec{Kind: "bogus"}, "a"); err == nil {
		t.Fatal("expected invalid kind")
	}
	v1, err := mgr.SaveDraft(ctx, "t-1", "e.ok", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "age >= 18"}, "a")
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "e.ok", CaseID: "c1", Name: "badin", InputJSON: json.RawMessage(`{bad`), ExpectedOutputJSON: json.RawMessage(`true`)})
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "e.ok", CaseID: "c2", Name: "badexp", InputJSON: json.RawMessage(`{"age":20}`), ExpectedOutputJSON: json.RawMessage(`{bad`)})
	if diffs, err := mgr.RunTests(ctx, "t-1", "e.ok", v1.Version, schema); err != nil || len(diffs) == 0 {
		t.Fatalf("expected failing RunTests diffs: (%+v, %v)", diffs, err)
	}
	_ = mgr.DeleteTestCase(ctx, "t-1", "e.ok", "c1")
	_ = mgr.DeleteTestCase(ctx, "t-1", "e.ok", "c2")
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "e.ok", CaseID: "c3", Name: "pass", InputJSON: json.RawMessage(`{"age":20}`), ExpectedOutputJSON: json.RawMessage(`true`)})
	if _, err := mgr.Publish(ctx, "t-1", "e.ok", v1.Version, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Rollback(ctx, "t-1", "e.ok", v1.Version, schema); err != nil {
		t.Fatal(err)
	}
	if res := mgr.Evaluate(ctx, decisions.EvalRequest{DecisionName: "e.ok", TenantID: "t-1", VersionPayload: json.RawMessage(`{bad`)}); res.Undetermined == nil {
		t.Fatal("expected undetermined bad payload")
	}
	if _, _, err := ms.GetVersion(ctx, "t-1", "e.ok", 99); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ms.GetPublishedVersion(ctx, "t-1", "none"); err != nil {
		t.Fatal(err)
	}
	if err := ms.SetPublished(ctx, "t-1", "e.ok", 99, clk.Now()); !errors.Is(err, cel.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestCELRound4CoverageBoost(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	env := cel.NewTypeEnv().
		Declare("age", cel.TypeInt).
		Declare("score", cel.TypeDouble).
		Declare("name", cel.TypeString).
		Declare("tier", cel.Type{Kind: cel.KindString, Nullable: true}).
		Declare("opt", cel.TypeString).
		Declare("flag", cel.TypeBool).
		Declare("ts", cel.TypeTimestamp).
		Declare("dur", cel.TypeDuration).
		Declare("pat", cel.TypeString).
		Declare("m", cel.MapType(cel.TypeString, cel.TypeInt)).
		Declare("dyn", cel.TypeDyn)

	// Lexer valid escapes, hex, uint hex, scientific notation.
	lexExprs := []string{
		`"\0\x41" == "\0A"`,
		`0x10 == 16 && 0x10u == 16u`,
		`1.5e+2 == 150.0 && 1e-1 == 0.1`,
		`dur + duration("2s") == duration("3s") && duration("3s") - dur == duration("2s")`,
		`dur + ts > ts && (ts + dur) - ts == dur`,
		`name.matches(pat)`,
		`m.all(k, k != "")`,
		`int(ts) > 0`,
		`int(1u) == 1`,
		`r"raw\nstr" != ""`,
	}
	vars := map[string]any{
		"age": int16(20), "score": float32(2.0), "name": "alice", "tier": "VIP",
		"opt": "x", "flag": true, "ts": t0, "dur": time.Second, "pat": "^a.*e$",
		"m": map[string]any{"k": int8(1)}, "dyn": uint8(3),
	}
	for _, ex := range lexExprs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		if _, err := p.Eval(ctx, vars); err != nil {
			t.Fatalf("Eval(%s): %v", ex, err)
		}
	}
	// Normalize remaining small int/uint widths via dynamic env.
	for _, nv := range []any{int8(1), int16(1), int32(1), uint8(1), uint16(1), uint32(1)} {
		p, _ := cel.Compile(`dyn == 1`, cel.CompileOptions{Env: env, AllowDyn: true})
		if _, err := p.Eval(ctx, map[string]any{"dyn": nv}); err != nil {
			t.Fatal(err)
		}
	}
	// Runtime error branches (toInt/toUint/matchRE/div/mod).
	for _, badRT := range []string{
		`int(true)`,
		`uint(true)`,
		`uint(-1)`,
		`name.matches("[bad")`,
		`name.matches(dyn)`,
	} {
		p, err := cel.Compile(badRT, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			continue
		}
		if _, err := p.Eval(ctx, map[string]any{"name": "a", "dyn": 123}); err == nil {
			t.Fatalf("expected runtime error for %s", badRT)
		}
	}
	// Lexer & checker error branches.
	for _, bad := range []string{
		`"\x1"`, `"\xZZ"`, `"\q"`, `1e`, `0x`, `"abc\`,
		`1 && true`, `1 < true`, `1 in 2`, `true + false`, `true - false`,
		`"a" * "b"`, `1.5 % 1.0`,
	} {
		if _, err := cel.Compile(bad, cel.CompileOptions{Env: env}); err == nil {
			t.Fatalf("expected compile error for %q", bad)
		}
	}

	// SQL transpiler comprehensive branch coverage.
	cols := cel.ColumnMap{
		"age": {Column: "age"}, "name": {Column: "name"},
		"tier": {Column: "tier", Nullable: true}, "opt": {Column: "opt"},
	}
	var nilPred *cel.SQLPredicate
	nilPred.Apply(nil)
	if _, _, err := nilPred.ToSQL(database.SQLiteDialect); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected ErrNotSQLTranspilable on nil pred")
	}
	if _, err := cel.CompilePredicateSQL(nil, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected err on nil prog")
	}
	pInt, _ := cel.Compile(`age + 1`, cel.CompileOptions{Env: env})
	if _, err := cel.CompilePredicateSQL(pInt, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected err on non-bool prog")
	}
	pTrue, _ := cel.Compile(`true`, cel.CompileOptions{Env: env})
	if _, err := cel.CompilePredicateSQL(pTrue, nil); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected err on empty cols")
	}
	goodSQL := []string{
		`true`, `false`, `!true`, `!false`,
		`!(age == 5)`, `!(age != 5)`, `!(age < 5)`, `!(age <= 5)`, `!(age > 5)`, `!(age >= 5)`,
		`!(tier in ["A", "B"])`, `!(tier in [null])`, `!(tier in ["A", null])`,
		`tier in [null]`, `tier in ["A", null]`, `!(tier in [])`, `!(opt in ["A"])`,
		`!(name.contains("a"))`, `!(name.startsWith("a"))`, `!(name.endsWith("a"))`,
		`!(age == 1 || age == 2)`, `!(age == 1 && age == 2)`,
	}
	for _, ex := range goodSQL {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("SQL Compile(%s): %v", ex, err)
		}
		sp, err := cel.CompilePredicateSQL(p, cols)
		if err != nil {
			t.Fatalf("CompilePredicateSQL(%s): %v", ex, err)
		}
		if _, _, err := sp.ToSQL(database.SQLiteDialect); err != nil {
			t.Fatalf("ToSQL(%s): %v", ex, err)
		}
	}
	badSQL := []string{
		`age + 1 == 2`, `name.matches("a")`, `age == score`, `tier < null`,
		`!(tier.contains("a"))`, `name.contains(opt)`, `missing_col == 1`,
		`!(age + 1 == 2)`,
	}
	for _, ex := range badSQL {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			continue
		}
		if _, err := cel.CompilePredicateSQL(p, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
			t.Fatalf("expected ErrNotSQLTranspilable for %s, got %v", ex, err)
		}
	}
	// Table SQL transpilation branches: non-nullable not(), null not(), interval not(), >16 HitFirst, non-bool output, missing col.
	tNN, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"age", "opt", "tier"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{
			{Inputs: []string{"not([1..5])", `not("X")`, "not(null)"}, Outputs: []any{true}},
			{Inputs: []string{"[10..10]", `"Y"`, "not(null)"}, Outputs: []any{false}},
			{Inputs: []string{"-", "-", `not("Z")`}, Outputs: []any{true}},
		},
	}, env)
	if sp, err := cel.CompileTablePredicateSQL(tNN, cols); err != nil {
		t.Fatalf("table SQL not(): %v", err)
	} else if _, _, err := sp.ToSQL(database.PostgresDialect); err != nil {
		t.Fatal(err)
	}
	rules17 := make([]cel.TableRule, 17)
	for i := range rules17 {
		rules17[i] = cel.TableRule{Inputs: []string{"-"}, Outputs: []any{true}}
	}
	t17, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: rules17}, env)
	if _, err := cel.CompileTablePredicateSQL(t17, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected >16 HitFirst error")
	}
	tStrOut, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"}, Rules: []cel.TableRule{{Inputs: []string{"-"}, Outputs: []any{"yes"}}}}, env)
	if _, err := cel.CompileTablePredicateSQL(tStrOut, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected non-bool output error")
	}
	if _, err := cel.CompileTablePredicateSQL(tStrOut, cel.ColumnMap{"other": {Column: "other"}}); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected missing col error")
	}
	if _, err := cel.CompileTablePredicateSQL(nil, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected nil table error")
	}

	// Graph: CheckGraphCycles diamond (done state) + decision table no match.
	if err := cel.CheckGraphCycles(map[string]cel.DecisionGraphSpec{
		"d.root": {Nodes: []cel.GraphNodeSpec{
			{ID: "a", Kind: cel.NodeSubDecision, SubDecision: "d.leaf"},
			{ID: "b", Kind: cel.NodeSubDecision, SubDecision: "d.leaf"},
		}, Output: "a"},
		"d.leaf": {Nodes: []cel.GraphNodeSpec{{ID: "x", Kind: cel.NodeExpression, Expression: "true"}}, Output: "x"},
	}); err != nil {
		t.Fatalf("diamond CheckGraphCycles: %v", err)
	}
	noMatchGraph, _ := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Nodes: []cel.GraphNodeSpec{{ID: "t", Kind: cel.NodeDecisionTable, Table: &cel.DecisionTableSpec{
			HitPolicy: cel.HitFirst, Inputs: []string{"age"}, Outputs: []string{"o"},
			Rules: []cel.TableRule{{Inputs: []string{"> 100"}, Outputs: []any{true}}},
		}}},
		Output: "t",
	}, env, cel.DefaultCostLimits())
	if _, err := noMatchGraph.Eval(ctx, map[string]any{"age": int64(5)}, nil); err == nil {
		t.Fatal("expected no match error in graph table node")
	}

	// Versioning: ExpectUndeterminedCode + unexpected undetermined + missing version + Evaluate errors.
	clk := clock.NewFake(t0)
	mgr, _ := cel.NewManager(cel.NewMemoryStore(), clk, cel.DefaultCostLimits(), nil)
	schema := map[string]any{"type": "object", "properties": map[string]any{"age": map[string]any{"type": "integer"}}}
	vDiv, err := mgr.SaveDraft(ctx, "t-1", "v.div", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "10 / age"}, "a")
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "v.div", CaseID: "u1", Name: "exp_und_ok", InputJSON: json.RawMessage(`{"age":0}`), ExpectUndeterminedCode: string(decisions.CodeGeneral)})
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "v.div", CaseID: "u2", Name: "exp_und_miss", InputJSON: json.RawMessage(`{"age":2}`), ExpectUndeterminedCode: string(decisions.CodeGeneral)})
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "v.div", CaseID: "u3", Name: "unexp_und", InputJSON: json.RawMessage(`{"age":0}`), ExpectedOutputJSON: json.RawMessage(`5`)})
	if diffs, err := mgr.RunTests(ctx, "t-1", "v.div", vDiv.Version, schema); err != nil || len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got (%+v, %v)", diffs, err)
	}
	if _, err := mgr.RunTests(ctx, "t-1", "v.div", 99, schema); !errors.Is(err, cel.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := mgr.Publish(ctx, "t-1", "v.div", 99, schema); !errors.Is(err, cel.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := mgr.UpsertTestCase(ctx, cel.TestCase{}); !errors.Is(err, cel.ErrInvalid) {
		t.Fatal("expected ErrInvalid testcase")
	}
	if res := mgr.Evaluate(ctx, decisions.EvalRequest{DecisionName: "v.div"}); res.Undetermined == nil {
		t.Fatal("expected undetermined missing payload")
	}
	payload, _ := json.Marshal(vDiv.Spec)
	if res := mgr.Evaluate(ctx, decisions.EvalRequest{DecisionName: "v.div", VersionPayload: payload, InputSchema: schema, InputJSON: json.RawMessage(`{bad`)}); res.Undetermined == nil {
		t.Fatal("expected undetermined bad input json")
	}
	if res := mgr.Evaluate(ctx, decisions.EvalRequest{DecisionName: "v.div", VersionPayload: payload, InputSchema: schema, InputJSON: json.RawMessage(`{"age":0}`)}); res.Undetermined == nil {
		t.Fatal("expected undetermined div by zero")
	}
	if res := mgr.Evaluate(ctx, decisions.EvalRequest{DecisionName: "v.div", VersionPayload: json.RawMessage(`{"kind":"bad"}`), InputSchema: schema, InputJSON: json.RawMessage(`{}`)}); res.Undetermined == nil {
		t.Fatal("expected undetermined bad spec")
	}
	if _, err := mgr.SaveDraft(ctx, "t-1", "v.tblnil", schema, cel.RulesetSpec{Kind: cel.KindDecisionTable}, "a"); !errors.Is(err, cel.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil table")
	}
	if _, err := mgr.SaveDraft(ctx, "t-1", "v.grpnil", schema, cel.RulesetSpec{Kind: cel.KindDecisionGraph}, "a"); !errors.Is(err, cel.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil graph")
	}
}

func TestCELRound5CoverageBoost(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	env := cel.NewTypeEnv().
		Declare("n", cel.TypeInt).
		Declare("u", cel.TypeUint).
		Declare("s", cel.TypeString).
		Declare("flag", cel.TypeBool).
		Declare("ts", cel.TypeTimestamp).
		Declare("dur", cel.TypeDuration).
		Declare("obj", cel.ObjectType(map[string]cel.Type{"a": cel.TypeInt})).
		Declare("m", cel.MapType(cel.TypeString, cel.TypeInt)).
		Declare("xs", cel.ListType(cel.TypeInt)).
		Declare("dyn", cel.TypeDyn)

	// Checker valid + heterogeneous collections + ternary null + map select + object index.
	validCheck := []string{
		`m.foo == null`,
		`obj["a"] == 1`,
		`dyn[0] == 1`,
		`[1, "a"].size() == 2`,
		`[].size() == 0`,
		`{"a": 1, 2: "b"}.size() == 2`,
		`flag ? null : 1`,
		`flag ? 1 : null`,
		`flag ? 1 : "a"`,
		`timestamp(ts) == ts`,
		`duration(dur) == dur`,
		`((1 / 0) == 1 && false) == false`,
		`((1 / 0) == 1 || true) == true`,
		`has(dyn.x) == false`,
		`dyn.missing == null`,
		`[1, 2][0] == 1`,
		`{"a": 1}["a"] == 1`,
		`m.exists(k, k == "a")`,
	}
	vars := map[string]any{
		"n": int64(5), "u": uint64(5), "s": "hi", "flag": true,
		"ts": t0, "dur": time.Second,
		"obj": map[string]any{"a": int64(1)},
		"m":   map[string]any{"a": int64(1)},
		"xs":  []any{int64(1), int64(2)},
		"dyn": int64(42),
	}
	for _, ex := range validCheck {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		_, _ = p.Eval(ctx, vars)
	}
	// Checker error paths (strict mode, AllowDyn: false).
	badCheck := []string{
		`obj.missing`,
		`n.foo`,
		`has(n.foo)`,
		`xs["a"]`,
		`obj[0]`,
		`n[0]`,
		`-u`,
		`n.all(x, x > 0)`,
		`xs.all(x, x + 1)`,
		`flag ? 1`,
		`obj.`,
		`xs.all()`,
		`1 ? 2 : 3`,
	}
	for _, ex := range badCheck {
		if _, err := cel.Compile(ex, cel.CompileOptions{Env: env}); err == nil {
			t.Fatalf("expected compile error for %q", ex)
		}
	}
	// Eval error paths using dynamic expressions.
	evalErrs := []string{
		`missing_var`,
		`dyn.field`,
		`xs[99]`,
		`xs["bad"]`,
		`m[1]`,
		`m["nope"]`,
		`dyn[0]`,
		`{1: "v"}`,
		`!dyn`,
		`-s`,
		`dyn ? 1 : 2`,
		`dyn && dyn`,
		`dyn || dyn`,
		`dyn.contains("a")`,
		`dyn.startsWith("a")`,
		`dyn.endsWith("a")`,
		`dyn.matches("a")`,
		`dyn.lower()`,
		`dyn.upper()`,
		`dyn.trim()`,
		`double(flag)`,
		`bool(dyn)`,
		`timestamp(dyn)`,
		`duration(dyn)`,
		`matches(dyn, "a")`,
		`size(dyn)`,
		`dyn + "a"`,
		`dyn - "a"`,
		`dyn * "a"`,
		`dyn / "a"`,
		`dyn % "a"`,
	}
	for _, ex := range evalErrs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			continue
		}
		if _, err := p.Eval(ctx, vars); err == nil {
			t.Fatalf("expected eval error for %q", ex)
		}
	}
	// Unary negation overflow on MinInt64.
	pMin, err := cel.Compile(`-n`, cel.CompileOptions{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pMin.Eval(ctx, map[string]any{"n": int64(-1 << 63)}); !errors.Is(err, cel.ErrOverflow) {
		t.Fatalf("expected ErrOverflow, got %v", err)
	}
	// Eval with nil ctx and nil Program.
	var nilProg *cel.Program
	if _, err := nilProg.Eval(ctx, nil); err == nil {
		t.Fatal("expected nil program error")
	}
	if _, err := pMin.Eval(nil, map[string]any{"n": int64(1)}); err != nil {
		t.Fatal(err)
	}
	// Compile with invalid syntax returning CompileError containing location info.
	if _, err := cel.Compile(`1 + @`, cel.CompileOptions{Env: env}); err == nil || !strings.Contains(err.Error(), "CEL") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Also cover evalCall with s.lower()/upper()/trim() on non-string dyn & map key not string.
	pMapKey, _ := cel.Compile(`m.all(x, x > 0)`, cel.CompileOptions{Env: env, AllowDyn: true})
	if _, err := pMapKey.Eval(ctx, map[string]any{"m": map[string]any{"k": int64(1)}}); err == nil {
		t.Fatal("expected error comparing string map key to int")
	}
}

func TestCELRound6CoverageBoost(t *testing.T) {
	ctx := context.Background()
	env := cel.NewTypeEnv().
		Declare("n", cel.TypeInt).
		Declare("u", cel.TypeUint).
		Declare("f", cel.TypeDouble).
		Declare("b", cel.TypeBool).
		Declare("dur", cel.TypeDuration).
		Declare("tier", cel.Type{Kind: cel.KindString, Nullable: true}).
		Declare("xs", cel.ListType(cel.TypeInt)).
		Declare("dyn", cel.TypeDyn)

	// compareValues (bool, gt/lt all numeric, duration gt, null/incomparable errors) + asInt(uint64) + exists_one >1 match.
	okExprs := []string{
		`(false < true) && !(true < false) && (true == true) && (true <= true)`,
		`(5 > 4) && (5u > 4u) && (5.0 > 4.0) && (duration("2s") > duration("1s"))`,
		`[10, 20][1u] == 20`,
		`![1, 1].exists_one(x, x == 1)`,
		`[1, 2].exists(x, x == 2)`,
		`![1, 2].all(x, x == 1)`,
		`[1, 2].filter(x, x == 1).size() == 1`,
		`[1, 2].map(x, x * 2)[1] == 4`,
		`dyn.size() == 2`,
	}
	vars := map[string]any{
		"n": int64(5), "u": uint64(5), "f": 5.0, "b": true, "dur": time.Second,
		"xs": []any{int64(1), int64(2)}, "dyn": "ab",
	}
	for _, ex := range okExprs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		if v, err := p.Eval(ctx, vars); err != nil || v != true {
			t.Fatalf("Eval(%s) = (%v, %v)", ex, v, err)
		}
	}
	errExprs := []string{
		`null < 1`,
		`1 < "a"`,
		`[1, 2].all(x, x)`,
		`[1, 2].exists(x, x)`,
		`[1, 2].exists_one(x, x)`,
		`[1, 2].filter(x, x)`,
		`dyn.all(x, x == 1)`,
		`9223372036854775807 * 2`,
	}
	for _, ex := range errExprs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env, AllowDyn: true})
		if err != nil {
			continue
		}
		if _, err := p.Eval(ctx, vars); err == nil {
			t.Fatalf("expected eval error for %q", ex)
		}
	}
	// Step budget exhaustion.
	limits := cel.DefaultCostLimits()
	limits.MaxEvalSteps = 2
	pSteps, err := cel.Compile(`1 + 2 + 3 + 4`, cel.CompileOptions{Env: env, Limits: limits})
	if err == nil {
		if _, err := pSteps.Eval(ctx, vars); !errors.Is(err, cel.ErrBudget) {
			t.Fatalf("expected ErrBudget, got %v", err)
		}
	}
	// DMN table HitCollect/HitRuleOrder/nil/canceled/HitAny-same/HitUnique-conflict.
	var nilTbl *cel.CompiledTable
	if _, _, err := nilTbl.Eval(ctx, nil); !errors.Is(err, cel.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil table")
	}
	tCollect, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: cel.CollectCount, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"> 100"}, Outputs: []any{1}}},
	}, env)
	if v, ok, err := tCollect.Eval(ctx, map[string]any{"n": int64(1)}); err != nil || !ok || v != int64(0) {
		t.Fatalf("CollectCount zero = (%v, %v, %v)", v, ok, err)
	}
	tRO, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitRuleOrder, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"> 100"}, Outputs: []any{true}}},
	}, env)
	if v, ok, err := tRO.Eval(ctx, map[string]any{"n": int64(1)}); err != nil || !ok || len(v.([]any)) != 0 {
		t.Fatalf("RuleOrder zero = (%v, %v, %v)", v, ok, err)
	}
	// Unsupported HitPolicy in SQL transpilation.
	if _, err := cel.CompileTablePredicateSQL(tRO, cel.ColumnMap{"n": {Column: "n"}}); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected ErrNotSQLTranspilable for HitRuleOrder")
	}
	// not("A", null) on nullable column in SQL transpilation.
	tNotNullVal, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"tier"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{
			{Inputs: []string{`not("A", null)`}, Outputs: []any{true}},
			{Inputs: []string{"-"}, Outputs: []any{false}},
		},
	}, env)
	if sp, err := cel.CompileTablePredicateSQL(tNotNullVal, cel.ColumnMap{"tier": {Column: "tier", Nullable: true}}); err != nil {
		t.Fatalf("not(A, null): %v", err)
	} else if _, _, err := sp.ToSQL(database.SQLiteDialect); err != nil {
		t.Fatal(err)
	}
	tAnySame, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitAny, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..10]"}, Outputs: []any{"same"}},
			{Inputs: []string{"[1..5]"}, Outputs: []any{"same"}},
		},
	}, env)
	if v, ok, err := tAnySame.Eval(ctx, map[string]any{"n": int64(3)}); err != nil || !ok || v != "same" {
		t.Fatalf("HitAny same = (%v, %v, %v)", v, ok, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := tAnySame.Eval(cctx, nil); err == nil {
		t.Fatal("expected canceled table eval error")
	}
	// Versioning InsertVersion duplicate conflict.
	ms := cel.NewMemoryStore()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rv := cel.RulesetVersion{TenantID: "t", DecisionName: "d.x", Version: 1, CreatedAt: t0}
	if err := ms.InsertVersion(ctx, rv); err != nil {
		t.Fatal(err)
	}
	if err := ms.InsertVersion(ctx, rv); !errors.Is(err, cel.ErrConflict) {
		t.Fatalf("expected dup InsertVersion ErrConflict, got %v", err)
	}
	// CollectSum / CollectMin / CollectMax / CollectList(0) + HitUnique runtime overlap.
	for _, tc := range []struct {
		op   cel.CollectOp
		want float64
	}{
		{cel.CollectSum, 15.0},
		{cel.CollectMin, 5.0},
		{cel.CollectMax, 10.0},
	} {
		tbl, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitCollect, CollectOp: tc.op, Inputs: []string{"n"}, Outputs: []string{"o"},
			Rules: []cel.TableRule{
				{Inputs: []string{"[0..10]"}, Outputs: []any{10}},
				{Inputs: []string{"[1..5]"}, Outputs: []any{5}},
			},
		}, env)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok, err := tbl.Eval(ctx, map[string]any{"n": int64(3)}); err != nil || !ok || v != tc.want {
			t.Fatalf("Collect %s = (%v, %v, %v)", tc.op, v, ok, err)
		}
	}
	tCList, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: cel.CollectList, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"> 100"}, Outputs: []any{1}}},
	}, env)
	if v, ok, err := tCList.Eval(ctx, map[string]any{"n": int64(1)}); err != nil || !ok || len(v.([]any)) != 0 {
		t.Fatalf("CollectList zero = (%v, %v, %v)", v, ok, err)
	}
	tCListHit, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, Inputs: []string{"n"}, Outputs: []string{"a", "b"},
		Rules: []cel.TableRule{{Inputs: []string{"[0..10]"}, Outputs: []any{1, 2}}},
	}, env)
	if _, ok, err := tCListHit.Eval(ctx, map[string]any{"n": int64(5)}); err != nil || !ok {
		t.Fatalf("CollectList multi-out = (%v, %v)", ok, err)
	}
	tBadSum, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: cel.CollectSum, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"-"}, Outputs: []any{"bad"}}},
	}, env)
	if _, _, err := tBadSum.Eval(ctx, map[string]any{"n": int64(1)}); err == nil {
		t.Fatal("expected CollectSum non-numeric error")
	}
	for _, op := range []cel.CollectOp{cel.CollectMin, cel.CollectMax} {
		tb, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitCollect, CollectOp: op, Inputs: []string{"n"}, Outputs: []string{"o"},
			Rules: []cel.TableRule{{Inputs: []string{"-"}, Outputs: []any{"bad"}}},
		}, env)
		if _, _, err := tb.Eval(ctx, map[string]any{"n": int64(1)}); err == nil {
			t.Fatalf("expected %s non-numeric error", op)
		}
		tb2, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitCollect, CollectOp: op, Inputs: []string{"n"}, Outputs: []string{"o"},
			Rules: []cel.TableRule{
				{Inputs: []string{"[0..10]"}, Outputs: []any{1}},
				{Inputs: []string{"[1..5]"}, Outputs: []any{"bad"}},
			},
		}, env)
		if _, _, err := tb2.Eval(ctx, map[string]any{"n": int64(3)}); err == nil {
			t.Fatalf("expected %s 2nd row non-numeric error", op)
		}
	}
	if v, ok, err := tRO.Eval(ctx, map[string]any{"n": int64(200)}); err != nil || !ok || len(v.([]any)) != 1 {
		t.Fatalf("RuleOrder hit = (%v, %v, %v)", v, ok, err)
	}
	tCListHit2, _ := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: cel.CollectList, Inputs: []string{"n"}, Outputs: []string{"o"},
		Rules: []cel.TableRule{{Inputs: []string{"[0..10]"}, Outputs: []any{1}}, {Inputs: []string{"[1..5]"}, Outputs: []any{2}}},
	}, env)
	if v, ok, err := tCListHit2.Eval(ctx, map[string]any{"n": int64(3)}); err != nil || !ok || len(v.([]any)) != 2 {
		t.Fatalf("CollectList 2 hits = (%v, %v, %v)", v, ok, err)
	}
}
