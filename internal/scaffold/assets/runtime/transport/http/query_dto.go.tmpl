package http

import (
	"encoding"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
)

const defaultMaxQuerySliceLen = 100

var (
	pageRequestType     = reflect.TypeFor[paging.PageRequest]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	queryTimeType       = reflect.TypeFor[time.Time]()
	queryStructCache    sync.Map // map[reflect.Type]*queryStructSpec
)

type queryDecodeConfig struct {
	allowUnknown bool
	ignored      map[string]struct{}
	maxSliceLen  int
}

// QueryDecodeOption configures DecodeQuery and TypedQueryEndpoint parameter decoding.
type QueryDecodeOption func(*queryDecodeConfig) error

// AllowUnknownQueryParams permits query parameters not declared on the DTO struct.
func AllowUnknownQueryParams() QueryDecodeOption {
	return func(c *queryDecodeConfig) error {
		c.allowUnknown = true
		return nil
	}
}

// IgnoreQueryParams whitelists specific undeclared query parameter names (e.g.
// API version selectors like "api-version") without loosening unknown-param checks.
func IgnoreQueryParams(names ...string) QueryDecodeOption {
	return func(c *queryDecodeConfig) error {
		if c.ignored == nil {
			c.ignored = map[string]struct{}{}
		}
		for _, raw := range names {
			name := strings.TrimSpace(raw)
			if name == "" {
				return fmt.Errorf("blank ignored query parameter name")
			}
			c.ignored[name] = struct{}{}
		}
		return nil
	}
}

// WithMaxQuerySliceLen bounds repeated or CSV slice elements in query DTOs (default 100).
func WithMaxQuerySliceLen(n int) QueryDecodeOption {
	return func(c *queryDecodeConfig) error {
		if n <= 0 {
			return fmt.Errorf("max query slice length must be positive")
		}
		c.maxSliceLen = n
		return nil
	}
}

