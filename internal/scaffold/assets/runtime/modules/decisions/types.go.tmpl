// Package decisions provides an engine-neutral enterprise decision evaluation
// layer with strict three-state semantics (Determined / Undetermined), static
// schema binding, multi-tenant version resolution, ambient call-stack cycle
// protection, sensitive-field redaction, and deadlock-free post-transaction
// decision logging across PostgreSQL, MySQL, and SQLite.
package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

const (
	// HostTenantID identifies host-level published template versions.
	HostTenantID = "__host__"
	// MaxDottedNameLength caps decision names.
	MaxDottedNameLength = 150
	// DefaultMaxDepth caps nested sub-decision recursion depth.
	DefaultMaxDepth = 16
	// DefaultEvalTimeout bounds each decision evaluation when unspecified.
	DefaultEvalTimeout = 10 * time.Second
)

var (
	dottedNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(\.[a-z0-9][a-z0-9_-]*)*$`)
	timeType     = reflect.TypeFor[time.Time]()
	bytesType    = reflect.TypeFor[[]byte]()
	rawJSONType  = reflect.TypeFor[json.RawMessage]()
	attachType   = reflect.TypeFor[BinaryAttachment]()
	jsProvType   = reflect.TypeFor[jsonschema.Provider]()

	ErrInvalid          = errors.New("DECISIONS_INVALID")
	ErrNotFound         = errors.New("DECISIONS_NOT_FOUND")
	ErrConflict         = errors.New("DECISIONS_CONFLICT")
	ErrCycleDetected    = errors.New("DECISIONS_CYCLE_DETECTED")
	ErrMaxDepthExceeded = errors.New("DECISIONS_MAX_DEPTH_EXCEEDED")
)

// ValidDottedName reports whether name is a valid lowercase dotted identifier
// of length 1..150.
func ValidDottedName(name string) bool {
	if len(name) == 0 || len(name) > MaxDottedNameLength {
		return false
	}
	return dottedNameRE.MatchString(name)
}

// UndeterminedCode classifies why an evaluation could not produce a valid,
// sufficiently confident typed decision. Undetermined MUST NEVER be silently
// coerced to false or a zero value.
type UndeterminedCode string

const (
	CodeProviderUnavailable UndeterminedCode = "provider_unavailable"
	CodeModelNotFound       UndeterminedCode = "model_not_found"
	CodeInvalidInput        UndeterminedCode = "invalid_input"
	CodeTypeMismatch        UndeterminedCode = "type_mismatch"
	CodeParseError          UndeterminedCode = "parse_error"
	CodeTimeout             UndeterminedCode = "timeout"
	CodeLowConfidence       UndeterminedCode = "low_confidence"
	CodeProviderFatal       UndeterminedCode = "provider_fatal"
	CodeGeneral             UndeterminedCode = "general"
)

// Valid reports whether c is one of the 9 standard undetermined codes.
func (c UndeterminedCode) Valid() bool {
	switch c {
	case CodeProviderUnavailable, CodeModelNotFound, CodeInvalidInput,
		CodeTypeMismatch, CodeParseError, CodeTimeout,
		CodeLowConfidence, CodeProviderFatal, CodeGeneral:
		return true
	default:
		return false
	}
}

// UndeterminedReason carries structured diagnostic context when Determined is false.
type UndeterminedReason struct {
	Code    UndeterminedCode `json:"code"`
	Message string           `json:"message"`
	Cause   error            `json:"-"`
}

func (r *UndeterminedReason) Error() string {
	if r == nil {
		return ""
	}
	if r.Message == "" {
		return string(r.Code)
	}
	return string(r.Code) + ": " + r.Message
}

func (r *UndeterminedReason) Unwrap() error {
	if r == nil {
		return nil
	}
	return r.Cause
}

// ResolutionSource reports which layer in the multi-tenant resolution chain
// supplied the executed decision version.
type ResolutionSource string

const (
	SourceModelResolver   ResolutionSource = "model_resolver"
	SourceTenantPublished ResolutionSource = "tenant_published"
	SourceHostPublished   ResolutionSource = "host_published"
	SourceCodeFallback    ResolutionSource = "code_fallback"
)

// LogPolicy controls whether evaluations emit decision log records.
type LogPolicy string

const (
	LogAll              LogPolicy = "all"
	LogUndeterminedOnly LogPolicy = "undetermined_only"
	LogNone             LogPolicy = "none"
)

// Valid reports whether p is a known LogPolicy.
func (p LogPolicy) Valid() bool {
	switch p {
	case "", LogAll, LogUndeterminedOnly, LogNone:
		return true
	default:
		return false
	}
}

// BinaryAttachment carries opaque binary/image payload passed to multimodal
// providers. It is always replaced with {sha256, length} in DecisionLogs.
type BinaryAttachment struct {
	Name        string `json:"name,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Data        []byte `json:"data"`
}

