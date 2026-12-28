package cel_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func TestCELCoverageOperatorsGraphsDMNAndVersioning(t *testing.T) {
	ctx := context.Background()
	env, err := cel.EnvFromJSONSchema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"n":    map[string]any{"type": "integer"},
			"f":    map[string]any{"type": "number"},
			"s":    map[string]any{"type": []any{"string", "null"}},
			"b":    map[string]any{"type": "boolean"},
			"arr":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
			"obj":  map[string]any{"type": "object", "properties": map[string]any{"k": map[string]any{"type": "string"}}},
			"dict": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{
		"n": int64(10), "f": 2.5, "s": "Hello World", "b": true,
		"arr": []any{int64(1), int64(2), int64(3)},
		"obj": map[string]any{"k": "v"}, "dict": map[string]any{"x": "y"},
	}
	exprs := []string{
		`n + 5 == 15 && n - 3 == 7 && n * 2 == 20 && n % 3 == 1`,
		`f + 0.5 == 3.0 && -n == -10`,
		`s.startsWith("Hello") && s.endsWith("World") && s.contains("lo Wo")`,
		`s.lower() == "hello world" && s.upper() == "HELLO WORLD" && s.trim() == "Hello World"`,
		`s.size() == 11 && size(arr) == 3 && arr[1] == 2 && dict["x"] == "y" && obj.k == "v"`,
		`arr.all(x, x > 0) && arr.exists(x, x == 2) && arr.exists_one(x, x == 3)`,
		`arr.filter(x, x >= 2).size() == 2 && arr.map(x, x * 2)[0] == 2`,
		`b ? "yes" : "no"`,
		`string(123) == "123" && int("42") == 42 && double(3) == 3.0`,
		`n in [10, 20] && !(n in [1, 2])`,
		`has(obj.k)`,
	}
	for _, ex := range exprs {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile(%s): %v", ex, err)
		}
		if _, err := p.Eval(ctx, vars); err != nil {
			t.Fatalf("Eval(%s): %v", ex, err)
		}
	}
	// Dynamic env & type helper coverage.
	dynEnv := cel.NewDynamicEnv()
	dp, err := cel.Compile(`foo + 1 == 2`, cel.CompileOptions{Env: dynEnv, AllowDyn: true})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := dp.Eval(ctx, map[string]any{"foo": int64(1)}); err != nil || out != true {
		t.Fatalf("dyn eval = (%v, %v)", out, err)
	}
	if cel.TypeString.String() == "" || !cel.TypeInt.Compatible(cel.TypeInt) {
		t.Fatal("type helpers mismatch")
	}

	// SQL transpilation additional paths: nested field, bool literal, null IN, negated non-nullable string.
	cols := cel.ColumnMap{
		"obj.k": {Column: "obj_k", Nullable: false},
		"s":     {Column: "s_col", Nullable: true},
		"n":     {Column: "n_col", Nullable: false},
	}
	for _, ex := range []string{
		`true`,
		`!false`,
		`obj.k == "v"`,
		`s in ["a", null]`,
		`!(s in ["a", null])`,
		`n != 5 && n < 20 && n <= 10 && n > 1 && n >= 10`,
		`s.startsWith("a") && s.endsWith("b")`,
	} {
		p, err := cel.Compile(ex, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("Compile SQL %s: %v", ex, err)
		}
		sp, err := cel.CompilePredicateSQL(p, cols)
		if err != nil {
			t.Fatalf("CompilePredicateSQL %s: %v", ex, err)
		}
		if _, _, err := sp.ToSQL(database.PostgresDialect); err != nil {
			t.Fatalf("ToSQL %s: %v", ex, err)
		}
		wb := database.NewWhereBuilder(database.MySQLDialect, "")
		sp.Apply(wb)
	}
	if _, err := cel.CompilePredicateSQL(nil, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatal("expected ErrNotSQLTranspilable on nil prog")
	}

	// DMN TableRule coverage: Collect sum/min/max/count, RuleOrder, Any, multi-output.
	for _, tc := range []struct {
		pol cel.HitPolicy
		op  cel.CollectOp
	}{
		{cel.HitRuleOrder, ""},
		{cel.HitCollect, cel.CollectList},
		{cel.HitCollect, cel.CollectSum},
		{cel.HitCollect, cel.CollectMin},
		{cel.HitCollect, cel.CollectMax},
		{cel.HitCollect, cel.CollectCount},
	} {
		ct, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: tc.pol, CollectOp: tc.op,
			Inputs: []string{"n"}, Outputs: []string{"score"},
			Rules: []cel.TableRule{
				{Inputs: []string{">= 0"}, Outputs: []any{float64(5)}},
				{Inputs: []string{"(5..20]"}, Outputs: []any{float64(10)}},
			},
		}, env)
		if err != nil {
			t.Fatalf("CompileDecisionTable %s/%s: %v", tc.pol, tc.op, err)
		}
		if _, _, err := ct.Eval(ctx, map[string]any{"n": int64(10)}); err != nil {
			t.Fatalf("Eval %s/%s: %v", tc.pol, tc.op, err)
		}
		// Unmatched input path.
		if _, _, err := ct.Eval(ctx, map[string]any{"n": int64(-100)}); err != nil {
			t.Fatalf("Eval miss %s/%s: %v", tc.pol, tc.op, err)
		}
	}

	// Versioning: DeleteTestCase, ListTestCases, Rollback, Capabilities, ValidateDeclaration, LookupPublished.
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms := cel.NewMemoryStore()
	mgr, err := cel.NewManager(ms, clk, cel.DefaultCostLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}
	v1, err := mgr.SaveDraft(ctx, "t-1", "r.ver", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "n > 0"}, "alice")
	if err != nil || v1.Version != 1 {
		t.Fatal(err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "r.ver", CaseID: "c1", Name: "pos", InputJSON: json.RawMessage(`{"n":5}`), ExpectedOutputJSON: json.RawMessage(`true`)})
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{TenantID: "t-1", DecisionName: "r.ver", CaseID: "c2", Name: "del", InputJSON: json.RawMessage(`{"n":1}`), ExpectedOutputJSON: json.RawMessage(`true`)})
	if err := mgr.DeleteTestCase(ctx, "t-1", "r.ver", "c2"); err != nil {
		t.Fatal(err)
	}
	if list, err := mgr.ListTestCases(ctx, "t-1", "r.ver"); err != nil || len(list) != 1 {
		t.Fatalf("ListTestCases = (%+v, %v)", list, err)
	}
	if _, err := mgr.Publish(ctx, "t-1", "r.ver", 1, schema); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.LookupPublished(ctx, "t-1", "r.ver"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SaveDraft(ctx, "t-1", "r.ver", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "n >= 1"}, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Publish(ctx, "t-1", "r.ver", 2, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Rollback(ctx, "t-1", "r.ver", 1, schema); err != nil {
		t.Fatal(err)
	}
	_ = mgr.Capabilities()
}
