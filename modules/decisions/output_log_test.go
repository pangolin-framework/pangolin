package decisions_test

import (
	"context"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestOutputLog(t *testing.T) {
	c := bindTenant(t, "t-1")
	logs := decisions.NewMemoryLogStore()
	d, e := decisions.NewService(decisions.Config{LogStore: logs})
	must(t, e)
	type output struct {
		Reference string `json:"reference" decision:"sensitive"`
		Picture   []byte `json:"picture"`
	}
	sp, e := decisions.Define[bool, output]("sample.result", decisions.WithLogPolicy(decisions.LogAll))
	must(t, e)
	sp = sp.WithFallback(func(_ context.Context, _ bool) (output, *float64, error) {
		return output{"test-value", []byte("test-bytes")}, nil, nil
	})
	must(t, decisions.RegisterSpec(d, sp))
	result := decisions.Evaluate(c, d, sp, true)
	must(t, result.Err())
	if result.Value.Reference != "test-value" {
		t.Fatal("redaction modified actual output")
	}
	batch := decisions.EvaluateBatch(c, d, sp, []bool{true})
	dynamic := d.EvaluateDynamic(c, sp.Declaration().Name, []byte("true"))
	for _, id := range []string{result.DecisionID, batch[0].DecisionID, dynamic.DecisionID} {
		rec, ok, e := logs.GetLog(c, id)
		must(t, e)
		if !ok {
			t.Fatal("missing log")
		}
		if strings.Contains(string(rec.OutputRedacted), "test-value") || strings.Contains(string(rec.OutputRedacted), "dGVzdC1ieXRlcw==") || !strings.Contains(string(rec.OutputRedacted), "sha256") {
			t.Errorf("logged %s", rec.OutputRedacted)
		}
	}
}
