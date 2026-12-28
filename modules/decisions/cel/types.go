// Package cel implements a zero-dependency, pure-stdlib statically-typed CEL
// subset compiler, evaluator, DMN decision table engine (with static overlap
// and gap analysis), parallel decision graph executor, strict 3-DB SQL
// predicate transpiler, and test-gated immutable versioning manager.
package cel

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var (
	ErrCompile            = errors.New("CEL_COMPILE_ERROR")
	ErrCostExceeded       = errors.New("CEL_COST_EXCEEDED")
	ErrNotSQLTranspilable = errors.New("CEL_NOT_SQL_TRANSPILABLE")
	ErrTestGateFailed     = errors.New("CEL_TEST_GATE_FAILED")
	ErrInvalid            = errors.New("CEL_INVALID")
	ErrNotFound           = errors.New("CEL_NOT_FOUND")
	ErrConflict           = errors.New("CEL_CONFLICT")
	ErrCycle              = errors.New("CEL_CYCLE_DETECTED")
)

// TypeKind identifies a static CEL value type.
type TypeKind string

const (
	KindBool      TypeKind = "bool"
	KindInt       TypeKind = "int"
	KindUint      TypeKind = "uint"
	KindDouble    TypeKind = "double"
	KindString    TypeKind = "string"
	KindBytes     TypeKind = "bytes"
	KindNull      TypeKind = "null"
	KindTimestamp TypeKind = "timestamp"
	KindDuration  TypeKind = "duration"
	KindList      TypeKind = "list"
	KindMap       TypeKind = "map"
	KindObject    TypeKind = "object"
	KindDyn       TypeKind = "dyn"
)

// Type represents a static CEL type with optional nullability and enum domain.
type Type struct {
	Kind     TypeKind
	Nullable bool
	Elem     *Type
	Key      *Type
	Val      *Type
	Fields   map[string]Type
	Enum     []any
}

var (
	TypeBool      = Type{Kind: KindBool}
	TypeInt       = Type{Kind: KindInt}
	TypeUint      = Type{Kind: KindUint}
	TypeDouble    = Type{Kind: KindDouble}
	TypeString    = Type{Kind: KindString}
	TypeBytes     = Type{Kind: KindBytes}
	TypeNull      = Type{Kind: KindNull, Nullable: true}
	TypeTimestamp = Type{Kind: KindTimestamp}
	TypeDuration  = Type{Kind: KindDuration}
	TypeDyn       = Type{Kind: KindDyn}
)

func ListType(elem Type) Type { return Type{Kind: KindList, Elem: &elem} }
func MapType(k, v Type) Type  { return Type{Kind: KindMap, Key: &k, Val: &v} }
func ObjectType(fields map[string]Type) Type {
	return Type{Kind: KindObject, Fields: maps.Clone(fields)}
}

func (t Type) IsNumeric() bool {
	return t.Kind == KindInt || t.Kind == KindUint || t.Kind == KindDouble
}

func (t Type) String() string {
	s := string(t.Kind)
	switch t.Kind {
	case KindList:
		if t.Elem != nil {
			s = "list<" + t.Elem.String() + ">"
		}
	case KindMap:
		if t.Key != nil && t.Val != nil {
			s = "map<" + t.Key.String() + "," + t.Val.String() + ">"
		}
	}
	if t.Nullable && t.Kind != KindNull {
		return s + "?"
	}
	return s
}

func (t Type) Compatible(other Type) bool {
	if t.Kind == KindDyn || other.Kind == KindDyn {
		return true
	}
	if other.Kind == KindNull {
		return t.Nullable || t.Kind == KindNull
	}
	if t.Kind == KindNull {
		return other.Nullable
	}
	if t.Kind == other.Kind {
		if t.Kind == KindList && t.Elem != nil && other.Elem != nil {
			return t.Elem.Compatible(*other.Elem)
		}
		return true
	}
	return false
}

// Diagnostic reports a compile or validation issue with precise position data.
type Diagnostic struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	JSONPointer string `json:"json_pointer,omitempty"`
	Line        int    `json:"line,omitempty"`
	Column      int    `json:"column,omitempty"`
	EndColumn   int    `json:"end_column,omitempty"`
}

// CompileError bundles one or more static diagnostics.
type CompileError struct {
	Diagnostics []Diagnostic `json:"diagnostics"`
}

func (e *CompileError) Error() string {
	if e == nil || len(e.Diagnostics) == 0 {
		return ErrCompile.Error()
	}
	d := e.Diagnostics[0]
	loc := d.JSONPointer
	if d.Line > 0 {
		if loc != "" {
			loc += " "
		}
		loc += fmt.Sprintf("%d:%d", d.Line, d.Column)
	}
	if loc != "" {
		return fmt.Sprintf("%s (%s): %s", ErrCompile, loc, d.Message)
	}
	return fmt.Sprintf("%s: %s", ErrCompile, d.Message)
}

func (e *CompileError) Unwrap() error { return ErrCompile }

// CostLimits bounds expression/table size and worst-case evaluation cost.
type CostLimits struct {
	MaxExpressionBytes int
	MaxASTDepth        int
	MaxCost            int
	MaxListSize        int
	MaxStringBytes     int
	MaxEvalSteps       int
}

// DefaultCostLimits returns safe enterprise defaults.
func DefaultCostLimits() CostLimits {
	return CostLimits{
		MaxExpressionBytes: 8192,
		MaxASTDepth:        32,
		MaxCost:            1000,
		MaxListSize:        100,
		MaxStringBytes:     4096,
		MaxEvalSteps:       50000,
	}
}

