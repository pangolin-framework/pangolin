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

func TestAnonymousRedactionBeforeFlattening(t *testing.T) {
	type Detail struct {
		Ref string `json:"ref"`
	}
	type Public struct {
		Title string `json:"title"`
	}
	type Embedded struct {
		*Detail `decision:"sensitive"`
		Public
	}
	type Output struct {
		Nested Embedded `json:"nested"`
		Detail `pii:"sensitive"`
	}
	c := bindTenant(t, "t-1")
	logs := decisions.NewMemoryLogStore()
	d, e := decisions.NewService(decisions.Config{LogStore: logs})
	must(t, e)
	sp, e := decisions.Define[Output, Output]("sample.embedded")
	must(t, e)
	sp = sp.WithFallback(func(_ context.Context, in Output) (Output, *float64, error) { return in, nil, nil })
	must(t, decisions.RegisterSpec(d, sp))
	in := Output{Embedded{&Detail{"hidden-pointer"}, Public{"visible"}}, Detail{"hidden-value"}}
	result := decisions.Evaluate(c, d, sp, in)
	must(t, result.Err())
	if result.Value.Nested.Ref != "hidden-pointer" {
		t.Fatal("redaction mutated result")
	}
	rec, ok, e := logs.GetLog(c, result.DecisionID)
	must(t, e)
	if !ok {
		t.Fatal("missing log")
	}
	for _, payload := range []string{string(rec.InputRedacted), string(rec.OutputRedacted)} {
		if strings.Contains(payload, "hidden") || !strings.Contains(payload, "visible") || !strings.Contains(payload, "***") {
			t.Errorf("log=%s", payload)
		}
	}
	type Blob struct{ Data string }
	type Container struct {
		*Blob `decision:"binary"`
	}
	for _, v := range []Container{{&Blob{"hidden"}}, {nil}} {
		red, e := decisions.RedactValue(v, nil)
		must(t, e)
		if d, ok := red.(map[string]any)["Blob"].(decisions.BinaryDigest); !ok || (d.Length == 0) != (v.Blob == nil) {
			t.Errorf("binary=%v", red)
		}
	}
}