// BinaryDigest is the redacted log representation of binary inputs.
type BinaryDigest struct {
	SHA256 string `json:"sha256"`
	Length int    `json:"length"`
}

// Result holds the strongly typed three-state outcome of Evaluate[In, Out].
type Result[T any] struct {
	Determined       bool                `json:"determined"`
	Value            T                   `json:"value,omitempty"`
	Confidence       *float64            `json:"confidence,omitempty"`
	Undetermined     *UndeterminedReason `json:"undetermined,omitempty"`
	DecisionID       string              `json:"decision_id"`
	ParentDecisionID string              `json:"parent_decision_id,omitempty"`
	Provider         string              `json:"provider,omitempty"`
	ModelVersion     string              `json:"model_version,omitempty"`
	ResolutionSource ResolutionSource    `json:"resolution_source,omitempty"`
	Duration         time.Duration       `json:"duration"`
}

// IsDetermined reports whether a valid typed decision was produced.
func (r Result[T]) IsDetermined() bool { return r.Determined && r.Undetermined == nil }

// IsUndetermined reports whether the evaluation could not conclude.
func (r Result[T]) IsUndetermined() bool { return !r.IsDetermined() }

// ValueOr returns r.Value when determined, or fallback otherwise.
func (r Result[T]) ValueOr(fallback T) T {
	if r.IsDetermined() {
		return r.Value
	}
	return fallback
}

// Err returns the UndeterminedReason as an error when undetermined, or nil.
func (r Result[T]) Err() error {
	if r.IsDetermined() {
		return nil
	}
	if r.Undetermined != nil {
		return r.Undetermined
	}
	return &UndeterminedReason{Code: CodeGeneral, Message: "undetermined decision"}
}

// RawResult is the non-generic equivalent returned by EvaluateDynamic.
type RawResult struct {
	Determined       bool                `json:"determined"`
	ValueJSON        json.RawMessage     `json:"value_json,omitempty"`
	Confidence       *float64            `json:"confidence,omitempty"`
	Undetermined     *UndeterminedReason `json:"undetermined,omitempty"`
	DecisionID       string              `json:"decision_id"`
	ParentDecisionID string              `json:"parent_decision_id,omitempty"`
	Provider         string              `json:"provider,omitempty"`
	ModelVersion     string              `json:"model_version,omitempty"`
	ResolutionSource ResolutionSource    `json:"resolution_source,omitempty"`
	Duration         time.Duration       `json:"duration"`
}

// EvalOptions customizes a single evaluation call.
type EvalOptions struct {
	MinConfidence        *float64
	Timeout              time.Duration
	ProviderOverride     string
	ModelVersionOverride string
	SensitiveFields      []string
	Attachments          []BinaryAttachment
}

// EvalRequest is passed to a Provider implementation.
type EvalRequest struct {
	DecisionID       string
	ParentDecisionID string
	DecisionName     string
	TenantID         string
	ModelVersion     string
	VersionPayload   json.RawMessage
	InputJSON        json.RawMessage
	InputSchema      map[string]any
	OutputSchema     map[string]any
	Attachments      []BinaryAttachment
	Deadline         time.Time
}

// EvalResponse is returned by a Provider implementation.
type EvalResponse struct {
	ValueJSON    json.RawMessage
	Confidence   *float64
	ModelVersion string
	Undetermined *UndeterminedReason
}

// ProviderCapabilities advertises optional features supported by a Provider.
type ProviderCapabilities struct {
	SupportsBatch      bool
	SupportsConfidence bool
	SupportsBinary     bool
	SupportsDynamic    bool
}

// Provider evaluates decisions for one engine kind (e.g. "cel", "ai", "onnx").
type Provider interface {
	Name() string
	Capabilities() ProviderCapabilities
	ValidateDeclaration(decl Declaration) error
	Evaluate(ctx context.Context, req EvalRequest) EvalResponse
}

// BatchProvider is an optional optimization implemented by providers that can
// evaluate multiple inputs in one round-trip.
type BatchProvider interface {
	Provider
	EvaluateBatch(ctx context.Context, reqs []EvalRequest) []EvalResponse
}

// ModelSelection is returned by ModelResolver to dynamically pin a provider
// and version (for example based on platform/features edition or A/B rollout).
type ModelSelection struct {
	Provider     string
	ModelVersion string
	Payload      json.RawMessage
}

// ModelResolver optionally overrides version resolution per tenant/decision.
type ModelResolver interface {
	ResolveModel(ctx context.Context, tenantID, decisionName string) (ModelSelection, bool, error)
}

// PublishedVersion describes one published version returned by VersionSource.
type PublishedVersion struct {
	Provider     string
	ModelVersion string
	Payload      json.RawMessage
}

