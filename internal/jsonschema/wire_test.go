package jsonschema_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

func TestOpenAPIStringTagAndNilBytes(t *testing.T) {
	type dto struct {
		ID   int64  `json:"id,string"`
		Data []byte `json:"data"`
	}
	wire, _ := json.Marshal(dto{ID: 42})
	schema, err := jsonschema.CompileOpenAPI[dto]()
	if err != nil {
		t.Fatal(err)
	}
	props := schema["properties"].(map[string]any)
	if props["id"].(map[string]any)["type"] != "string" || string(wire) != `{"id":"42","data":null}` {
		t.Fatalf("wire=%s schema=%v", wire, schema)
	}
	data := props["data"].(map[string]any)
	if !reflect.DeepEqual(data["type"], []any{"string", "null"}) || data["contentEncoding"] != "base64" {
		t.Fatalf("wire=%s schema=%v", wire, schema)
	}
}

func TestOpenAPIQuotedScalarPointersAndEmptyBytes(t *testing.T) {
	type dto struct {
		Count *uint  `json:"count,string"`
		Flag  bool   `json:"flag,string"`
		Data  []byte `json:"data"`
	}
	got, err := jsonschema.CompileOpenAPI[dto]()
	if err != nil {
		t.Fatal(err)
	}
	props := got["properties"].(map[string]any)
	if !reflect.DeepEqual(props["count"].(map[string]any)["type"], []any{"string", "null"}) || props["flag"].(map[string]any)["type"] != "string" {
		t.Fatal(props)
	}
	n := uint(7)
	wire, err := json.Marshal(dto{Count: &n, Flag: true, Data: []byte{}})
	if err != nil || string(wire) != `{"count":"7","flag":"true","data":""}` {
		t.Fatalf("wire=%s err=%v", wire, err)
	}
}
