package jsonschema_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

type moneyVO struct {
	Amount int64
}

func (moneyVO) JSONSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"amount": map[string]any{"type": "integer", "minimum": 0},
		},
		"required": []string{"amount"},
	}
}

type sampleInput struct {
	Keyword string    `json:"keyword" jsonschema:"required,minLength=1,maxLength=32,description=search keyword"`
	Limit   *int      `json:"limit,omitempty" jsonschema:"minimum=1,maximum=100"`
	Status  string    `json:"status,omitempty" jsonschema:"enum=open|closed"`
	Since   time.Time `json:"since"`
	Budget  moneyVO   `json:"budget"`
}

func (s sampleInput) Validate() error {
	if strings.TrimSpace(s.Keyword) == "" {
		return errors.New("blank keyword")
	}
	return nil
}

type badAny struct {
	X any `json:"x"`
}

type badMap struct {
	M map[string]string `json:"m"`
}

type badCycle struct {
	Name string    `json:"name"`
	Next *badCycle `json:"next"`
}

type opaqueCustom struct{ raw string }

func (o *opaqueCustom) UnmarshalText(b []byte) error {
	o.raw = string(b)
	return nil
}

type badOpaque struct {
	Value opaqueCustom `json:"value"`
}

func TestCompileStrictAndMCPProjections(t *testing.T) {
	compiled, err := jsonschema.Compile[sampleInput]()
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if compiled.Hash == "" {
		t.Fatal("expected non-empty schema hash")
	}
	if compiled.MCP["additionalProperties"] != false {
		t.Fatalf("expected MCP additionalProperties=false, got %v", compiled.MCP["additionalProperties"])
	}
	reqStrict, _ := compiled.Strict["required"].([]string)
	if len(reqStrict) != 5 {
		t.Fatalf("strict mode must require all 5 properties, got %v", reqStrict)
	}
	props := compiled.Strict["properties"].(map[string]any)
	limitSchema := props["limit"].(map[string]any)
	if _, ok := limitSchema["type"].([]any); !ok {
		t.Fatalf("expected nullable array type for optional limit, got %#v", limitSchema["type"])
	}
	budgetSchema := props["budget"].(map[string]any)
	if budgetSchema["additionalProperties"] != false {
		t.Fatalf("expected strict nested Provider object additionalProperties=false, got %#v", budgetSchema)
	}
	sinceSchema := props["since"].(map[string]any)
	if sinceSchema["format"] != "date-time" {
		t.Fatalf("expected date-time format for time.Time, got %#v", sinceSchema)
	}
	statusSchema := props["status"].(map[string]any)
	if _, ok := statusSchema["anyOf"].([]any); !ok {
		t.Fatalf("expected nullable anyOf for optional enum in strict mode, got %#v", statusSchema)
	}
}

func TestCompileRejectsUnsupportedTypes(t *testing.T) {
	for _, tc := range []struct {
		name string
		fn   func() (jsonschema.Compiled, error)
		want string
	}{
		{"any", jsonschema.Compile[badAny], "$.x"},
		{"map", jsonschema.Compile[badMap], "$.m"},
		{"cycle", jsonschema.Compile[badCycle], "$.next"},
		{"opaque", jsonschema.Compile[badOpaque], "$.value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.fn()
			if !errors.Is(err, jsonschema.ErrUnsupportedType) {
				t.Fatalf("want ErrUnsupportedType, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected field path %q in error %q", tc.want, err.Error())
			}
		})
	}
}

func TestDecodeStrictRejections(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		max  int64
		want error
	}{
		{"empty", "   ", 1024, jsonschema.ErrMalformedJSON},
		{"null", "null", 1024, jsonschema.ErrMalformedJSON},
		{"duplicate_exact", `{"keyword":"a","keyword":"b"}`, 1024, jsonschema.ErrMalformedJSON},
		{"duplicate_fold", `{"keyword":"a","Keyword":"b"}`, 1024, jsonschema.ErrMalformedJSON},
		{"unknown_field", `{"keyword":"a","extra":1}`, 1024, jsonschema.ErrMalformedJSON},
		{"trailing_token", `{"keyword":"a"} {}`, 1024, jsonschema.ErrMalformedJSON},
		{"oversize", `{"keyword":"abcdef"}`, 8, jsonschema.ErrBodyTooLarge},
		{"validate_fail", `{"keyword":"   "}`, 1024, jsonschema.ErrValidation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jsonschema.DecodeStrict[sampleInput]([]byte(tc.raw), tc.max)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
	valid, err := jsonschema.DecodeStrict[sampleInput]([]byte(`{"keyword":"pangolin","since":"2026-12-22T00:00:00Z","budget":{"Amount":10}}`), 1024)
	if err != nil || valid.Keyword != "pangolin" {
		t.Fatalf("unexpected decode result: %+v err=%v", valid, err)
	}
}

func TestCanonicalJSONAndValidateOutput(t *testing.T) {
	c, err := jsonschema.Compile[sampleInput]()
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	a, err := jsonschema.CanonicalJSONBytes([]byte(`{"b":1,"a":2}`))
	if err != nil {
		t.Fatalf("CanonicalJSONBytes: %v", err)
	}
	if string(a) != `{"a":2,"b":1}` {
		t.Fatalf("unexpected canonical output: %s", string(a))
	}
	if err := jsonschema.ValidateOutput(c, []byte(`{"keyword":"ok","since":"2026-12-22T00:00:00Z","budget":{"amount":5}}`)); err != nil {
		t.Fatalf("expected valid output, got %v", err)
	}
	if err := jsonschema.ValidateOutput(c, []byte(`{"keyword":"ok","since":"2026-12-22T00:00:00Z","budget":{"amount":5},"extra":1}`)); !errors.Is(err, jsonschema.ErrValidation) {
		t.Fatalf("expected ErrValidation for extra field, got %v", err)
	}
}
