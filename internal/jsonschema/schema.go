// Package jsonschema provides zero-dependency strict JSON decoding,
// canonical JSON encoding, and dual JSON Schema compilation (MCP 2020-12 and
// LLM strict structured-output projections).
package jsonschema

import (
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidSchema indicates a root schema or Provider output is malformed.
	ErrInvalidSchema = errors.New("JSONSCHEMA_INVALID")
	// ErrUnsupportedType indicates a Go type cannot be compiled safely.
	ErrUnsupportedType = errors.New("JSONSCHEMA_UNSUPPORTED_TYPE")
	// ErrValidation indicates decoded data failed Validate() or schema checks.
	ErrValidation = errors.New("JSONSCHEMA_VALIDATION_FAILED")
	// ErrMalformedJSON indicates invalid, empty, null, duplicate-key, unknown-field, or trailing JSON.
	ErrMalformedJSON = errors.New("JSONSCHEMA_MALFORMED")
	// ErrBodyTooLarge indicates the raw JSON payload exceeds configured bounds.
	ErrBodyTooLarge = errors.New("JSONSCHEMA_BODY_TOO_LARGE")
)

// Provider is implemented by value objects (e.g. ADR22 value objects) or custom
// types that supply an explicit JSON Schema without importing this package.
type Provider interface {
	JSONSchema() map[string]any
}

// Compiled holds cached MCP and LLM-strict schema projections and their hash.
type Compiled struct {
	MCP    map[string]any
	Strict map[string]any
	Hash   string
}

// Clone returns a deep copy of Compiled so callers cannot mutate cached schemas.
func (c Compiled) Clone() Compiled {
	return Compiled{
		MCP:    cloneMap(c.MCP),
		Strict: cloneMap(c.Strict),
		Hash:   c.Hash,
	}
}

var (
	providerType        = reflect.TypeOf((*Provider)(nil)).Elem()
	jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
	timeType            = reflect.TypeOf(time.Time{})
	jsonNumberType      = reflect.TypeOf(json.Number(""))
)

// Compile compiles T's object schema for both MCP and strict LLM output modes.
func Compile[T any]() (Compiled, error) {
	return CompileType(reflect.TypeOf((*T)(nil)).Elem())
}

// CompileType compiles t's object schema for both MCP and strict LLM output modes.
func CompileType(t reflect.Type) (Compiled, error) {
	if t == nil {
		return Compiled{}, fmt.Errorf("%w: nil type", ErrInvalidSchema)
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct && !implementsProvider(t) {
		return Compiled{}, fmt.Errorf("%w: root type %s must be a struct or implement JSONSchema() map[string]any", ErrUnsupportedType, t)
	}
	mcpSchema, err := compileValue(t, "$", false, map[reflect.Type]bool{})
	if err != nil {
		return Compiled{}, err
	}
	if typ, _ := mcpSchema["type"].(string); typ != "object" {
		return Compiled{}, fmt.Errorf("%w: root schema for %s must have type \"object\"", ErrInvalidSchema, t)
	}
	strictSchema, err := compileValue(t, "$", true, map[reflect.Type]bool{})
	if err != nil {
		return Compiled{}, err
	}
	canonical, err := CanonicalJSON(map[string]any{
		"mcp":    mcpSchema,
		"strict": strictSchema,
	})
	if err != nil {
		return Compiled{}, fmt.Errorf("%w: %w", ErrInvalidSchema, err)
	}
	sum := sha256.Sum256(canonical)
	return Compiled{
		MCP:    mcpSchema,
		Strict: strictSchema,
		Hash:   hex.EncodeToString(sum[:]),
	}, nil
}

func implementsProvider(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if t.Implements(providerType) {
		return true
	}
	if t.Kind() != reflect.Ptr && reflect.PointerTo(t).Implements(providerType) {
		return true
	}
	return false
}

func hasCustomUnmarshaler(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) {
		return true
	}
	if t.Kind() != reflect.Ptr {
		pt := reflect.PointerTo(t)
		if pt.Implements(jsonUnmarshalerType) || pt.Implements(textUnmarshalerType) {
			return true
		}
	}
	return false
}

