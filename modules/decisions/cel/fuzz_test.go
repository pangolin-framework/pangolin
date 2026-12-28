package cel_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
)

func FuzzCELParseTypeCheckEvalAndSQL(f *testing.F) {
	f.Add(`age >= 18 && tier != "STD"`)
	f.Add(`name.contains("100%_\\")`)
	f.Add(`tags.exists(x, x == "a")`)
	f.Add(`(((1 + 2)))`)
	env := sampleEnv()
	cols := cel.ColumnMap{"age": {Column: "age"}, "tier": {Column: "tier", Nullable: true}, "name": {Column: "name", Nullable: true}}
	f.Fuzz(func(t *testing.T, src string) {
		prog, err := cel.Compile(src, cel.CompileOptions{Env: env})
		if err != nil {
			return
		}
		_, _ = prog.Eval(context.Background(), map[string]any{"age": int64(20), "tier": "VIP", "name": "abc", "active": true, "tags": []any{"a"}})
		_, _ = cel.CompilePredicateSQL(prog, cols)
	})
}

func FuzzDMNTableUnaryTestAndAnalysis(f *testing.F) {
	f.Add("[10..20)", "VIP")
	f.Add(">= 100", `"GOLD", "VIP"`)
	f.Add("not(5)", "-")
	env := sampleEnv()
	f.Fuzz(func(t *testing.T, numCell, strCell string) {
		_, _ = cel.CompileDecisionTable(cel.DecisionTableSpec{
			HitPolicy: cel.HitFirst,
			Inputs:    []string{"age", "tier"},
			Outputs:   []string{"out"},
			Rules:     []cel.TableRule{{Inputs: []string{numCell, strCell}, Outputs: []any{"ok"}}},
		}, env)
	})
}

func BenchmarkCELEvalAndDMNTable(b *testing.B) {
	env := sampleEnv()
	prog, err := cel.Compile(`age >= 18 && tier in ["VIP", "GOLD"] && name.startsWith("A")`, cel.CompileOptions{Env: env})
	if err != nil {
		b.Fatal(err)
	}
	vars := map[string]any{"age": int64(30), "tier": "VIP", "name": "Alice"}
	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		if _, err := prog.Eval(ctx, vars); err != nil {
			b.Fatal(err)
		}
	}
}