func resolveQueryDecodeConfig(opts []QueryDecodeOption) (queryDecodeConfig, error) {
	cfg := queryDecodeConfig{maxSliceLen: defaultMaxQuerySliceLen}
	for _, opt := range opts {
		if opt == nil {
			return cfg, fmt.Errorf("nil query decode option")
		}
		if err := opt(&cfg); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

type queryFieldKind uint8

const (
	queryFieldParam queryFieldKind = iota + 1
	pathFieldParam
	pageRequestField
)

type queryFieldSpec struct {
	kind        queryFieldKind
	name        string
	index       []int
	typ         reflect.Type
	required    bool
	csv         bool
	isSlice     bool
	description string
}

type queryStructSpec struct {
	fields     []queryFieldSpec
	knownQuery map[string]struct{}
	hasPaging  bool
}

func compileQueryStruct(t reflect.Type) (*queryStructSpec, error) {
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("query DTO must be a struct, got %v", t)
	}
	if cached, ok := queryStructCache.Load(t); ok {
		return cached.(*queryStructSpec), nil
	}
	spec := &queryStructSpec{
		knownQuery: map[string]struct{}{},
	}
	seenQuery := map[string]struct{}{}
	seenPath := map[string]struct{}{}
	if err := collectQueryFields(t, nil, spec, seenQuery, seenPath); err != nil {
		return nil, err
	}
	queryStructCache.Store(t, spec)
	return spec, nil
}

func collectQueryFields(t reflect.Type, prefix []int, spec *queryStructSpec, seenQuery, seenPath map[string]struct{}) error {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			// Match encoding/json: recurse into unexported anonymous embedded structs
			// so promoted exported fields with query/path tags work cleanly.
			if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Type != queryTimeType && f.Type != pageRequestType && !implementsTextUnmarshaler(f.Type) {
				idx := append(append([]int(nil), prefix...), i)
				if err := collectQueryFields(f.Type, idx, spec, seenQuery, seenPath); err != nil {
					return err
				}
			}
			continue
		}
		idx := append(append([]int(nil), prefix...), i)
		qTag, hasQ := f.Tag.Lookup("query")
		pTag, hasP := f.Tag.Lookup("path")
		if qTag == "-" {
			continue
		}
		if hasQ && hasP {
			return fmt.Errorf("field %s cannot carry both query and path tags", f.Name)
		}
		if f.Type == pageRequestType {
			if spec.hasPaging {
				return fmt.Errorf("duplicate paging.PageRequest field %s", f.Name)
			}
			for _, pk := range []string{"limit", "offset", "cursor", "sort"} {
				if _, dup := seenQuery[pk]; dup {
					return fmt.Errorf("query param %q conflicts with paging.PageRequest", pk)
				}
				seenQuery[pk] = struct{}{}
				spec.knownQuery[pk] = struct{}{}
			}
			spec.hasPaging = true
			spec.fields = append(spec.fields, queryFieldSpec{
				kind:  pageRequestField,
				index: idx,
				typ:   f.Type,
			})
			continue
		}
		if f.Anonymous && !hasQ && !hasP && f.Type.Kind() == reflect.Struct && f.Type != queryTimeType && !implementsTextUnmarshaler(f.Type) {
			if err := collectQueryFields(f.Type, idx, spec, seenQuery, seenPath); err != nil {
				return err
			}
			continue
		}
		if !hasQ && !hasP {
			continue
		}
		var desc string
		if raw := f.Tag.Get("jsonschema"); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
				if ok && strings.TrimSpace(k) == "description" {
					desc = strings.TrimSpace(v)
				}
			}
		}
		if hasP {
			name, required, csv, err := parseParamTag(pTag)
			if err != nil || name == "" || csv {
				return fmt.Errorf("invalid path tag %q on field %s", pTag, f.Name)
			}
			if _, dup := seenPath[name]; dup {
				return fmt.Errorf("duplicate path param %q", name)
			}
			if err := validateQueryFieldType(f.Type, false); err != nil {
				return fmt.Errorf("field %s: %w", f.Name, err)
			}
			seenPath[name] = struct{}{}
			spec.fields = append(spec.fields, queryFieldSpec{
				kind:        pathFieldParam,
				name:        name,
				index:       idx,
				typ:         f.Type,
				required:    required,
				description: desc,
			})
			continue
		}
		name, required, csv, err := parseParamTag(qTag)
		if err != nil || name == "" {
			return fmt.Errorf("invalid query tag %q on field %s", qTag, f.Name)
		}
		isSlice := f.Type.Kind() == reflect.Slice && f.Type != reflect.TypeFor[[]byte]()
		if csv && !isSlice {
			return fmt.Errorf("csv option on field %s requires a slice type", f.Name)
		}
		if err := validateQueryFieldType(f.Type, isSlice); err != nil {
			return fmt.Errorf("field %s: %w", f.Name, err)
		}
		if _, dup := seenQuery[name]; dup {
			return fmt.Errorf("duplicate query param %q", name)
		}
		seenQuery[name] = struct{}{}
		spec.knownQuery[name] = struct{}{}
		spec.fields = append(spec.fields, queryFieldSpec{
			kind:        queryFieldParam,
			name:        name,
			index:       idx,
			typ:         f.Type,
			required:    required,
			csv:         csv,
			isSlice:     isSlice,
			description: desc,
		})
	}
	return nil
}

func parseParamTag(tag string) (name string, required, csv bool, err error) {
	parts := strings.Split(tag, ",")
	name = strings.TrimSpace(parts[0])
	if name == "" {
		return "", false, false, errors.New("empty parameter name")
	}
	for _, raw := range parts[1:] {
		switch strings.TrimSpace(raw) {
		case "":
		case "required":
			required = true
		case "csv":
			csv = true
		default:
			return "", false, false, fmt.Errorf("unsupported flag %q", raw)
		}
	}
	return name, required, csv, nil
}

