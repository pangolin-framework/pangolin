package cel_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func TestDecodeInputJSONAndManagerShortSHA(t *testing.T) {
	env := cel.NewTypeEnv().
		Declare("id", cel.TypeInt).
		Declare("uid", cel.TypeUint).
		Declare("score", cel.TypeDouble).
		Declare("ts", cel.TypeTimestamp).
		Declare("dur", cel.TypeDuration).
		Declare("blob", cel.TypeBytes).
		Declare("nums", cel.ListType(cel.TypeInt)).
		Declare("meta", cel.MapType(cel.TypeString, cel.TypeInt)).
		Declare("obj", cel.ObjectType(map[string]cel.Type{"n": cel.TypeInt})).
		Declare("opt", cel.Type{Kind: cel.KindInt, Nullable: true}).
		Declare("dyn", cel.TypeDyn)

	raw := json.RawMessage(`{
		"id": 9007199254740993,
		"uid": 18446744073709551615,
		"score": 3.5,
		"ts": "2026-12-01T02:03:04Z",
		"dur": "90s",
		"blob": "` + base64.StdEncoding.EncodeToString([]byte("hi")) + `",
		"nums": [1, 9007199254740993],
		"meta": {"a": 9007199254740993},
		"obj": {"n": 42},
		"opt": null,
		"dyn": 9007199254740993
	}`)
	got, err := cel.DecodeInputJSON(raw, env)
	if err != nil {
		t.Fatal(err)
	}
	if got["id"] != int64(9007199254740993) || got["uid"] != uint64(18446744073709551615) {
		t.Fatalf("lost precision: id=%T(%v) uid=%T(%v)", got["id"], got["id"], got["uid"], got["uid"])
	}
	if _, ok := got["ts"].(time.Time); !ok {
		t.Fatalf("ts type = %T", got["ts"])
	}
	if d, ok := got["dur"].(time.Duration); !ok || d != 90*time.Second {
		t.Fatalf("dur = %T(%v)", got["dur"], got["dur"])
	}
	if b, ok := got["blob"].([]byte); !ok || string(b) != "hi" {
		t.Fatalf("blob = %T(%v)", got["blob"], got["blob"])
	}
	if got["nums"].([]any)[1] != int64(9007199254740993) {
		t.Fatalf("nums[1] = %T(%v)", got["nums"].([]any)[1], got["nums"].([]any)[1])
	}
	if got["meta"].(map[string]any)["a"] != int64(9007199254740993) {
		t.Fatalf("meta.a = %T(%v)", got["meta"].(map[string]any)["a"], got["meta"].(map[string]any)["a"])
	}
	if got["obj"].(map[string]any)["n"] != int64(42) || got["opt"] != nil || got["dyn"] != int64(9007199254740993) {
		t.Fatalf("obj/opt/dyn mismatch: %#v", got)
	}
	for _, bad := range []string{`[]`, `{} {}`, `{"id": 1.5}`, `{"uid": -1}`, `{"score": 1e999}`, `{"dyn": 1e999}`, `{"ts": "nope"}`, `{"dur": "nope"}`, `{"blob": "!!!"}`} {
		if _, err := cel.DecodeInputJSON(json.RawMessage(bad), env); !errors.Is(err, cel.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %s, got %v", bad, err)
		}
	}
	if dynGot, err := cel.DecodeInputJSON(json.RawMessage(`{"dyn": 3.5}`), env); err != nil || dynGot["dyn"] != 3.5 {
		t.Fatalf("dyn float decode = (%v, %v)", dynGot, err)
	}
	if m, err := cel.DecodeInputJSON(json.RawMessage(`null`), env); err != nil || m != nil {
		t.Fatalf("null decode = (%v, %v)", m, err)
	}

	// Short SHA256 in LookupPublished does not panic.
	ms := cel.NewMemoryStore()
	_ = ms.InsertVersion(context.Background(), cel.RulesetVersion{
		TenantID: "t1", DecisionName: "dec.short", Version: 1, SHA256: "abc",
		Spec: cel.RulesetSpec{Kind: cel.KindExpression, Expression: "true"}, Published: true,
	})
	mgr, err := cel.NewManager(ms, clock.NewSentinelFake(), cel.CostLimits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pv, ok, err := mgr.LookupPublished(context.Background(), "t1", "dec.short")
	if err != nil || !ok || pv.ModelVersion != "v1:abc" {
		t.Fatalf("LookupPublished short sha = (%+v, %v, %v)", pv, ok, err)
	}
}

func TestCELEvalNaNOverflowDeterminism(t *testing.T) {
	ctx := context.Background()
	env := cel.NewTypeEnv().Declare("x", cel.TypeDouble).Declare("m", cel.MapType(cel.TypeString, cel.TypeInt))
	for _, op := range []string{"<", "<=", ">", ">="} {
		p, err := cel.Compile("x "+op+" 1.0", cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.Eval(ctx, map[string]any{"x": math.NaN()})
		if err != nil || got != false {
			t.Fatalf("NaN %s 1.0 => (%v, %v), want (false, nil)", op, got, err)
		}
	}
	for _, expr := range []string{`int(x)`, `uint(x)`} {
		p, err := cel.Compile(expr, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e20} {
			if _, err := p.Eval(ctx, map[string]any{"x": v}); !errors.Is(err, cel.ErrOverflow) {
				t.Fatalf("%s(%v) err = %v, want ErrOverflow", expr, v, err)
			}
		}
	}
	// Map comprehension key order is deterministic (sorted).
	mp, err := cel.Compile(`m.map(k, k)`, cel.CompileOptions{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		out, err := mp.Eval(ctx, map[string]any{"m": map[string]any{"z": int64(1), "a": int64(2), "m": int64(3)}})
		if err != nil {
			t.Fatal(err)
		}
		bs, _ := json.Marshal(out)
		if string(bs) != `["a","m","z"]` {
			t.Fatalf("non-deterministic map keys: %s", bs)
		}
	}
	// Verify Manager.Evaluate preserves int64 precision on huge integer.
	ms := cel.NewMemoryStore()
	mgr, err := cel.NewManager(ms, clock.NewSentinelFake(), cel.CostLimits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}}
	rv, err := mgr.SaveDraft(ctx, "t1", "dec.big", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "id == 9007199254740993"}, "u")
	if err != nil {
		t.Fatal(err)
	}
	rawSpec, _ := json.Marshal(rv.Spec)
	resp := mgr.Evaluate(ctx, decisions.EvalRequest{
		VersionPayload: rawSpec,
		InputSchema:    schema,
		InputJSON:      json.RawMessage(`{"id":9007199254740993}`),
		ModelVersion:   "v1",
	})
	if resp.Undetermined != nil || string(resp.ValueJSON) != "true" {
		t.Fatalf("Evaluate big int = (%s, %+v)", resp.ValueJSON, resp.Undetermined)
	}
}

func TestCELSQLTranspileDMNAndGraphFixes(t *testing.T) {
	env := cel.NewTypeEnv().
		Declare("age", cel.TypeInt).
		Declare("flag", cel.TypeBool).
		Declare("nflag", cel.Type{Kind: cel.KindBool, Nullable: true}).
		Declare("tier", cel.Type{Kind: cel.KindString, Enum: []any{"A", "B", "C"}}).
		Declare("score", cel.TypeDouble)
	cols := cel.ColumnMap{
		"age":   {Column: "age", Nullable: false, Type: cel.TypeInt},
		"flag":  {Column: "flag", Nullable: false, Type: cel.TypeBool},
		"nflag": {Column: "nflag", Nullable: true, Type: cel.Type{Kind: cel.KindBool, Nullable: true}},
		"score": {Column: "score", Nullable: false, Type: cel.TypeDouble},
	}

	// Negative literals & IN negative list & bare bool columns.
	for _, ex := range []string{`age > -5`, `score > -1.5`, `age in [-10, -1, 0]`, `flag`, `!flag`, `nflag`} {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile(%q): %v", ex, err)
		}
		sp, err := cel.CompilePredicateSQL(p, cols)
		if err != nil || !sp.SQLTranspilable {
			t.Fatalf("CompilePredicateSQL(%q): %v", ex, err)
		}
		if _, _, err := sp.ToSQL(database.SQLiteDialect); err != nil {
			t.Fatalf("ToSQL(%q): %v", ex, err)
		}
	}
	// Invalid bare/negated SQL predicates fail closed.
	for _, ex := range []string{`!nflag`, `age > -(1 + 2)`} {
		pn, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile(%q): %v", ex, err)
		}
		if _, err := cel.CompilePredicateSQL(pn, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
			t.Fatalf("expected ErrNotSQLTranspilable for %q, got %v", ex, err)
		}
	}
	// Bare non-bool column rejected.
	pNonBool, _ := cel.Compile(`age`, cel.CompileOptions{Env: env})
	if _, err := cel.CompilePredicateSQL(pNonBool, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatalf("expected ErrNotSQLTranspilable for bare int col, got %v", err)
	}
	// Disjoint merged interval union with not(...) and bool/enum/string not(...) overlap cases.
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..10]"}, Outputs: []any{1}},
			{Inputs: []string{"not([0..5], (5..10])"}, Outputs: []any{2}},
		},
	}, env); err != nil {
		t.Fatalf("expected contiguous union cover to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..10]"}, Outputs: []any{1}},
			{Inputs: []string{"not([0..5])"}, Outputs: []any{2}},
		},
	}, env); err == nil {
		t.Fatal("expected partial cover not([0..5]) vs [0..10] to fail HitUnique")
	}
	envStr := cel.NewTypeEnv().Declare("s", cel.TypeString).Declare("b", cel.Type{Kind: cel.KindBool, Nullable: true})
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"s"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{`"x"`}, Outputs: []any{1}},
			{Inputs: []string{`not("x", "y")`}, Outputs: []any{2}},
		},
	}, envStr); err != nil {
		t.Fatalf("expected disjoint string not() to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"s"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{`"z"`}, Outputs: []any{1}},
			{Inputs: []string{`not("x")`}, Outputs: []any{2}},
		},
	}, envStr); err == nil {
		t.Fatal("expected overlapping string not() to fail HitUnique")
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"b"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{`true`}, Outputs: []any{1}},
			{Inputs: []string{`not(true, null)`}, Outputs: []any{2}},
		},
	}, envStr); err != nil {
		t.Fatalf("expected disjoint nullable bool not() to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"s"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{`not("a")`}, Outputs: []any{1}},
			{Inputs: []string{`not("b")`}, Outputs: []any{2}},
		},
	}, envStr); err == nil {
		t.Fatal("expected two infinite-domain not() rules to overlap")
	}
	// 1e308 interval bound must remain finite (not treated as Inf).
	tblBig, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitFirst, Inputs: []string{"score"}, Outputs: []string{"ok"},
		Rules: []cel.TableRule{{Inputs: []string{">=1e308"}, Outputs: []any{true}}},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	spBig, err := cel.CompileTablePredicateSQL(tblBig, cols)
	if err != nil {
		t.Fatal(err)
	}
	sqlStr, args, err := spBig.ToSQL(database.SQLiteDialect)
	if err != nil || !strings.Contains(sqlStr, ">=") || len(args) != 1 || args[0] != 1e308 {
		t.Fatalf("1e308 SQL = (%q, %v, %v)", sqlStr, args, err)
	}

	// DMN: invalid CollectOp rejected; NaN/Inf rejected; HitUnique accepts disjoint not(...).
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: "bogus", Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{{Inputs: []string{"-"}, Outputs: []any{1}}},
	}, env); err == nil {
		t.Fatal("expected error for invalid CollectOp")
	}
	for _, bad := range []string{"NaN", "Inf", "[0..Inf)", ">-Inf"} {
		if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitFirst, Inputs: []string{"score"}, Outputs: []string{"out"},
			Rules: []cel.TableRule{{Inputs: []string{bad}, Outputs: []any{1}}},
		}, env); err == nil {
			t.Fatalf("expected error for DMN bound %q", bad)
		}
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"<=100"}, Outputs: []any{"low"}},
			{Inputs: []string{"not(<=100)"}, Outputs: []any{"high"}},
		},
	}, env); err != nil {
		t.Fatalf("expected disjoint not(<=100) to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"tier"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{`"A"`}, Outputs: []any{1}},
			{Inputs: []string{`not("A", "B", "C")`}, Outputs: []any{2}},
		},
	}, env); err != nil {
		t.Fatalf("expected disjoint enum not() to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"not([0..10])"}, Outputs: []any{2}},
			{Inputs: []string{"not(not([0..10]))"}, Outputs: []any{3}},
		},
	}, env); err != nil {
		t.Fatalf("expected double-negated disjoint interval to pass HitUnique: %v", err)
	}
	if _, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique, Inputs: []string{"age"}, Outputs: []string{"out"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..10]"}, Outputs: []any{1}},
			{Inputs: []string{"not(not([0..10]))"}, Outputs: []any{3}},
		},
	}, env); err == nil {
		t.Fatal("expected overlapping [0..10] and not(not([0..10])) to fail HitUnique")
	}

	// Graph: typed env must reject unknown identifier (no forced AllowDyn).
	if _, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Output: "n1",
		Nodes:  []cel.GraphNodeSpec{{ID: "n1", Kind: cel.NodeExpression, Expression: "unknown_var == 1"}},
	}, env, cel.CostLimits{}); !errors.Is(err, cel.ErrCompile) {
		t.Fatalf("expected typed graph to reject unknown_var, got %v", err)
	}
}