func callProvider(t reflect.Type, path string) (map[string]any, error) {
	var val reflect.Value
	if t.Kind() == reflect.Ptr {
		if t.Implements(providerType) {
			val = reflect.New(t.Elem())
		} else {
			return nil, fmt.Errorf("%w: %s: invalid Provider receiver", ErrInvalidSchema, path)
		}
	} else if t.Implements(providerType) {
		val = reflect.Zero(t)
	} else {
		val = reflect.New(t)
	}
	p, ok := val.Interface().(Provider)
	if !ok {
		return nil, fmt.Errorf("%w: %s: type %s does not satisfy Provider", ErrInvalidSchema, path, t)
	}
	raw := p.JSONSchema()
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: %s: Provider %s returned empty schema", ErrInvalidSchema, path, t)
	}
	if _, err := CanonicalJSON(raw); err != nil {
		return nil, fmt.Errorf("%w: %s: Provider %s returned non-JSON-serializable schema: %w", ErrInvalidSchema, path, t, err)
	}
	return cloneMap(raw), nil
}

func compileValue(t reflect.Type, path string, strict bool, active map[reflect.Type]bool) (map[string]any, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: %s: nil type", ErrUnsupportedType, path)
	}
	// Check Provider on the original (possibly pointer) type before unwrapping.
	if implementsProvider(t) && t.Kind() != reflect.Ptr {
		s, err := callProvider(t, path)
		if err != nil {
			return nil, err
		}
		if strict {
			return enforceStrictRecursive(s), nil
		}
		return s, nil
	}
	if t.Kind() == reflect.Ptr {
		inner := t.Elem()
		if implementsProvider(t) {
			s, err := callProvider(t, path)
			if err != nil {
				return nil, err
			}
			if strict {
				s = enforceStrictRecursive(s)
				return makeNullable(s), nil
			}
			return s, nil
		}
		s, err := compileValue(inner, path, strict, active)
		if err != nil {
			return nil, err
		}
		if strict {
			return makeNullable(s), nil
		}
		return s, nil
	}
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}, nil
	}
	if t == jsonNumberType {
		return map[string]any{"type": "number"}, nil
	}
	if hasCustomUnmarshaler(t) {
		return nil, fmt.Errorf("%w: %s: opaque custom unmarshaler type %s must implement JSONSchema() map[string]any", ErrUnsupportedType, path, t)
	}

	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice, reflect.Array:
		elemPath := path + "[]"
		itemSchema, err := compileValue(t.Elem(), elemPath, strict, active)
		if err != nil {
			return nil, err
		}
		s := map[string]any{
			"type":  "array",
			"items": itemSchema,
		}
		if t.Kind() == reflect.Array {
			s["minItems"] = t.Len()
			s["maxItems"] = t.Len()
		}
		return s, nil
	case reflect.Struct:
		if active[t] {
			return nil, fmt.Errorf("%w: %s: recursive type cycle involving %s", ErrUnsupportedType, path, t)
		}
		active[t] = true
		defer delete(active, t)
		return compileStruct(t, path, strict, active)
	case reflect.Interface:
		return nil, fmt.Errorf("%w: %s: interface/any type %s is forbidden", ErrUnsupportedType, path, t)
	case reflect.Map:
		return nil, fmt.Errorf("%w: %s: map type %s is forbidden unless it implements JSONSchema() map[string]any", ErrUnsupportedType, path, t)
	case reflect.Chan, reflect.Func, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
		return nil, fmt.Errorf("%w: %s: type kind %s (%s) is forbidden", ErrUnsupportedType, path, t.Kind(), t)
	default:
		return nil, fmt.Errorf("%w: %s: unsupported kind %s (%s)", ErrUnsupportedType, path, t.Kind(), t)
	}
}