func implementsTextUnmarshaler(t reflect.Type) bool {
	if t.Implements(textUnmarshalerType) {
		return true
	}
	return t.Kind() != reflect.Ptr && reflect.PointerTo(t).Implements(textUnmarshalerType)
}

func validateQueryFieldType(t reflect.Type, allowSlice bool) error {
	if allowSlice && t.Kind() == reflect.Slice {
		return validateQueryScalarType(t.Elem())
	}
	if t.Kind() == reflect.Ptr {
		return validateQueryScalarType(t.Elem())
	}
	return validateQueryScalarType(t)
}

func validateQueryScalarType(t reflect.Type) error {
	if t == queryTimeType || implementsTextUnmarshaler(t) {
		return nil
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return nil
	default:
		return fmt.Errorf("unsupported query parameter type %s", t)
	}
}

// DecodeQuery strictly decodes query and path parameters (plus embedded or
// named paging.PageRequest) from r into Req, rejecting unknown query params
// (unless allowed/ignored), duplicate scalar params, missing required params,
// oversized slices, and invoking Req.Validate() error (422 VALIDATION_FAILED).
func DecodeQuery[Req any](r *http.Request, opts ...QueryDecodeOption) (Req, error) {
	var out Req
	cfg, err := resolveQueryDecodeConfig(opts)
	if err != nil {
		return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
	}
	spec, err := compileQueryStruct(reflect.TypeFor[Req]())
	if err != nil {
		return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
	}
	if r == nil || r.URL == nil {
		return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	qValues, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", ErrValidation)
	}
	if !cfg.allowUnknown {
		for key := range qValues {
			if _, ok := spec.knownQuery[key]; ok {
				continue
			}
			if _, ok := cfg.ignored[key]; ok {
				continue
			}
			return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: unknown query parameter %q", ErrValidation, key))
		}
	}

	rv := reflect.ValueOf(&out).Elem()
	for _, f := range spec.fields {
		fv := rv.FieldByIndex(f.index)
		switch f.kind {
		case pageRequestField:
			pr, err := parsePageValues(qValues)
			if err != nil {
				return out, err
			}
			fv.Set(reflect.ValueOf(pr))
		case pathFieldParam:
			val := r.PathValue(f.name)
			if val == "" {
				if f.required {
					return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: missing path parameter %q", ErrValidation, f.name))
				}
				continue
			}
			if err := assignQueryScalar(fv, f.typ, val); err != nil {
				return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
			}
		case queryFieldParam:
			rawVals, present := qValues[f.name]
			if !present || len(rawVals) == 0 {
				if f.required {
					return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: missing query parameter %q", ErrValidation, f.name))
				}
				continue
			}
			if f.isSlice {
				expanded := rawVals
				if f.csv {
					expanded = nil
					for _, rvItem := range rawVals {
						for _, part := range strings.Split(rvItem, ",") {
							expanded = append(expanded, strings.TrimSpace(part))
						}
					}
				}
				if len(expanded) > cfg.maxSliceLen {
					return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: query parameter %q exceeds max slice length %d", ErrValidation, f.name, cfg.maxSliceLen))
				}
				sliceVal := reflect.MakeSlice(f.typ, 0, len(expanded))
				for _, item := range expanded {
					if f.csv && item == "" {
						continue
					}
					elem := reflect.New(f.typ.Elem()).Elem()
					if err := assignQueryScalar(elem, f.typ.Elem(), item); err != nil {
						return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
					}
					sliceVal = reflect.Append(sliceVal, elem)
				}
				fv.Set(sliceVal)
				continue
			}
			if len(rawVals) > 1 {
				return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: duplicate query parameter %q", ErrValidation, f.name))
			}
			if f.required && strings.TrimSpace(rawVals[0]) == "" {
				return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", fmt.Errorf("%w: missing query parameter %q", ErrValidation, f.name))
			}
			if rawVals[0] == "" && f.typ.Kind() == reflect.Ptr {
				continue
			}
			if err := assignQueryScalar(fv, f.typ, rawVals[0]); err != nil {
				return out, NewProblemError(http.StatusBadRequest, "MALFORMED_REQUEST", errors.Join(ErrValidation, err))
			}
		}
	}

	if v, ok := any(out).(interface{ Validate() error }); ok {
		if !isNilInterface(v) {
			if err := v.Validate(); err != nil {
				return out, NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", errors.Join(ErrValidation, err))
			}
		}
	} else if v, ok := any(&out).(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return out, NewProblemError(http.StatusUnprocessableEntity, "VALIDATION_FAILED", errors.Join(ErrValidation, err))
		}
	}
	return out, nil
}