// VersionSource resolves tenant-published and host-published decision versions.
type VersionSource interface {
	LookupPublished(ctx context.Context, tenantID, decisionName string) (PublishedVersion, bool, error)
}

// FallbackFunc provides typed in-code fallback logic when no resolver or
// published version is active.
type FallbackFunc[In, Out any] func(ctx context.Context, input In) (Out, *float64, error)

// RawFallbackFunc is the type-erased wrapper stored on Declaration.
type RawFallbackFunc func(ctx context.Context, inputJSON json.RawMessage) EvalResponse

// Declaration holds the engine-neutral metadata and compiled JSON schemas of a
// named decision.
type Declaration struct {
	inputType, outputType reflect.Type
	Name                  string
	Description           string
	Provider              string
	InputSchema           map[string]any
	OutputSchema          map[string]any
	MinConfidence         *float64
	LogPolicy             LogPolicy
	Timeout               time.Duration
	SensitiveFields       []string
	RequireBatch          bool
	RequireBinary         bool
	Fallback              RawFallbackFunc
}

// DeclareOption customizes a decision Declaration or Spec[In, Out].
type DeclareOption func(*Declaration)

func WithProvider(name string) DeclareOption {
	return func(d *Declaration) { d.Provider = strings.TrimSpace(name) }
}

func WithDescription(desc string) DeclareOption {
	return func(d *Declaration) { d.Description = strings.TrimSpace(desc) }
}

func WithMinConfidence(minConf float64) DeclareOption {
	return func(d *Declaration) {
		v := minConf
		d.MinConfidence = &v
	}
}

func WithLogPolicy(p LogPolicy) DeclareOption {
	return func(d *Declaration) { d.LogPolicy = p }
}

func WithTimeout(timeout time.Duration) DeclareOption {
	return func(d *Declaration) { d.Timeout = timeout }
}

func WithSensitiveFields(fields ...string) DeclareOption {
	return func(d *Declaration) { d.SensitiveFields = append(d.SensitiveFields, fields...) }
}

func WithRequireBatch() DeclareOption {
	return func(d *Declaration) { d.RequireBatch = true }
}

func WithRequireBinary() DeclareOption {
	return func(d *Declaration) { d.RequireBinary = true }
}

// Spec binds a decision name to Go input/output types and compiled schemas.
type Spec[In, Out any] struct {
	decl     Declaration
	fallback FallbackFunc[In, Out]
}

// Declaration returns an isolated copy of the underlying Declaration.
func (s Spec[In, Out]) Declaration() Declaration {
	return cloneDeclaration(s.decl)
}

// WithFallback returns a copy of s with typed in-code fallback logic.
func (s Spec[In, Out]) WithFallback(fn FallbackFunc[In, Out]) Spec[In, Out] {
	s.fallback = fn
	if fn != nil {
		s.decl.Fallback = func(ctx context.Context, inputJSON json.RawMessage) EvalResponse {
			var in In
			if err := json.Unmarshal(inputJSON, &in); err != nil {
				return EvalResponse{Undetermined: &UndeterminedReason{Code: CodeInvalidInput, Message: err.Error(), Cause: err}}
			}
			out, conf, err := fn(ctx, in)
			if err != nil {
				var ur *UndeterminedReason
				if errors.As(err, &ur) {
					return EvalResponse{Undetermined: ur}
				}
				return EvalResponse{Undetermined: &UndeterminedReason{Code: CodeGeneral, Message: err.Error(), Cause: err}}
			}
			raw, merr := json.Marshal(out)
			if merr != nil {
				return EvalResponse{Undetermined: &UndeterminedReason{Code: CodeParseError, Message: merr.Error(), Cause: merr}}
			}
			return EvalResponse{ValueJSON: raw, Confidence: conf, ModelVersion: "fallback"}
		}
	} else {
		s.decl.Fallback = nil
	}
	return s
}

// Define compiles input and output JSON Schemas for In and Out and validates
// name and declaration options.
func Define[In, Out any](name string, opts ...DeclareOption) (Spec[In, Out], error) {
	if !ValidDottedName(name) {
		return Spec[In, Out]{}, fmt.Errorf("%w: invalid decision name %q", ErrInvalid, name)
	}
	inSchema, err := SchemaForType(reflect.TypeFor[In]())
	if err != nil {
		return Spec[In, Out]{}, fmt.Errorf("%w: input schema for %s: %w", ErrInvalid, name, err)
	}
	outSchema, err := SchemaForType(reflect.TypeFor[Out]())
	if err != nil {
		return Spec[In, Out]{}, fmt.Errorf("%w: output schema for %s: %w", ErrInvalid, name, err)
	}
	decl := Declaration{
		inputType: reflect.TypeFor[In](), outputType: reflect.TypeFor[Out](),
		Name:         name,
		InputSchema:  inSchema,
		OutputSchema: outSchema,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&decl)
		}
	}
	if err := validateDeclarationShape(decl); err != nil {
		return Spec[In, Out]{}, err
	}
	return Spec[In, Out]{decl: decl}, nil
}

