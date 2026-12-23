package jsonschema

import (
	"encoding/json"
	"reflect"
	"testing"
)

type opaqueCustom struct{ V string }

func (o *opaqueCustom) UnmarshalJSON(b []byte) error {
	o.V = string(b)
	return nil
}

func TestInternalSchemaHelpers(t *testing.T) {
	// makeNullable branches: anyOf (with/without null), []any (with/without null), "null", enum, fallback.
	withNull := map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}}
	if got := makeNullable(withNull); len(got["anyOf"].([]any)) != 2 {
		t.Fatal("expected unchanged anyOf with null")
	}
	noNull := map[string]any{"anyOf": []any{map[string]any{"type": "string"}}}
	if got := makeNullable(noNull); len(got["anyOf"].([]any)) != 2 {
		t.Fatal("expected null appended to anyOf")
	}
	arrWithNull := map[string]any{"type": []any{"string", "null"}}
	if got := makeNullable(arrWithNull); len(got["type"].([]any)) != 2 {
		t.Fatal("expected unchanged type array")
	}
	arrNoNull := map[string]any{"type": []any{"string", "integer"}}
	if got := makeNullable(arrNoNull); len(got["type"].([]any)) != 3 {
		t.Fatal("expected null appended to type array")
	}
	if got := makeNullable(map[string]any{"type": "null"}); got["type"] != "null" {
		t.Fatal("expected null unchanged")
	}
	if got := makeNullable(map[string]any{"type": "string", "enum": []any{"a"}}); got["anyOf"] == nil {
		t.Fatal("expected enum wrapped in anyOf")
	}
	if got := makeNullable(map[string]any{"const": 1}); got["anyOf"] == nil {
		t.Fatal("expected fallback wrapped in anyOf")
	}
	if cloneMap(nil) != nil {
		t.Fatal("expected nil cloneMap")
	}
	// matchesType / matchesSingleType branches.
	if !matchesType(nil, "anything") {
		t.Fatal("nil expected type must match")
	}
	if !matchesType([]string{"string", "null"}, nil) {
		t.Fatal("[]string type match failed")
	}
	if matchesType([]string{"string"}, 123) {
		t.Fatal("[]string mismatch should be false")
	}
	if !matchesType([]any{"integer"}, json.Number("42")) {
		t.Fatal("json.Number int failed")
	}
	if !matchesType([]any{"integer"}, json.Number("1e2")) {
		t.Fatal("json.Number sci int failed")
	}
	if !matchesType([]any{"integer"}, json.Number("18446744073709551615")) {
		t.Fatal("json.Number uint64 failed")
	}
	if !matchesType([]any{"number"}, json.Number("3.14")) {
		t.Fatal("json.Number float failed")
	}
	if matchesSingleType("bogus", "x") {
		t.Fatal("unknown type must return false")
	}
	if !matchesType(123, "x") {
		t.Fatal("default matchesType branch")
	}
	// toStringSlice, toFloat, enumEqual.
	if got := toStringSlice([]string{"a", "b"}); len(got) != 2 {
		t.Fatal("toStringSlice([]string) failed")
	}
	if got := toStringSlice([]any{"a", "b"}); len(got) != 2 {
		t.Fatal("toStringSlice([]any) failed")
	}
	if got := toStringSlice([]any{123}); len(got) != 0 {
		t.Fatal("expected empty toStringSlice on non-string")
	}
	if got := toStringSlice(123); got != nil {
		t.Fatal("expected nil toStringSlice on int")
	}
	for _, tc := range []any{int(1), int64(2), float64(3.5), json.Number("4.5")} {
		if _, ok := toFloat(tc); !ok {
			t.Fatalf("toFloat failed for %T", tc)
		}
	}
	if _, ok := toFloat("bad"); ok {
		t.Fatal("expected toFloat failure on string")
	}
	if !enumEqual(map[string]any{"b": 2, "a": 1}, map[string]any{"a": 1, "b": 2}) {
		t.Fatal("expected canonical enumEqual true")
	}
	if enumEqual(func() {}, 1) {
		t.Fatal("expected enumEqual false on unmarshalable")
	}
	// parseSchemaTag branches: empty, whitespace, format, optional, description, unknown.
	opts, err := parseSchemaTag(" , format=email , optional , description=hi ")
	if err != nil || opts.format != "email" || !opts.hasRequired || opts.required {
		t.Fatalf("parseSchemaTag failed: %+v err=%v", opts, err)
	}
	if _, err := parseSchemaTag("unknown_key"); err == nil {
		t.Fatal("expected error for unknown bare tag")
	}
	if _, err := parseSchemaTag("required=bad"); err == nil {
		t.Fatal("expected error for bad required attr")
	}
	// Additional CompileType / ValidateOutput / rejectDuplicateJSONKeys checks.
	if _, err := CompileType(reflect.TypeOf((*opaqueCustom)(nil))); err == nil {
		t.Fatal("expected pointer to opaque Unmarshaler rejected")
	}
	if _, err := CanonicalJSONBytes([]byte(`{"a":{"b":1,"B":2}}`)); err == nil {
		t.Fatal("expected nested folded duplicate key rejected")
	}
	// anyOf validation branches (both match and mismatch).
	anyOfSchema := Compiled{MCP: map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}}}
	if err := ValidateOutput(anyOfSchema, []byte(`"ok"`)); err != nil {
		t.Fatalf("expected anyOf match: %v", err)
	}
	if err := ValidateOutput(anyOfSchema, []byte(`123`)); err == nil {
		t.Fatal("expected anyOf mismatch")
	}
	// CompileType error on invalid Query/Out input/output and ValidateOutput on array min/max/empty.
	if err := ValidateOutput(Compiled{MCP: map[string]any{"type": "object"}}, []byte(`[]`)); err == nil {
		t.Fatal("expected object mismatch")
	}
	// Opaque custom json.Unmarshaler without Provider rejected.
	if _, err := CompileType(reflect.TypeOf(struct {
		O opaqueCustom `json:"o"`
	}{})); err == nil {
		t.Fatal("expected opaque Unmarshaler rejected")
	}
	if isNilValue(nil) != true {
		t.Fatal("expected isNilValue(nil) true")
	}
}
