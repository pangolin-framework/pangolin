package jsonschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

type oaOpaque struct{}

func (*oaOpaque) UnmarshalJSON([]byte) error { return nil }

type oaBadProvider struct{}

func (oaBadProvider) JSONSchema() map[string]any { return nil }

type oaUnexpEmbed struct {
	HiddenID string `json:"hidden_id"`
}

type oaPtrEmbed struct {
	PtrField string `json:"ptr_field"`
}

type oaBadTag struct {
	A string `json:"a" jsonschema:"minLength=nope"`
}

type oaCycleEmbed struct {
	*oaCycleEmbed
}

type oaOpaqueHolder struct {
	O oaOpaque `json:"o"`
}

type oaBadProvHolder struct {
	P *oaBadProvider `json:"p"`
}

type oaNumHolder struct {
	N json.Number `json:"n"`
}

type oaUnexpCycle struct {
	*oaUnexpCycleInner
}

type oaUnexpCycleInner struct {
	X string `json:"x"`
}

type oaProvider struct{}

func (oaProvider) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "format": "uuid"}
}

type oaEmbedded struct {
	ID string `json:"id" jsonschema:"description=Unique ID,minLength=1"`
}

type oaSample struct {
	oaEmbedded
	oaUnexpEmbed
	*oaPtrEmbed
	Name    string            `json:"name"`
	Count   int64             `json:"count,omitempty"`
	Score   float64           `json:"score,omitempty"`
	Active  bool              `json:"active"`
	Tags    []string          `json:"tags,omitempty"`
	Fixed   [2]int            `json:"fixed"`
	Meta    map[string]any    `json:"meta,omitempty"`
	At      time.Time         `json:"at"`
	Num     json.Number       `json:"num,omitempty"`
	Ref     *oaProvider       `json:"ref,omitempty"`
	Ignored string            `json:"-"`
	hidden  string            //nolint:unused
	Note    *string           `json:"note,omitempty" jsonschema:"required"`
	FixedV  oaProvider        `json:"fixed_v"`
	Extra   map[string]string `json:"extra,omitempty"`
}

type oaCycle struct {
	Next *oaCycle `json:"next"`
}

type oaBadMap struct {
	M map[int]string `json:"m"`
}

type oaBadChan struct {
	C chan int `json:"c"`
}

func TestCompileOpenAPISchemasAndErrors(t *testing.T) {
	s, err := CompileOpenAPI[oaSample]()
	if err != nil {
		t.Fatalf("CompileOpenAPI: %v", err)
	}
	if s["type"] != "object" || s["additionalProperties"] != false {
		t.Fatalf("unexpected root schema: %+v", s)
	}
	props := s["properties"].(map[string]any)
	if props["id"].(map[string]any)["description"] != "Unique ID" {
		t.Fatalf("missing embedded field description: %+v", props["id"])
	}
	if props["meta"].(map[string]any)["type"] != "object" {
		t.Fatalf("expected map[string]any object schema: %+v", props["meta"])
	}
	if props["fixed"].(map[string]any)["minItems"] != 2 {
		t.Fatalf("expected array minItems=2: %+v", props["fixed"])
	}
	if props["ref"].(map[string]any)["type"] == nil && props["ref"].(map[string]any)["anyOf"] == nil {
		t.Fatalf("expected nullable provider ref schema: %+v", props["ref"])
	}
	if _, ok := props["Ignored"]; ok {
		t.Fatal("json:\"-\" field must be excluded")
	}

	// Root slice and root any are supported in OpenAPI mode.
	sliceSchema, err := CompileOpenAPI[[]string]()
	if err != nil || sliceSchema["type"] != "array" {
		t.Fatalf("CompileOpenAPI slice: %+v err=%v", sliceSchema, err)
	}
	anySchema, err := CompileOpenAPIType(reflect.TypeOf((*any)(nil)).Elem())
	if err != nil || len(anySchema) != 0 {
		t.Fatalf("CompileOpenAPI any: %+v err=%v", anySchema, err)
	}

	// Invalid inputs fail closed.
	if _, err := CompileOpenAPIType(nil); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for nil type, got %v", err)
	}
	if _, err := CompileOpenAPI[oaCycle](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for cycle, got %v", err)
	}
	if _, err := CompileOpenAPI[oaBadMap](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for non-string map key, got %v", err)
	}
	if _, err := CompileOpenAPI[oaBadChan](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for chan, got %v", err)
	}
	dupType := reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeOf(""), Tag: `json:"same"`},
		{Name: "B", Type: reflect.TypeOf(""), Tag: `json:"same"`},
	})
	if _, err := CompileOpenAPIType(dupType); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for duplicate tag, got %v", err)
	}
	if _, err := CompileOpenAPI[oaBadTag](); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for bad jsonschema tag, got %v", err)
	}
	if _, err := CompileOpenAPI[oaOpaqueHolder](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for opaque custom unmarshaler, got %v", err)
	}
	if _, err := CompileOpenAPI[oaCycleEmbed](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for recursive embed, got %v", err)
	}
	if _, err := CompileOpenAPI[oaBadProvHolder](); err == nil {
		t.Fatal("expected error for nil-returning pointer Provider")
	}
	if _, err := CompileOpenAPI[[]chan int](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for slice of chan, got %v", err)
	}
	if _, err := CompileOpenAPI[map[string]chan int](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for map of chan, got %v", err)
	}
	if _, err := CompileOpenAPI[*chan int](); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("expected ErrUnsupportedType for ptr to chan, got %v", err)
	}
	if sNum, err := CompileOpenAPI[oaNumHolder](); err != nil || sNum["properties"].(map[string]any)["n"].(map[string]any)["type"] != "number" {
		t.Fatalf("expected number schema for json.Number, got %+v err=%v", sNum, err)
	}
	if _, err := CompileOpenAPI[oaUnexpCycle](); err != nil {
		t.Fatalf("expected valid unexported embedded struct, got %v", err)
	}
}
