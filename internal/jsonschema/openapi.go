package jsonschema

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// CompileOpenAPI compiles T into an OpenAPI 3.1 / JSON Schema 2020-12 schema.
// Unlike Compile (used for strict AI/MCP tool contracts), CompileOpenAPI
// permits string-keyed maps, root slices/arrays, and interface/any values so
// general HTTP DTOs can be projected cleanly. Channels, funcs, complex numbers,
// unsafe pointers, non-string-keyed maps, and recursive cycles still fail closed.
func CompileOpenAPI[T any]() (map[string]any, error) {
	return CompileOpenAPIType(reflect.TypeOf((*T)(nil)).Elem())
}

// CompileOpenAPIType compiles t into an OpenAPI 3.1 / JSON Schema 2020-12 schema.
func CompileOpenAPIType(t reflect.Type) (map[string]any, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: nil type", ErrInvalidSchema)
	}
	return compileOpenAPIValue(t, "$", map[reflect.Type]bool{})
}

func compileOpenAPIValue(t reflect.Type, path string, active map[reflect.Type]bool) (map[string]any, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: %s: nil type", ErrUnsupportedType, path)
	}
	if active[t] {
		return nil, fmt.Errorf("%w: %s: recursive type cycle involving %s", ErrUnsupportedType, path, t)
	}
	active[t] = true
	defer delete(active, t)
	if implementsProvider(t) && t.Kind() != reflect.Ptr {
		return callProvider(t, path)
	}
	if t.Kind() == reflect.Ptr {
		if implementsProvider(t) {
			s, err := callProvider(t, path)
			if err != nil {
				return nil, err
			}
			return makeNullable(s), nil
		}
		s, err := compileOpenAPIValue(t.Elem(), path, active)
		if err != nil {
			return nil, err
		}
		return makeNullable(s), nil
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
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Slice, reflect.Array:
		// Match encoding/json's special encoding for byte slices only.
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			ptr := reflect.PointerTo(t.Elem())
			if !ptr.Implements(reflect.TypeFor[json.Marshaler]()) && !ptr.Implements(reflect.TypeFor[encoding.TextMarshaler]()) {
				return makeNullable(map[string]any{"type": "string", "contentEncoding": "base64"}), nil
			}
		}
		itemSchema, err := compileOpenAPIValue(t.Elem(), path+"[]", active)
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
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("%w: %s: non-string map key type %s is unsupported", ErrUnsupportedType, path, t.Key())
		}
		valSchema, err := compileOpenAPIValue(t.Elem(), path+".*", active)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":                 "object",
			"additionalProperties": valSchema,
		}, nil
	case reflect.Struct:
		return compileOpenAPIStruct(t, path, active)
	default:
		return nil, fmt.Errorf("%w: %s: unsupported kind %s (%s)", ErrUnsupportedType, path, t.Kind(), t)
	}
}

func compileOpenAPIStruct(t reflect.Type, path string, active map[reflect.Type]bool) (map[string]any, error) {
	props := map[string]any{}
	required := make([]string, 0)
	if err := collectOpenAPIStructFields(t, path, active, props, &required); err != nil {
		return nil, err
	}
	slices.Sort(required)
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema, nil
}

func collectOpenAPIStructFields(t reflect.Type, path string, active map[reflect.Type]bool, props map[string]any, required *[]string) error {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			if f.Anonymous && f.Tag.Get("json") == "" {
				ft := f.Type
				for ft.Kind() == reflect.Ptr {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct && ft != timeType && !implementsProvider(ft) && !hasCustomUnmarshaler(ft) {
					if active[ft] {
						return fmt.Errorf("%w: %s.%s: recursive embedded type cycle involving %s", ErrUnsupportedType, path, f.Name, ft)
					}
					active[ft] = true
					err := collectOpenAPIStructFields(ft, path, active, props, required)
					delete(active, ft)
					if err != nil {
						return err
					}
				}
			}
			continue
		}
		jsonTag := f.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		name, omitEmpty := parseJSONTag(jsonTag)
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
				err := collectOpenAPIStructFields(ft, path, active, props, required)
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
		fieldSchema, err := compileOpenAPIValue(f.Type, fieldPath, active)
		if err != nil {
			return err
		}
		// encoding/json quotes scalar fields tagged with ",string". Non-scalar
		// fields and types with their own JSON representation keep that representation.
		if slices.Contains(strings.Split(jsonTag, ",")[1:], "string") {
			ft := f.Type
			ptr := ft.Kind() == reflect.Ptr && ft.Name() == ""
			if ptr {
				ft = ft.Elem()
			}
			if !implementsProvider(ft) && !reflect.PointerTo(ft).Implements(reflect.TypeFor[json.Marshaler]()) {
				switch ft.Kind() {
				case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
					reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64:
					fieldSchema = map[string]any{"type": "string"}
					if ptr {
						fieldSchema = makeNullable(fieldSchema)
					}
				}
			}
		}
		applySchemaTag(fieldSchema, tagOpts)
		isOptional := f.Type.Kind() == reflect.Ptr || omitEmpty
		if tagOpts.hasRequired {
			isOptional = !tagOpts.required
		}
		if !isOptional {
			*required = append(*required, name)
		}
		props[name] = fieldSchema
	}
	return nil
}