func (l CostLimits) normalized() CostLimits {
	def := DefaultCostLimits()
	if l.MaxExpressionBytes <= 0 {
		l.MaxExpressionBytes = def.MaxExpressionBytes
	}
	if l.MaxASTDepth <= 0 {
		l.MaxASTDepth = def.MaxASTDepth
	}
	if l.MaxCost <= 0 {
		l.MaxCost = def.MaxCost
	}
	if l.MaxListSize <= 0 {
		l.MaxListSize = def.MaxListSize
	}
	if l.MaxStringBytes <= 0 {
		l.MaxStringBytes = def.MaxStringBytes
	}
	if l.MaxEvalSteps <= 0 {
		l.MaxEvalSteps = def.MaxEvalSteps
	}
	return l
}

// CompileOptions customizes compilation and checking.
type CompileOptions struct {
	Env        *TypeEnv
	OutputType *Type
	Limits     CostLimits
	AllowDyn   bool
}

// TypeEnv declares statically typed input fields available to expressions.
type TypeEnv struct {
	fields   map[string]Type
	allowDyn bool
}

// NewTypeEnv creates an empty static TypeEnv.
func NewTypeEnv() *TypeEnv {
	return &TypeEnv{fields: map[string]Type{}}
}

// NewDynamicEnv returns an untyped environment for dynamic JSON payloads
// (for example, workflow branch conditions without a fixed struct schema).
func NewDynamicEnv() *TypeEnv {
	return &TypeEnv{fields: map[string]Type{}, allowDyn: true}
}

// Declare registers a named variable or field in the environment.
func (e *TypeEnv) Declare(name string, typ Type) *TypeEnv {
	if e.fields == nil {
		e.fields = map[string]Type{}
	}
	e.fields[name] = typ
	return e
}

// Lookup returns a declared field type by name.
func (e *TypeEnv) Lookup(name string) (Type, bool) {
	if e == nil {
		return Type{}, false
	}
	t, ok := e.fields[name]
	return t, ok
}

// Clone returns an isolated copy of e.
func (e *TypeEnv) Clone() *TypeEnv {
	if e == nil {
		return NewTypeEnv()
	}
	return &TypeEnv{
		fields:   maps.Clone(e.fields),
		allowDyn: e.allowDyn,
	}
}

// EnvFromJSONSchema builds a static TypeEnv from an internal/jsonschema MCP schema.
func EnvFromJSONSchema(schema map[string]any) (*TypeEnv, error) {
	env := NewTypeEnv()
	if len(schema) == 0 {
		return env, nil
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return env, nil
	}
	for _, k := range slices.Sorted(maps.Keys(props)) {
		pm, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		t, err := typeFromJSONSchema(pm)
		if err != nil {
			return nil, fmt.Errorf("%w: field %q: %w", ErrInvalid, k, err)
		}
		env.Declare(k, t)
	}
	return env, nil
}

func typeFromJSONSchema(s map[string]any) (Type, error) {
	if anyOf, ok := s["anyOf"].([]any); ok {
		nullable := false
		var nonNull Type
		hasNonNull := false
		for _, item := range anyOf {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if m["type"] == "null" {
				nullable = true
				continue
			}
			sub, err := typeFromJSONSchema(m)
			if err != nil {
				return Type{}, err
			}
			nonNull = sub
			hasNonNull = true
		}
		if hasNonNull {
			nonNull.Nullable = nullable || nonNull.Nullable
			return nonNull, nil
		}
		return TypeNull, nil
	}

	nullable := false
	rawType := ""
	switch tv := s["type"].(type) {
	case string:
		rawType = tv
	case []any:
		for _, item := range tv {
			str, _ := item.(string)
			if str == "null" {
				nullable = true
			} else if rawType == "" {
				rawType = str
			}
		}
	case []string:
		for _, str := range tv {
			if str == "null" {
				nullable = true
			} else if rawType == "" {
				rawType = str
			}
		}
	}

	var t Type
	switch rawType {
	case "boolean":
		t = TypeBool
	case "integer":
		t = TypeInt
	case "number":
		t = TypeDouble
	case "string":
		if format, _ := s["format"].(string); format == "date-time" {
			t = TypeTimestamp
		} else if ce, _ := s["contentEncoding"].(string); ce == "base64" {
			t = TypeBytes
		} else {
			t = TypeString
		}
	case "null":
		return TypeNull, nil
	case "array":
		elem := TypeDyn
		if items, ok := s["items"].(map[string]any); ok {
			sub, err := typeFromJSONSchema(items)
			if err != nil {
				return Type{}, err
			}
			elem = sub
		}
		t = ListType(elem)
	case "object":
		fields := map[string]Type{}
		if props, ok := s["properties"].(map[string]any); ok {
			for k, v := range props {
				if pm, ok := v.(map[string]any); ok {
					sub, err := typeFromJSONSchema(pm)
					if err != nil {
						return Type{}, err
					}
					fields[k] = sub
				}
			}
		}
		t = ObjectType(fields)
	case "":
		t = TypeDyn
	default:
		return Type{}, fmt.Errorf("%w: unsupported JSON schema type %q", ErrInvalid, rawType)
	}
	t.Nullable = nullable || t.Nullable
	if en, ok := s["enum"].([]any); ok && len(en) > 0 {
		t.Enum = slices.Clone(en)
	}
	return t, nil
}

func diagErr(code, msg, ptr string, line, col, endCol int) *CompileError {
	return &CompileError{Diagnostics: []Diagnostic{{
		Code:        code,
		Message:     msg,
		JSONPointer: ptr,
		Line:        line,
		Column:      col,
		EndColumn:   endCol,
	}}}
}

func isValidIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func escapeLikeLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := range len(s) {
		c := s[i]
		if c == '\\' || c == '%' || c == '_' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}