func TestComplementDomainOverlap(t *testing.T) {
	for _, tc := range []struct {
		typ         cel.Type
		left, right string
		overlap     bool
	}{
		{cel.TypeInt, "not(>100)", "not(<=100)", false},
		{cel.TypeDouble, "not(>100)", "not(<100)", true},
		{cel.TypeDouble, "not(>=100)", "not(<100)", false},
		{cel.TypeInt, "not(<=0)", "not(>=1)", false},
		{cel.TypeDouble, "not(<=0)", "not(>=1)", true},
		{cel.TypeUint, "not(>=0)", "-", false},
		{cel.TypeInt, "not(-)", "-", false},
		{cel.TypeInt, "not([1..4], >=8)", "not(<1, (4..8))", false},
		{cel.TypeInt, "not(not(<=0))", "not(<=0)", false},
		{cel.Type{Kind: cel.KindInt, Nullable: true}, "not(>100)", "not(<=100)", true},
	} {
		for _, pair := range [][2]string{{tc.left, tc.right}, {tc.right, tc.left}} {
			_, err := cel.CompileDecisionTable(cel.DecisionTableSpec{HitPolicy: cel.HitUnique, Inputs: []string{"x"}, Outputs: []string{"out"}, Rules: []cel.TableRule{
				{Inputs: []string{pair[0]}, Outputs: []any{"a"}}, {Inputs: []string{pair[1]}, Outputs: []any{"b"}}}}, cel.NewTypeEnv().Declare("x", tc.typ))
			if (err != nil) != tc.overlap || err != nil && !strings.Contains(err.Error(), "overlap") {
				t.Errorf("%v %v overlap=%v err=%v", tc.typ, pair, tc.overlap, err)
			}
		}
	}
}

