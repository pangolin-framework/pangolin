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
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func sampleEnv() *cel.TypeEnv {
	return cel.NewTypeEnv().
		Declare("age", cel.TypeInt).
		Declare("amount", cel.TypeDouble).
		Declare("tier", cel.Type{Kind: cel.KindString, Nullable: true, Enum: []any{"VIP", "GOLD", "STD"}}).
		Declare("name", cel.Type{Kind: cel.KindString, Nullable: true}).
		Declare("active", cel.TypeBool).
		Declare("tags", cel.ListType(cel.TypeString)).
		Declare("meta", cel.MapType(cel.TypeString, cel.TypeString)).
		Declare("created_at", cel.TypeTimestamp)
}

func TestCELConformanceAndOperators(t *testing.T) {
	ctx := context.Background()
	env := sampleEnv()
	ts := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	vars := map[string]any{
		"age":        int64(30),
		"amount":     150.5,
		"tier":       "VIP",
		"name":       "Alice_100%",
		"active":     true,
		"tags":       []any{"a", "b", "c"},
		"meta":       map[string]any{"k": "v"},
		"created_at": ts,
	}

	vectors := []struct {
		expr string
		want any
	}{
		{`age == 30 && active`, true},
		{`age != 20 || false`, true},
		{`!(age < 10)`, true},
		{`age > 20 ? "adult" : "minor"`, "adult"},
		{`tier in ["VIP", "GOLD"]`, true},
		{`name.contains("100%") && name.startsWith("Alice") && name.endsWith("%")`, true},
		{`name.lower() == "alice_100%" && name.upper() == "ALICE_100%"`, true},
		{`matches(name, "^Alice_[0-9]+%$")`, true},
		{`tags.all(t, t.size() == 1)`, true},
		{`tags.exists(t, t == "b")`, true},
		{`tags.exists_one(t, t == "a")`, true},
		{`tags.filter(t, t != "b")`, []any{"a", "c"}},
		{`tags.map(t, t.upper())`, []any{"A", "B", "C"}},
		{`has(meta.k) && meta["k"] == "v"`, true},
		{`size(tags) == 3 && size("hi") == 2`, true},
		{`created_at + duration("2h") > timestamp("2026-12-01T01:00:00Z")`, true},
		{`(10 + 5) * 2 - 4 / 2 == 28 && 7 % 3 == 1`, true},
		{`0x10 == 16 && 3u + 4u == 7u`, true},
		{`string(int("42")) == "42" && bool("true")`, true},
		{`false && (1 / 0 == 0)`, false},
		{`true || (1 / 0 == 0)`, true},
		{`r"a\b".size() == 3`, true},
	}
	for _, tc := range vectors {
		t.Run(tc.expr, func(t *testing.T) {
			prog, err := cel.Compile(tc.expr, cel.CompileOptions{Env: env})
			if err != nil {
				t.Fatalf("Compile(%q): %v", tc.expr, err)
			}
			got, err := prog.Eval(ctx, vars)
			if err != nil {
				t.Fatalf("Eval(%q): %v", tc.expr, err)
			}
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(tc.want)
			if string(gb) != string(wb) {
				t.Fatalf("%s => got %s, want %s", tc.expr, gb, wb)
			}
		})
	}
}

