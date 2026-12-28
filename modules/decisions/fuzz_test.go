package decisions_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions"
)

func FuzzRedactionAndDottedName(f *testing.F) {
	f.Add("credit.approval.tier", `{"password":"abc","nested":{"token":"t","v":1}}`)
	f.Add("bad..name", `not-json`)
	f.Add("", `[]`)
	f.Fuzz(func(t *testing.T, name, rawJSON string) {
		_ = decisions.ValidDottedName(name)
		_, _ = decisions.RedactJSON([]byte(rawJSON), []string{"custom"})
	})
}

func BenchmarkEvaluate(b *testing.B) {
	ctx := bindTenant(&testing.T{}, "t-bench")
	svc, err := decisions.NewService(decisions.Config{})
	if err != nil {
		b.Fatal(err)
	}
	spec, err := decisions.Define[struct{ Amount int }, bool]("bench.rule")
	if err != nil {
		b.Fatal(err)
	}
	spec = spec.WithFallback(func(_ context.Context, in struct{ Amount int }) (bool, *float64, error) {
		return in.Amount > 10, nil, nil
	})
	_ = decisions.RegisterSpec(svc, spec)
	b.ResetTimer()
	for range b.N {
		res := decisions.Evaluate(ctx, svc, spec, struct{ Amount int }{Amount: 42})
		if !res.IsDetermined() {
			b.Fatal("expected determined")
		}
	}
}