func compileStruct(t reflect.Type, path string, strict bool, active map[reflect.Type]bool) (map[string]any, error) {
	props := map[string]any{}
	required := make([]string, 0)
	if err := collectStructFields(t, path, strict, active, props, &required); err != nil {
		return nil, err
	}
	slices.Sort(required)
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if strict {
		allKeys := make([]string, 0, len(props))
		for k := range props {
			allKeys = append(allKeys, k)
		}
		slices.Sort(allKeys)
		schema["required"] = allKeys
	} else if len(required) > 0 {
		schema["required"] = required
	}
	return schema, nil
}

func collectStructFields(t reflect.Type, path string, strict bool, active map[reflect.Type]bool, props map[string]any, required *[]string) error {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		jsonTag := f.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		name, omitEmpty := parseJSONTag(jsonTag)
		// Inline anonymous embedded structs without explicit JSON field name.
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType && !implementsProvider(ft) && !hasCustomUnmarshaler(ft) {
				if active[ft] {
					return fmt.Errorf("%w: %s.%s: recursive embedded type cycle involving %s", ErrUnsupportedType, path, f.Name, ft)
				}
				active[ft] = true
				err := collectStructFields(ft, path, strict, active, props, required)
				delete(active, ft)
				if err != nil {
					return err
				}
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		if _, dup := props[name]; dup {
			return fmt.Errorf("%w: %s.%s: duplicate JSON field %q", ErrInvalidSchema, path, f.Name, name)
		}
		fieldPath := path + "." + name
		tagOpts, err := parseSchemaTag(f.Tag.Get("jsonschema"))
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidSchema, fieldPath, err)
		}
		fieldSchema, err := compileValue(f.Type, fieldPath, strict, active)
		if err != nil {
			return err
		}
		applySchemaTag(fieldSchema, tagOpts)

		isOptional := f.Type.Kind() == reflect.Ptr || omitEmpty
		if tagOpts.hasRequired {
			isOptional = !tagOpts.required
		}
		if strict {
			if isOptional {
				fieldSchema = makeNullable(fieldSchema)
			}
		} else if !isOptional {
			*required = append(*required, name)
		}
		props[name] = fieldSchema
	}
	return nil
}

func parseJSONTag(tag string) (name string, omitEmpty bool) {
	if tag == "" {
		return "", false
	}
	parts := strings.Split(tag, ",")
	name = parts[0]
	for _, opt := range parts[1:] {
		if opt == "omitempty" || opt == "omitzero" {
			omitEmpty = true
		}
	}
	return name, omitEmpty
}

type schemaTagOptions struct {
	hasRequired bool
	required    bool
	description string
	enum        []string
	format      string
	pattern     string
	hasMinLen   bool
	minLen      int
	hasMaxLen   bool
	maxLen      int
	hasMin      bool
	min         float64
	hasMax      bool
	max         float64
}

func parseSchemaTag(tag string) (schemaTagOptions, error) {
	var opts schemaTagOptions
	if strings.TrimSpace(tag) == "" {
		return opts, nil
	}
	parts := strings.Split(tag, ",")
	for _, raw := range parts {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if item == "required" {
			opts.hasRequired = true
			opts.required = true
			continue
		}
		if item == "optional" {
			opts.hasRequired = true
			opts.required = false
			continue
		}
		key, val, ok := strings.Cut(item, "=")
		if !ok {
			return opts, fmt.Errorf("unknown jsonschema flag %q", item)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "description":
			opts.description = val
		case "enum":
			if val == "" {
				return opts, fmt.Errorf("empty enum directive")
			}
			opts.enum = strings.Split(val, "|")
		case "format":
			opts.format = val
		case "pattern":
			opts.pattern = val
		case "minLength":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return opts, fmt.Errorf("invalid minLength %q", val)
			}
			opts.hasMinLen, opts.minLen = true, n
		case "maxLength":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return opts, fmt.Errorf("invalid maxLength %q", val)
			}
			opts.hasMaxLen, opts.maxLen = true, n
		case "minimum":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return opts, fmt.Errorf("invalid minimum %q", val)
			}
			opts.hasMin, opts.min = true, n
		case "maximum":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return opts, fmt.Errorf("invalid maximum %q", val)
			}
			opts.hasMax, opts.max = true, n
		default:
			return opts, fmt.Errorf("unsupported jsonschema attribute %q", key)
		}
	}
	return opts, nil
}

