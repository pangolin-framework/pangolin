package jsonschema_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

func TestOpenAPIByteSliceWireType(t *testing.T) {
	type binary []byte
	got, err := jsonschema.CompileOpenAPI[binary]()
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(binary{1, 2, 3})
	if string(wire) != "\"AQID\"" || !reflect.DeepEqual(got["type"], []any{"string", "null"}) || got["contentEncoding"] != "base64" {
		t.Fatalf("wire=%s schema=%v", wire, got)
	}
	fixed, err := jsonschema.CompileOpenAPI[[3]byte]()
	if err != nil || fixed["type"] != "array" {
		t.Fatalf("array: %v %v", fixed, err)
	}
}

func TestOpenAPIRejectsRecursiveContainers(t *testing.T) {
	type tree []tree
	type index map[string]index
	type link *link
	for _, compile := range []func() (map[string]any, error){jsonschema.CompileOpenAPI[tree], jsonschema.CompileOpenAPI[index], jsonschema.CompileOpenAPI[link]} {
		if _, err := compile(); !errors.Is(err, jsonschema.ErrUnsupportedType) {
			t.Fatalf("recursive type: %v", err)
		}
	}
	type leaf []string
	if _, err := jsonschema.CompileOpenAPI[struct{ A, B leaf }](); err != nil {
		t.Fatal(err)
	}
}