func TestComplementGapsAndRuntime(t *testing.T) {
	for _, tc := range []struct {
		left string
		gap  bool
	}{{"not(>100)", false}, {"not(>=100)", true}} {
		ct, err := cel.CompileDecisionTable(cel.DecisionTableSpec{HitPolicy: cel.HitUnique, Inputs: []string{"x"}, Outputs: []string{"out"}, Rules: []cel.TableRule{
			{Inputs: []string{tc.left}, Outputs: []any{"a"}}, {Inputs: []string{"not(<=100)"}, Outputs: []any{"b"}}}}, cel.NewTypeEnv().Declare("x", cel.TypeInt))
		if err != nil {
			t.Fatal(err)
		}
		if gaps := ct.Analysis.Gaps; tc.gap && (len(gaps) != 1 || gaps[0].Range != "[100..100]") || !tc.gap && len(gaps) != 0 {
			t.Fatalf("gaps %v", gaps)
		}
		for x, want := range map[int64]string{99: "a", 100: "a", 101: "b"} {
			got, ok, err := ct.Eval(t.Context(), map[string]any{"x": x})
			missing := tc.gap && x == 100
			if err != nil || ok == missing || ok && got != want {
				t.Fatalf("x=%d result=%v matched=%t err=%v", x, got, ok, err)
			}
		}
	}
}