func applySchemaTag(schema map[string]any, opts schemaTagOptions) {
	if opts.description != "" {
		schema["description"] = opts.description
	}
	if len(opts.enum) > 0 {
		enumVals := make([]any, 0, len(opts.enum))
		for _, v := range opts.enum {
			enumVals = append(enumVals, v)
		}
		schema["enum"] = enumVals
	}
	if opts.format != "" {
		schema["format"] = opts.format
	}
	if opts.pattern != "" {
		schema["pattern"] = opts.pattern
	}
	if opts.hasMinLen {
		schema["minLength"] = opts.minLen
	}
	if opts.hasMaxLen {
		schema["maxLength"] = opts.maxLen
	}
	if opts.hasMin {
		schema["minimum"] = opts.min
	}
	if opts.hasMax {
		schema["maximum"] = opts.max
	}
}

func enforceStrictRecursive(s map[string]any) map[string]any {
	out := cloneMap(s)
	if typ, _ := out["type"].(string); typ == "object" {
		out["additionalProperties"] = false
		if props, ok := out["properties"].(map[string]any); ok {
			keys := make([]string, 0, len(props))
			for k, v := range props {
				keys = append(keys, k)
				if vm, ok := v.(map[string]any); ok {
					props[k] = enforceStrictRecursive(vm)
				}
			}
			slices.Sort(keys)
			out["required"] = keys
		}
	}
	if items, ok := out["items"].(map[string]any); ok {
		out["items"] = enforceStrictRecursive(items)
	}
	if anyOf, ok := out["anyOf"].([]any); ok {
		for i, v := range anyOf {
			if vm, ok := v.(map[string]any); ok {
				anyOf[i] = enforceStrictRecursive(vm)
			}
		}
	}
	return out
}

func makeNullable(s map[string]any) map[string]any {
	if _, hasAnyOf := s["anyOf"]; hasAnyOf {
		if list, ok := s["anyOf"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok && m["type"] == "null" {
					return s
				}
			}
			return map[string]any{"anyOf": append(append([]any(nil), list...), map[string]any{"type": "null"})}
		}
	}
	if arr, ok := s["type"].([]any); ok {
		for _, v := range arr {
			if v == "null" {
				return s
			}
		}
		out := cloneMap(s)
		out["type"] = append(append([]any(nil), arr...), "null")
		return out
	}
	if ts, ok := s["type"].(string); ok {
		if ts == "null" {
			return s
		}
		if _, hasEnum := s["enum"]; hasEnum {
			return map[string]any{"anyOf": []any{cloneMap(s), map[string]any{"type": "null"}}}
		}
		if ts == "object" {
			return map[string]any{"anyOf": []any{cloneMap(s), map[string]any{"type": "null"}}}
		}
		out := cloneMap(s)
		out["type"] = []any{ts, "null"}
		return out
	}
	return map[string]any{"anyOf": []any{cloneMap(s), map[string]any{"type": "null"}}}
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneMap(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = cloneValue(item)
		}
		return out
	case []string:
		return append([]string(nil), tv...)
	default:
		return v
	}
}

// ValidateOutput validates raw JSON bytes against c.MCP (rejecting duplicate
// case-folded keys, unknown fields when additionalProperties is false, missing
// required fields, and type/constraint mismatches).
func ValidateOutput(c Compiled, raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("%w: output is not valid JSON", ErrMalformedJSON)
	}
	if err := rejectDuplicateJSONKeys([]byte(trimmed)); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	return validateValue(c.MCP, val, "$")
}

