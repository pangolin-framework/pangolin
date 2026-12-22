package schema_test

import (
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
)

func TestSchemaCompileTypeAndHelpers(t *testing.T) {
	type sample struct {
		Name  string  `json:"name" jsonschema:"required,minLength=1,maxLength=20"`
		Count int     `json:"count" jsonschema:"minimum=0,maximum=10"`
		Score float64 `json:"score"`
		Flag  bool    `json:"flag"`
		Opt   *string `json:"opt"`
		Tags  []string `json:"tags"`
	}
	cs, err := schema.CompileType(reflect.TypeOf(sample{}))
	if err != nil || cs.Hash == "" {
		t.Fatalf("CompileType failed: %v", err)
	}
	cloned := cs.Clone()
	if cloned.Hash != cs.Hash {
		t.Fatal("Clone mismatch")
	}
	raw, err := schema.CanonicalJSONBytes([]byte(`{"flag":true,"count":1,"name":"ok","score":1.5,"opt":"v","tags":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateOutput(cs, raw); err != nil {
		t.Fatalf("ValidateOutput failed: %v", err)
	}
	if _, err := schema.CanonicalJSON(func() {}); err == nil {
		t.Fatal("expected error for func")
	}
}
