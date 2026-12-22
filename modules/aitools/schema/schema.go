// Package schema exposes strict JSON decoding, canonical JSON encoding, and
// dual JSON Schema compilation (MCP 2020-12 and LLM strict structured outputs)
// for tool definitions without importing transport/http, modules/ai, or modules/mcp.
package schema

import (
	"reflect"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

var (
	ErrInvalidSchema   = jsonschema.ErrInvalidSchema
	ErrUnsupportedType = jsonschema.ErrUnsupportedType
	ErrValidation      = jsonschema.ErrValidation
	ErrMalformedJSON   = jsonschema.ErrMalformedJSON
	ErrBodyTooLarge    = jsonschema.ErrBodyTooLarge
)

// JSONSchemaProvider is implemented by ADR22 value objects or custom types
// that declare an explicit JSON Schema representation.
type JSONSchemaProvider = jsonschema.Provider

// CompiledSchema holds immutable MCP and LLM-strict schema projections plus hash.
type CompiledSchema = jsonschema.Compiled

// Compile compiles T's object schema for MCP and LLM strict projections.
func Compile[T any]() (CompiledSchema, error) {
	return jsonschema.Compile[T]()
}

// CompileType compiles t's object schema for MCP and LLM strict projections.
func CompileType(t reflect.Type) (CompiledSchema, error) {
	return jsonschema.CompileType(t)
}

// DecodeStrict strictly decodes raw JSON bytes into T and calls Validate() if implemented.
func DecodeStrict[T any](raw []byte, maxBytes int64) (T, error) {
	return jsonschema.DecodeStrict[T](raw, maxBytes)
}

// CanonicalJSON marshals v into deterministic canonical JSON bytes.
func CanonicalJSON(v any) ([]byte, error) {
	return jsonschema.CanonicalJSON(v)
}

// CanonicalJSONBytes canonicalizes raw JSON bytes and rejects duplicate/folded keys.
func CanonicalJSONBytes(raw []byte) ([]byte, error) {
	return jsonschema.CanonicalJSONBytes(raw)
}

// ValidateOutput validates raw JSON bytes against c's MCP JSON Schema.
func ValidateOutput(c CompiledSchema, raw []byte) error {
	return jsonschema.ValidateOutput(c, raw)
}