func TestNumericComplementMissingInput(t *testing.T) {
	env, err := cel.EnvFromJSONSchema(map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "integer"}}})
	if err != nil {
		t.Fatal(err)
	}
	low := cel.TableRule{Inputs: []string{"not(>100)"}, Outputs: []any{"low"}}
	high := cel.TableRule{Inputs: []string{"not(<=100)"}, Outputs: []any{"high"}}
	compile := func(policy cel.HitPolicy, env *cel.TypeEnv, rows ...cel.TableRule) *cel.CompiledTable {
		t.Helper()
		ct, err := cel.CompileDecisionTable(cel.DecisionTableSpec{HitPolicy: policy, Inputs: []string{"x"}, Outputs: []string{"result"}, Rules: rows}, env)
		if err != nil {
			t.Fatal(err)
		}
		return ct
	}
	for _, rows := range [][]cel.TableRule{{low, high}, {high, low}} {
		ct := compile(cel.HitUnique, env, rows...)
		for _, tc := range []struct {
			input string
			want  any
		}{
			{`{}`, nil}, {`{"x":null}`, nil}, {`{"x":"100"}`, nil}, {`{"x":false}`, nil},
			{`{"x":0}`, "low"}, {`{"x":100}`, "low"}, {`{"x":101}`, "high"},
		} {
			t.Run(tc.input, func(t *testing.T) {
				t.Parallel()
				vars, e := cel.DecodeInputJSON(json.RawMessage(tc.input), ct.Env)
				if e != nil {
					t.Fatal(e)
				}
				got, ok, e := ct.Eval(t.Context(), vars)
				if e != nil || got != tc.want || ok != (tc.want != nil) {
					t.Fatalf("got %v matched=%v err=%v", got, ok, e)
				}
			})
		}
	}
	wildcard := cel.TableRule{Inputs: []string{"-"}, Outputs: []any{"default"}}
	ct := compile(cel.HitFirst, env, low, high, wildcard)
	// Reusing the environment to compile another table must not change this one.
	env.Declare("x", cel.TypeString)
	if got, ok, e := ct.Eval(t.Context(), nil); got != "default" || !ok || e != nil {
		t.Fatalf("wildcard=%v %v %v", got, ok, e)
	}
	nullable := cel.NewTypeEnv().Declare("x", cel.Type{Kind: cel.KindDouble, Nullable: true})
	ct = compile(cel.HitFirst, nullable, low, wildcard)
	for _, tc := range []struct {
		vars map[string]any
		want string
	}{{nil, "default"}, {map[string]any{"x": nil}, "low"}, {map[string]any{"x": 100.1}, "default"}} {
		if got, ok, e := ct.Eval(t.Context(), tc.vars); got != tc.want || !ok || e != nil {
			t.Fatalf("nullable %v: %v %v %v", tc.vars, got, ok, e)
		}
	}
	ct = compile(cel.HitUnique, cel.NewTypeEnv().Declare("x", cel.TypeUint), low, high)
	for _, x := range []any{nil, -1, 0.5, math.NaN(), math.Inf(1)} {
		if _, ok, e := ct.Eval(t.Context(), map[string]any{"x": x}); e != nil || ok {
			t.Errorf("invalid unsigned input %v matched=%v err=%v", x, ok, e)
		}
	}
}