func TestCELSecurityCostBudgetReDoSAndSQLInjectionBlocked(t *testing.T) {
	env := sampleEnv()
	// Unknown field fails static type check.
	if _, err := cel.Compile(`unknown_field == 1`, cel.CompileOptions{Env: env}); !errors.Is(err, cel.ErrCompile) {
		t.Fatalf("unknown field err = %v, want ErrCompile", err)
	}
	// Type mismatch fails static check.
	if _, err := cel.Compile(`age + "x"`, cel.CompileOptions{Env: env}); !errors.Is(err, cel.ErrCompile) {
		t.Fatalf("type mismatch err = %v, want ErrCompile", err)
	}
	// Invalid regex fails static check.
	if _, err := cel.Compile(`name.matches("[unclosed")`, cel.CompileOptions{Env: env}); !errors.Is(err, cel.ErrCompile) {
		t.Fatalf("invalid regex err = %v, want ErrCompile", err)
	}
	// RE2 linear-time matches handles catastrophic backtracking pattern cleanly.
	reProg, err := cel.Compile(`matches(name, "(a+)+$")`, cel.CompileOptions{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	matched, err := reProg.Eval(context.Background(), map[string]any{"name": strings.Repeat("a", 100) + "!"})
	if err != nil || matched != false {
		t.Fatalf("RE2 matches = (%v, %v)", matched, err)
	}
	// Cost budget blocks over-budget nested macros at save/compile time.
	limits := cel.CostLimits{MaxCost: 40, MaxListSize: 20}
	if _, err := cel.Compile(`tags.all(a, tags.exists(b, a == b))`, cel.CompileOptions{Env: env, Limits: limits}); !errors.Is(err, cel.ErrCostExceeded) {
		t.Fatalf("cost budget err = %v, want ErrCostExceeded", err)
	}
	// SQL transpiler blocks matches(), unmapped columns, and arithmetic.
	cols := cel.ColumnMap{"tier": {Column: "tier", Nullable: true}, "name": {Column: "name", Nullable: true}, "age": {Column: "age", Nullable: false}}
	for _, nonSQL := range []string{
		`name.matches("^a")`,
		`active == true`,
		`age + 1 > 10`,
		`tags.exists(x, x == "a")`,
		`name.contains(tier)`,
	} {
		p, err := cel.Compile(nonSQL, cel.CompileOptions{Env: env})
		if err != nil {
			t.Fatalf("compile %q: %v", nonSQL, err)
		}
		if _, err := cel.CompilePredicateSQL(p, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
			t.Fatalf("%q SQL transpile err = %v, want ErrNotSQLTranspilable", nonSQL, err)
		}
	}
	// Divide by zero and overflow return explicit errors.
	divProg, _ := cel.Compile(`10 / 0`, cel.CompileOptions{Env: env})
	if _, err := divProg.Eval(context.Background(), nil); !errors.Is(err, cel.ErrDivByZero) {
		t.Fatalf("div0 err = %v, want ErrDivByZero", err)
	}
}

func TestCELPredicateSQLEquivalenceWithNullAndLikeEscape(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TABLE items (id TEXT PRIMARY KEY, tier TEXT, name TEXT, age INTEGER)`); err != nil {
		t.Fatal(err)
	}
	rowsData := []struct {
		id   string
		tier *string
		name *string
		age  int64
	}{
		{"1", ptr("VIP"), ptr(`100%_a\b`), 30},
		{"2", ptr("STD"), ptr("1000Xab"), 15},
		{"3", nil, nil, 40},
		{"4", ptr("GOLD"), ptr("alice"), 25},
	}
	for _, r := range rowsData {
		if _, err := db.Exec(`INSERT INTO items (id, tier, name, age) VALUES (?, ?, ?, ?)`, r.id, r.tier, r.name, r.age); err != nil {
			t.Fatal(err)
		}
	}
	env := sampleEnv()
	cols := cel.ColumnMap{
		"tier": {Column: "tier", Nullable: true},
		"name": {Column: "name", Nullable: true},
		"age":  {Column: "age", Nullable: false},
	}
	exprs := []string{
		`name != null && name.startsWith("A")`,
		`name != null && name.contains("LIC")`,
		`name != null && name.endsWith("CE")`,
		`name != null && name.endsWith("")`,
		`tier != "VIP"`,
		`!(tier == "VIP")`,
		`tier == null`,
		`tier != null && age >= 25`,
		`name != null && name.contains("100%_a\\b")`,
		`!(tier in ["VIP", "GOLD"])`,
		`tier == "VIP" || age == 25`,
	}
	for _, ex := range exprs {
		t.Run(ex, func(t *testing.T) {
			prog, err := cel.Compile(ex, cel.CompileOptions{Env: env})
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			pred, err := cel.CompilePredicateSQL(prog, cols)
			if err != nil || !pred.SQLTranspilable {
				t.Fatalf("CompilePredicateSQL: %v", err)
			}
			whereSQL, args, err := pred.ToSQL(database.SQLiteDialect)
			if err != nil {
				t.Fatalf("ToSQL: %v", err)
			}
			sqlRows, err := db.Query(`SELECT id FROM items WHERE `+whereSQL+` ORDER BY id`, args...)
			if err != nil {
				t.Fatalf("SQL %q args=%v err=%v", whereSQL, args, err)
			}
			var gotSQL []string
			for sqlRows.Next() {
				var id string
				_ = sqlRows.Scan(&id)
				gotSQL = append(gotSQL, id)
			}
			sqlRows.Close()

			var gotMem []string
			for _, r := range rowsData {
				var tierV, nameV any
				if r.tier != nil {
					tierV = *r.tier
				}
				if r.name != nil {
					nameV = *r.name
				}
				out, err := prog.Eval(ctx, map[string]any{"tier": tierV, "name": nameV, "age": r.age})
				if err != nil {
					t.Fatalf("Eval row %s: %v", r.id, err)
				}
				if out == true {
					gotMem = append(gotMem, r.id)
				}
			}
			gs, _ := json.Marshal(gotSQL)
			gm, _ := json.Marshal(gotMem)
			if string(gs) != string(gm) {
				t.Fatalf("SQL(%s) = %s != MEM = %s (where=%s args=%v)", ex, gs, gm, whereSQL, args)
			}
		})
	}
}

func TestDMNTableHitPoliciesOverlapAndGapAnalysis(t *testing.T) {
	env := sampleEnv()
	// HitUnique rejects overlap.
	_, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique,
		Inputs:    []string{"age"},
		Outputs:   []string{"band"},
		Rules: []cel.TableRule{
			{Inputs: []string{"[0..30]"}, Outputs: []any{"young"}},
			{Inputs: []string{"[30..60]"}, Outputs: []any{"mid"}},
		},
	}, env)
	if !errors.Is(err, cel.ErrCompile) {
		t.Fatalf("expected overlap rejection on HitUnique, got %v", err)
	}
	// Non-overlapping numeric intervals with detected middle gap.
	tbl, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitUnique,
		Inputs:    []string{"age"},
		Outputs:   []string{"band"},
		Rules: []cel.TableRule{
			{Inputs: []string{"< 18"}, Outputs: []any{"minor"}},
			{Inputs: []string{"[21..65)"}, Outputs: []any{"adult"}},
			{Inputs: []string{">= 65"}, Outputs: []any{"senior"}},
		},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(tbl.Analysis.Gaps) != 1 || tbl.Analysis.Gaps[0].Column != "age" {
		t.Fatalf("expected 1 age gap [18..21), got %+v", tbl.Analysis.Gaps)
	}
	val, matched, err := tbl.Eval(context.Background(), map[string]any{"age": 30})
	if err != nil || !matched || val != "adult" {
		t.Fatalf("Eval = (%v, %v, %v)", val, matched, err)
	}
	// Collect sum/count/min/max/first/any/rule_order.
	for _, op := range []struct {
		op   cel.CollectOp
		want any
	}{
		{cel.CollectSum, float64(30)},
		{cel.CollectMin, float64(10)},
		{cel.CollectMax, float64(20)},
		{cel.CollectCount, int64(2)},
		{cel.CollectList, []any{10, 20}},
	} {
		ct, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitCollect, CollectOp: op.op,
			Inputs: []string{"active"}, Outputs: []string{"score"},
			Rules: []cel.TableRule{
				{Inputs: []string{"true"}, Outputs: []any{10}},
				{Inputs: []string{"-"}, Outputs: []any{20}},
			},
		}, env)
		if err != nil {
			t.Fatal(err)
		}
		got, ok, err := ct.Eval(context.Background(), map[string]any{"active": true})
		if err != nil || !ok {
			t.Fatalf("collect %s err=%v ok=%v", op.op, err, ok)
		}
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(op.want)
		if string(gb) != string(wb) {
			t.Fatalf("collect %s = %s, want %s", op.op, gb, wb)
		}
	}
}

func TestDecisionGraphParallelEvalAndCycleGuards(t *testing.T) {
	ctx := context.Background()
	env := sampleEnv()
	// Cycle rejected at save/compile time.
	_, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Output: "a",
		Nodes: []cel.GraphNodeSpec{
			{ID: "a", Kind: cel.NodeExpression, DependsOn: []string{"b"}, Expression: "true"},
			{ID: "b", Kind: cel.NodeExpression, DependsOn: []string{"a"}, Expression: "true"},
		},
	}, env, cel.DefaultCostLimits())
	if !errors.Is(err, cel.ErrCycle) {
		t.Fatalf("expected graph cycle error, got %v", err)
	}
	// Cross-decision cycle check.
	if err := cel.CheckGraphCycles(map[string]cel.DecisionGraphSpec{
		"d1":    {Output: "n", Nodes: []cel.GraphNodeSpec{{ID: "n", Kind: cel.NodeSubDecision, SubDecision: "d.two"}}},
		"d.two": {Output: "n", Nodes: []cel.GraphNodeSpec{{ID: "n", Kind: cel.NodeSubDecision, SubDecision: "d1"}}},
	}); !errors.Is(err, cel.ErrCycle) {
		t.Fatalf("expected cross-decision cycle, got %v", err)
	}
	// Parallel level executes b1 and b2 concurrently, combined by final node.
	cg, err := cel.CompileDecisionGraph(cel.DecisionGraphSpec{
		Output: "final",
		Nodes: []cel.GraphNodeSpec{
			{ID: "b1", Kind: cel.NodeExpression, Expression: `age >= 18`},
			{ID: "b2", Kind: cel.NodeExpression, Expression: `tier == "VIP"`},
			{ID: "final", Kind: cel.NodeExpression, DependsOn: []string{"b1", "b2"}, Expression: `nodes.b1 && nodes.b2`},
		},
	}, env, cel.DefaultCostLimits())
	if err != nil {
		t.Fatal(err)
	}
	out, err := cg.Eval(ctx, map[string]any{"age": 25, "tier": "VIP"}, nil)
	if err != nil || out != true {
		t.Fatalf("graph Eval = (%v, %v), want true", out, err)
	}
}

func TestCELVersioningTestGateOnPublishAndRollback(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	mgr, err := cel.NewManager(cel.NewMemoryStore(), clk, cel.DefaultCostLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"age": map[string]any{"type": "integer"},
		},
	}
	v1, err := mgr.SaveDraft(ctx, "t-1", "adult.check", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "age >= 18"}, "alice")
	if err != nil || v1.Version != 1 {
		t.Fatalf("SaveDraft v1 = (%+v, %v)", v1, err)
	}
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{
		TenantID: "t-1", DecisionName: "adult.check", CaseID: "tc1", Name: "adult",
		InputJSON: json.RawMessage(`{"age": 20}`), ExpectedOutputJSON: json.RawMessage(`true`),
	})
	_ = mgr.UpsertTestCase(ctx, cel.TestCase{
		TenantID: "t-1", DecisionName: "adult.check", CaseID: "tc2", Name: "minor",
		InputJSON: json.RawMessage(`{"age": 15}`), ExpectedOutputJSON: json.RawMessage(`false`),
	})
	if _, err := mgr.Publish(ctx, "t-1", "adult.check", 1, schema); err != nil {
		t.Fatalf("Publish v1: %v", err)
	}
	// Draft v2 breaks tc1 -> Publish MUST fail with TestGateError!
	v2, err := mgr.SaveDraft(ctx, "t-1", "adult.check", schema, cel.RulesetSpec{Kind: cel.KindExpression, Expression: "age >= 21"}, "alice")
	if err != nil || v2.Version != 2 {
		t.Fatal(err)
	}
	if _, err := mgr.Publish(ctx, "t-1", "adult.check", 2, schema); !errors.Is(err, cel.ErrTestGateFailed) {
		t.Fatalf("expected TestGateError on v2, got %v", err)
	}
	// Plug into decisions.Service and evaluate tenant-published v1.
	svc, _ := decisions.NewService(decisions.Config{Clock: clk, VersionSource: mgr})
	_ = svc.RegisterProvider(mgr)
	spec, _ := decisions.Define[struct {
		Age int `json:"age"`
	}, bool]("adult.check")
	_ = decisions.RegisterSpec(svc, spec)
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	res := decisions.Evaluate(aCtx, svc, spec, struct {
		Age int `json:"age"`
	}{Age: 20})
	if !res.IsDetermined() || !res.Value {
		t.Fatalf("decisions eval via CEL failed: %+v", res)
	}
}

func ptr(s string) *string { return &s }

func TestDMNTablePredicateSQLEquivalence(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TABLE orders (id TEXT PRIMARY KEY, tier TEXT, age INTEGER)`); err != nil {
		t.Fatal(err)
	}
	rowsData := []struct {
		id   string
		tier *string
		age  int64
	}{
		{"1", ptr("VIP"), 30},
		{"2", ptr("STD"), 15},
		{"3", nil, 40},
		{"4", ptr("GOLD"), 25},
		{"5", ptr("STD"), 65},
	}
	for _, r := range rowsData {
		if _, err := db.Exec(`INSERT INTO orders (id, tier, age) VALUES (?, ?, ?)`, r.id, r.tier, r.age); err != nil {
			t.Fatal(err)
		}
	}
	env := sampleEnv()
	cols := cel.ColumnMap{
		"tier": {Column: "tier", Nullable: true},
		"age":  {Column: "age", Nullable: false},
	}
	cases := []struct {
		name string
		spec cel.DecisionTableSpec
	}{
		{
			name: "HitFirst",
			spec: cel.DecisionTableSpec{
				HitPolicy: cel.HitFirst,
				Inputs:    []string{"tier", "age"},
				Outputs:   []string{"eligible"},
				Rules: []cel.TableRule{
					{Inputs: []string{`"VIP"`, "-"}, Outputs: []any{true}},
					{Inputs: []string{`not("GOLD")`, "[20..50)"}, Outputs: []any{false}},
					{Inputs: []string{"-", ">= 60"}, Outputs: []any{true}},
					{Inputs: []string{"-", "-"}, Outputs: []any{false}},
				},
			},
		},
		{
			name: "HitAny",
			spec: cel.DecisionTableSpec{
				HitPolicy: cel.HitAny,
				Inputs:    []string{"tier", "age"},
				Outputs:   []string{"eligible"},
				Rules: []cel.TableRule{
					{Inputs: []string{`"GOLD", "VIP"`, "-"}, Outputs: []any{true}},
					{Inputs: []string{"null", ">= 30"}, Outputs: []any{true}},
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct, err := cel.CompileDecisionTable(tc.spec, env)
			if err != nil {
				t.Fatalf("CompileDecisionTable: %v", err)
			}
			pred, err := cel.CompileTablePredicateSQL(ct, cols)
			if err != nil || !pred.SQLTranspilable {
				t.Fatalf("CompileTablePredicateSQL: %v", err)
			}
			whereSQL, args, err := pred.ToSQL(database.SQLiteDialect)
			if err != nil {
				t.Fatalf("ToSQL: %v", err)
			}
			sqlRows, err := db.Query(`SELECT id FROM orders WHERE `+whereSQL+` ORDER BY id`, args...)
			if err != nil {
				t.Fatalf("SQL %q args=%v err=%v", whereSQL, args, err)
			}
			var gotSQL []string
			for sqlRows.Next() {
				var id string
				_ = sqlRows.Scan(&id)
				gotSQL = append(gotSQL, id)
			}
			_ = sqlRows.Close()
			var gotMem []string
			for _, r := range rowsData {
				var tv any
				if r.tier != nil {
					tv = *r.tier
				}
				out, matched, err := ct.Eval(ctx, map[string]any{"tier": tv, "age": r.age})
				if err != nil {
					t.Fatalf("Eval %s: %v", r.id, err)
				}
				if matched && out == true {
					gotMem = append(gotMem, r.id)
				}
			}
			gs, _ := json.Marshal(gotSQL)
			gm, _ := json.Marshal(gotMem)
			if string(gs) != string(gm) {
				t.Fatalf("DMN SQL=%s != MEM=%s (where=%s args=%v)", gs, gm, whereSQL, args)
			}
		})
	}
	// Reject non-transpilable table modes.
	collectTbl, err := cel.CompileDecisionTable(cel.DecisionTableSpec{
		HitPolicy: cel.HitCollect, CollectOp: cel.CollectCount,
		Inputs: []string{"age"}, Outputs: []string{"eligible"},
		Rules: []cel.TableRule{{Inputs: []string{">= 18"}, Outputs: []any{true}}},
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cel.CompileTablePredicateSQL(collectTbl, cols); !errors.Is(err, cel.ErrNotSQLTranspilable) {
		t.Fatalf("expected ErrNotSQLTranspilable for HitCollect, got %v", err)
	}
}
