package schema_test

import (
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
)

type queryDTO struct {
	Name  string `json:"name" jsonschema:"required,minLength=1"`
	Count int    `json:"count,omitempty" jsonschema:"minimum=0,maximum=10"`
}

func (q queryDTO) Validate() error {
	if q.Count > 10 {
		return errors.New("count too large")
	}
	return nil
}

func TestSchemaReexportsCompileAndDecode(t *testing.T) {
	c, err := schema.Compile[queryDTO]()
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if c.Hash == "" {
		t.Fatal("empty hash")
	}
	got, err := schema.DecodeStrict[queryDTO]([]byte(`{"name":"alpha","count":3}`), 1024)
	if err != nil || got.Name != "alpha" || got.Count != 3 {
		t.Fatalf("DecodeStrict: %+v err=%v", got, err)
	}
	if err := schema.ValidateOutput(c, []byte(`{"name":"alpha","count":3}`)); err != nil {
		t.Fatalf("ValidateOutput: %v", err)
	}
	if _, err := schema.DecodeStrict[queryDTO]([]byte(`{"name":"a","NAME":"b"}`), 1024); !errors.Is(err, schema.ErrMalformedJSON) {
		t.Fatalf("expected ErrMalformedJSON for folded key collision, got %v", err)
	}
	if _, err := schema.DecodeStrict[queryDTO]([]byte(`{"name":"a","count":99}`), 1024); !errors.Is(err, schema.ErrValidation) {
		t.Fatalf("expected ErrValidation, got %v", err)
	}
	if _, err := schema.CanonicalJSON(map[string]int{"b": 2, "a": 1}); err != nil {
		t.Fatalf("CanonicalJSON: %v", err)
	}
}