func validateDeclarationShape(d Declaration) error {
	if !ValidDottedName(d.Name) {
		return fmt.Errorf("%w: invalid decision name %q", ErrInvalid, d.Name)
	}
	if len(d.InputSchema) == 0 || len(d.OutputSchema) == 0 {
		return fmt.Errorf("%w: %s requires input and output schemas", ErrInvalid, d.Name)
	}
	if !d.LogPolicy.Valid() {
		return fmt.Errorf("%w: %s invalid log policy %q", ErrInvalid, d.Name, d.LogPolicy)
	}
	if d.MinConfidence != nil && !validConfidence(*d.MinConfidence) {
		return fmt.Errorf("%w: %s min confidence must be in [0,1]", ErrInvalid, d.Name)
	}
	if d.Timeout < 0 {
		return fmt.Errorf("%w: %s timeout must not be negative", ErrInvalid, d.Name)
	}
	return nil
}

func validConfidence(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

// SchemaForType compiles a JSON Schema for structs (via internal/jsonschema)
// as well as scalar and slice types used by CEL/rule decisions.
func SchemaForType(t reflect.Type) (map[string]any, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: nil type", ErrInvalid)
	}
	orig := t
	nullable := false
	for t.Kind() == reflect.Ptr {
		nullable = true
		t = t.Elem()
	}
	if t == bytesType || t == attachType {
		return map[string]any{"type": "string", "contentEncoding": "base64"}, nil
	}
	if t == timeType {
		s := map[string]any{"type": "string", "format": "date-time"}
		if nullable {
			s["type"] = []any{"string", "null"}
		}
		return s, nil
	}
	if t == rawJSONType {
		return nil, fmt.Errorf("%w: json.RawMessage requires explicit schema", ErrInvalid)
	}
	if t.Kind() == reflect.Struct || t.Implements(jsProvType) || reflect.PointerTo(t).Implements(jsProvType) {
		compiled, err := jsonschema.CompileType(orig)
		if err != nil {
			return nil, err
		}
		schema := compiled.Clone().MCP
		patchBytesFields(t, schema)
		return schema, nil
	}
	var s map[string]any
	switch t.Kind() {
	case reflect.Bool:
		s = map[string]any{"type": "boolean"}
	case reflect.String:
		s = map[string]any{"type": "string"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		s = map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		s = map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		elem, err := SchemaForType(t.Elem())
		if err != nil {
			return nil, err
		}
		s = map[string]any{"type": "array", "items": elem}
	default:
		return nil, fmt.Errorf("%w: unsupported schema type %s", ErrInvalid, orig)
	}
	if nullable {
		s["type"] = []any{s["type"], "null"}
	}
	return s, nil
}

func cloneDeclaration(d Declaration) Declaration {
	out := d
	if d.MinConfidence != nil {
		v := *d.MinConfidence
		out.MinConfidence = &v
	}
	out.SensitiveFields = slices.Clone(d.SensitiveFields)
	out.InputSchema = cloneJSONMap(d.InputSchema)
	out.OutputSchema = cloneJSONMap(d.OutputSchema)
	return out
}

func cloneJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneJSONVal(v)
	}
	return out
}

func cloneJSONVal(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneJSONMap(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = cloneJSONVal(item)
		}
		return out
	case []string:
		return slices.Clone(tv)
	default:
		return v
	}
}

// patchBytesFields rewrites Go []byte fields (which encoding/json marshals as
// base64 strings, whereas internal/jsonschema emits array-of-integer) so
// ValidateOutput accepts JSON-marshaled decision structs carrying binary data.
func patchBytesFields(t reflect.Type, schema map[string]any) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if schema == nil {
		return
	}
	if t == bytesType {
		delete(schema, "items")
		schema["type"] = "string"
		schema["contentEncoding"] = "base64"
		return
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		if items, ok := schema["items"].(map[string]any); ok {
			patchBytesFields(t.Elem(), items)
		}
	case reflect.Struct:
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			return
		}
		for i := range t.NumField() {
			sf := t.Field(i)
			if !sf.IsExported() {
				continue
			}
			jtag := sf.Tag.Get("json")
			if jtag == "-" {
				continue
			}
			name, _, _ := strings.Cut(jtag, ",")
			if sf.Anonymous && name == "" {
				patchBytesFields(sf.Type, schema)
				continue
			}
			if name == "" {
				name = sf.Name
			}
			if ps, ok := props[name].(map[string]any); ok {
				patchBytesFields(sf.Type, ps)
			}
		}
	}
}