func validateValue(schema map[string]any, val any, path string) error {
	if len(schema) == 0 {
		return nil
	}
	if anyOf, ok := schema["anyOf"].([]any); ok {
		for _, candidate := range anyOf {
			if cm, ok := candidate.(map[string]any); ok {
				if validateValue(cm, val, path) == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("%w: %s: value does not satisfy anyOf", ErrValidation, path)
	}
	if allowed, ok := schema["enum"].([]any); ok {
		matched := false
		for _, a := range allowed {
			if enumEqual(a, val) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%w: %s: value not in enum", ErrValidation, path)
		}
	}
	if !matchesType(schema["type"], val) {
		return fmt.Errorf("%w: %s: unexpected JSON type", ErrValidation, path)
	}
	if val == nil {
		return nil
	}
	switch tv := val.(type) {
	case map[string]any:
		if reqRaw, ok := schema["required"]; ok {
			for _, r := range toStringSlice(reqRaw) {
				if _, exists := tv[r]; !exists {
					return fmt.Errorf("%w: %s: missing required field %q", ErrValidation, path, r)
				}
			}
		}
		props, _ := schema["properties"].(map[string]any)
		disallowExtra := schema["additionalProperties"] == false
		for k, v := range tv {
			ps, has := props[k]
			if !has {
				if disallowExtra {
					return fmt.Errorf("%w: %s: unexpected field %q", ErrValidation, path, k)
				}
				continue
			}
			if pm, ok := ps.(map[string]any); ok {
				if err := validateValue(pm, v, path+"."+k); err != nil {
					return err
				}
			}
		}
	case []any:
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, item := range tv {
				if err := validateValue(itemSchema, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	case string:
		if minLen, ok := toFloat(schema["minLength"]); ok && float64(len([]rune(tv))) < minLen {
			return fmt.Errorf("%w: %s: string shorter than minLength", ErrValidation, path)
		}
		if maxLen, ok := toFloat(schema["maxLength"]); ok && float64(len([]rune(tv))) > maxLen {
			return fmt.Errorf("%w: %s: string longer than maxLength", ErrValidation, path)
		}
	case json.Number:
		f, err := tv.Float64()
		if err != nil {
			return fmt.Errorf("%w: %s: invalid number", ErrValidation, path)
		}
		if minV, ok := toFloat(schema["minimum"]); ok && f < minV {
			return fmt.Errorf("%w: %s: number below minimum", ErrValidation, path)
		}
		if maxV, ok := toFloat(schema["maximum"]); ok && f > maxV {
			return fmt.Errorf("%w: %s: number above maximum", ErrValidation, path)
		}
	}
	return nil
}

func matchesType(expected any, val any) bool {
	if expected == nil {
		return true
	}
	switch et := expected.(type) {
	case string:
		return matchesSingleType(et, val)
	case []any:
		for _, item := range et {
			if s, ok := item.(string); ok && matchesSingleType(s, val) {
				return true
			}
		}
		return false
	case []string:
		for _, s := range et {
			if matchesSingleType(s, val) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func matchesSingleType(expected string, val any) bool {
	switch expected {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "number":
		if _, ok := val.(json.Number); ok {
			return true
		}
		_, ok := val.(float64)
		return ok
	case "integer":
		if n, ok := val.(json.Number); ok {
			s := n.String()
			if strings.ContainsAny(s, ".eE") {
				f, err := n.Float64()
				return err == nil && f == float64(int64(f))
			}
			_, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				_, uerr := strconv.ParseUint(s, 10, 64)
				return uerr == nil
			}
			return true
		}
		f, ok := val.(float64)
		return ok && f == float64(int64(f))
	default:
		return false
	}
}

func enumEqual(a, b any) bool {
	aj, err1 := CanonicalJSON(a)
	bj, err2 := CanonicalJSON(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return string(aj) == string(bj)
}

func toStringSlice(v any) []string {
	switch tv := v.(type) {
	case []string:
		return tv
	case []any:
		out := make([]string, 0, len(tv))
		for _, item := range tv {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func toFloat(v any) (float64, bool) {
	switch tv := v.(type) {
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case float64:
		return tv, true
	case json.Number:
		f, err := tv.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// Keep maps import used for Go helper clarity if needed later.
var _ = maps.Clone[map[string]any]