func assignQueryScalar(dst reflect.Value, t reflect.Type, raw string) error {
	if t.Kind() == reflect.Ptr {
		ptr := reflect.New(t.Elem())
		if err := assignQueryScalar(ptr.Elem(), t.Elem(), raw); err != nil {
			return err
		}
		dst.Set(ptr)
		return nil
	}
	if t == queryTimeType {
		ts, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return fmt.Errorf("invalid RFC3339 timestamp %q", raw)
		}
		dst.Set(reflect.ValueOf(ts.UTC()))
		return nil
	}
	if reflect.PointerTo(t).Implements(textUnmarshalerType) {
		tu := dst.Addr().Interface().(encoding.TextUnmarshaler)
		return tu.UnmarshalText([]byte(raw))
	}
	switch t.Kind() {
	case reflect.String:
		dst.SetString(raw)
	case reflect.Bool:
		switch raw {
		case "true":
			dst.SetBool(true)
		case "false":
			dst.SetBool(false)
		default:
			return fmt.Errorf("invalid boolean %q", raw)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, t.Bits())
		if err != nil {
			return fmt.Errorf("invalid integer %q", raw)
		}
		dst.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, t.Bits())
		if err != nil {
			return fmt.Errorf("invalid unsigned integer %q", raw)
		}
		dst.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, t.Bits())
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("invalid float %q", raw)
		}
		dst.SetFloat(f)
	default:
		return fmt.Errorf("unsupported type %s", t)
	}
	return nil
}

func buildQueryOpenAPIParams(t reflect.Type) ([]map[string]any, error) {
	spec, err := compileQueryStruct(t)
	if err != nil {
		return nil, err
	}
	var params []map[string]any
	for _, f := range spec.fields {
		switch f.kind {
		case pageRequestField:
			params = append(params,
				map[string]any{"name": "limit", "in": "query", "required": false, "schema": map[string]any{"type": "integer", "minimum": 1}},
				map[string]any{"name": "offset", "in": "query", "required": false, "schema": map[string]any{"type": "integer", "minimum": 0}},
				map[string]any{"name": "cursor", "in": "query", "required": false, "schema": map[string]any{"type": "string"}},
				map[string]any{"name": "sort", "in": "query", "required": false, "schema": map[string]any{"type": "string"}},
			)
		case pathFieldParam:
			p := map[string]any{
				"name":     f.name,
				"in":       "path",
				"required": true,
				"schema":   openAPIQueryScalarSchema(f.typ),
			}
			if f.description != "" {
				p["description"] = f.description
			}
			params = append(params, p)
		case queryFieldParam:
			schema := openAPIQueryScalarSchema(f.typ)
			if f.isSlice {
				schema = map[string]any{"type": "array", "items": openAPIQueryScalarSchema(f.typ.Elem())}
			}
			p := map[string]any{
				"name":     f.name,
				"in":       "query",
				"required": f.required,
				"schema":   schema,
			}
			if f.description != "" {
				p["description"] = f.description
			}
			params = append(params, p)
		}
	}
	return params, nil
}

func openAPIQueryScalarSchema(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == queryTimeType {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	default:
		return map[string]any{"type": "string"}
	}
}
