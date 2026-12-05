package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrInvalidExtension indicates an invalid entity extension definition or value.
	ErrInvalidExtension = errors.New("DOMAIN_INVALID_EXTENSION")
	// ErrExtensionValidation indicates one or more ExtraProperties failed schema validation.
	ErrExtensionValidation = errors.New("DOMAIN_EXTENSION_VALIDATION_FAILED")
)

// ExtraProperties provides controlled, type-safe dynamic extension storage on
// domain entities without modifying core module source code.
type ExtraProperties struct {
	values map[string]any
}

// NewExtraProperties creates an ExtraProperties initialized with a defensive copy of initial.
func NewExtraProperties(initial map[string]any) ExtraProperties {
	if len(initial) == 0 {
		return ExtraProperties{}
	}
	cp := make(map[string]any, len(initial))
	for k, v := range initial {
		cp[k] = cloneValue(v)
	}
	return ExtraProperties{values: cp}
}

// HasExtraProperties is the capability interface satisfied by entities embedding
// or exposing ExtraProperties.
type HasExtraProperties interface {
	GetExtraProperties() *ExtraProperties
}

// GetExtraProperties implements HasExtraProperties when ExtraProperties is embedded.
func (e *ExtraProperties) GetExtraProperties() *ExtraProperties { return e }

// Set stores key -> val. Setting val to nil removes key.
func (e *ExtraProperties) Set(key string, val any) {
	if e == nil {
		return
	}
	k := strings.TrimSpace(key)
	if k == "" {
		return
	}
	if val == nil {
		if e.values != nil {
			delete(e.values, k)
		}
		return
	}
	if e.values == nil {
		e.values = make(map[string]any)
	}
	e.values[k] = cloneValue(val)
}

// Delete removes key.
func (e *ExtraProperties) Delete(key string) {
	if e == nil || e.values == nil {
		return
	}
	delete(e.values, strings.TrimSpace(key))
}

// Has reports whether key exists.
func (e ExtraProperties) Has(key string) bool {
	if e.values == nil {
		return false
	}
	_, ok := e.values[strings.TrimSpace(key)]
	return ok
}

// Get returns a defensive copy of the raw value for key.
func (e ExtraProperties) Get(key string) (any, bool) {
	if e.values == nil {
		return nil, false
	}
	v, ok := e.values[strings.TrimSpace(key)]
	if !ok {
		return nil, false
	}
	return cloneValue(v), true
}

// GetString returns key as a string if present and string-typed.
func (e ExtraProperties) GetString(key string) (string, bool) {
	v, ok := e.Get(key)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// GetInt64 returns key as an int64 if present and integer/json.Number/exact float64 typed.
func (e ExtraProperties) GetInt64(key string) (int64, bool) {
	v, ok := e.Get(key)
	if !ok {
		return 0, false
	}
	return asInt64(v)
}

// GetFloat64 returns key as a float64 if present and numeric.
func (e ExtraProperties) GetFloat64(key string) (float64, bool) {
	v, ok := e.Get(key)
	if !ok {
		return 0, false
	}
	return asFloat64(v)
}

// GetBool returns key as a bool if present and bool-typed.
func (e ExtraProperties) GetBool(key string) (bool, bool) {
	v, ok := e.Get(key)
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

// Clone returns an independent deep copy of e.
func (e ExtraProperties) Clone() ExtraProperties {
	return NewExtraProperties(e.values)
}

// Keys returns all present property keys in sorted order.
func (e ExtraProperties) Keys() []string {
	if len(e.values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(e.values))
	for k := range e.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Map returns a defensive shallow/deep copy as a standard map.
func (e ExtraProperties) Map() map[string]any {
	if len(e.values) == 0 {
		return map[string]any{}
	}
	return NewExtraProperties(e.values).values
}

// MarshalJSON encodes ExtraProperties as a JSON object ("{}" when empty).
func (e ExtraProperties) MarshalJSON() ([]byte, error) {
	if len(e.values) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(e.values)
}

// UnmarshalJSON decodes a JSON object into ExtraProperties preserving exact integer numbers.
func (e *ExtraProperties) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		e.values = nil
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return err
	}
	e.values = m
	return nil
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(tv))
		for k, val := range tv {
			cp[k] = cloneValue(val)
		}
		return cp
	case []any:
		cp := make([]any, len(tv))
		for i, val := range tv {
			cp[i] = cloneValue(val)
		}
		return cp
	default:
		return v
	}
}

func asInt64(v any) (int64, bool) {
	switch tv := v.(type) {
	case int:
		return int64(tv), true
	case int8:
		return int64(tv), true
	case int16:
		return int64(tv), true
	case int32:
		return int64(tv), true
	case int64:
		return tv, true
	case uint:
		if uint64(tv) <= math.MaxInt64 {
			return int64(tv), true
		}
	case uint32:
		return int64(tv), true
	case uint64:
		if tv <= math.MaxInt64 {
			return int64(tv), true
		}
	case json.Number:
		if i, err := tv.Int64(); err == nil {
			return i, true
		}
	case float64:
		if !math.IsNaN(tv) && !math.IsInf(tv, 0) && math.Trunc(tv) == tv && tv >= math.MinInt64 && tv <= math.MaxInt64 {
			return int64(tv), true
		}
	}
	return 0, false
}

func asFloat64(v any) (float64, bool) {
	switch tv := v.(type) {
	case float32:
		return float64(tv), true
	case float64:
		if !math.IsNaN(tv) && !math.IsInf(tv, 0) {
			return tv, true
		}
	case json.Number:
		if f, err := strconv.ParseFloat(tv.String(), 64); err == nil {
			return f, true
		}
	default:
		if i, ok := asInt64(v); ok {
			return float64(i), true
		}
	}
	return 0, false
}

// PropertyType identifies the expected runtime Go/JSON type of an extension property.
type PropertyType string

const (
	PropString PropertyType = "string"
	PropInt64  PropertyType = "int64"
	PropFloat  PropertyType = "float64"
	PropBool   PropertyType = "bool"
)

// PropertyDefinition declares schema, constraints, default, and API exposure
// for one dynamic extension property on a domain entity type.
type PropertyDefinition struct {
	Name        string
	Type        PropertyType
	Required    bool
	MinLength   *int
	MaxLength   *int
	MinValue    *float64
	MaxValue    *float64
	Enum        []string
	Default     any
	ExposeInAPI bool
	Validator   func(value any) error
}

// ExtensionViolation describes one validation error on a specific property.
type ExtensionViolation struct {
	Property string `json:"property"`
	Message  string `json:"message"`
}

// ExtensionValidationError collects all ExtraProperties validation failures.
type ExtensionValidationError struct {
	EntityType string               `json:"entity_type"`
	Violations []ExtensionViolation `json:"violations"`
}

func (e *ExtensionValidationError) Error() string {
	parts := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		parts[i] = v.Property + ": " + v.Message
	}
	return fmt.Sprintf("%s (%s): %s", ErrExtensionValidation.Error(), e.EntityType, strings.Join(parts, "; "))
}

func (e *ExtensionValidationError) Unwrap() error { return ErrExtensionValidation }

// ExtensionManager manages declarative entity property extensions without
// modifying existing module source code.
type ExtensionManager struct {
	mu       sync.RWMutex
	entities map[string]map[string]PropertyDefinition
}

// NewExtensionManager creates an empty ExtensionManager.
func NewExtensionManager() *ExtensionManager {
	return &ExtensionManager{
		entities: make(map[string]map[string]PropertyDefinition),
	}
}

// Register declares an extension property on entityType.
func (m *ExtensionManager) Register(entityType string, def PropertyDefinition) error {
	if m == nil {
		return ErrInvalidExtension
	}
	et := strings.TrimSpace(entityType)
	def.Name = strings.TrimSpace(def.Name)
	if et == "" || def.Name == "" {
		return fmt.Errorf("%w: entityType and property name required", ErrInvalidExtension)
	}
	switch def.Type {
	case PropString, PropInt64, PropFloat, PropBool:
	default:
		return fmt.Errorf("%w: unsupported property type %q", ErrInvalidExtension, def.Type)
	}
	if def.MinLength != nil && def.MaxLength != nil && *def.MinLength > *def.MaxLength {
		return fmt.Errorf("%w: minLength > maxLength", ErrInvalidExtension)
	}
	if def.MinValue != nil && def.MaxValue != nil && *def.MinValue > *def.MaxValue {
		return fmt.Errorf("%w: minValue > maxValue", ErrInvalidExtension)
	}
	if def.Default != nil {
		if msg := validatePropValue(def, def.Default); msg != "" {
			return fmt.Errorf("%w: invalid default for %q: %s", ErrInvalidExtension, def.Name, msg)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entities[et] == nil {
		m.entities[et] = make(map[string]PropertyDefinition)
	}
	if _, dup := m.entities[et][def.Name]; dup {
		return fmt.Errorf("%w: duplicate property %q on %q", ErrInvalidExtension, def.Name, et)
	}
	m.entities[et][def.Name] = def
	return nil
}

// Definitions returns all registered property definitions for entityType in sorted order.
func (m *ExtensionManager) Definitions(entityType string) []PropertyDefinition {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defs := m.entities[strings.TrimSpace(entityType)]
	out := make([]PropertyDefinition, 0, len(defs))
	for _, d := range defs {
		out = append(out, d)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ApplyDefaults populates missing properties in props with declared Default values.
func (m *ExtensionManager) ApplyDefaults(entityType string, props *ExtraProperties) {
	if m == nil || props == nil {
		return
	}
	for _, d := range m.Definitions(entityType) {
		if d.Default != nil && !props.Has(d.Name) {
			props.Set(d.Name, d.Default)
		}
	}
}

// FilterAPIProperties returns a copy containing only properties whose
// ExposeInAPI is true.
func (m *ExtensionManager) FilterAPIProperties(entityType string, props ExtraProperties) ExtraProperties {
	if m == nil {
		return ExtraProperties{}
	}
	out := ExtraProperties{}
	for _, d := range m.Definitions(entityType) {
		if d.ExposeInAPI {
			if v, ok := props.Get(d.Name); ok {
				out.Set(d.Name, v)
			}
		}
	}
	return out
}

// ValidateExtraProperties validates props against all registered definitions
// for entityType.
func (m *ExtensionManager) ValidateExtraProperties(entityType string, props ExtraProperties) error {
	if m == nil {
		return nil
	}
	et := strings.TrimSpace(entityType)
	defs := m.Definitions(et)
	var violations []ExtensionViolation
	for _, d := range defs {
		val, present := props.Get(d.Name)
		if !present {
			if d.Required {
				violations = append(violations, ExtensionViolation{Property: d.Name, Message: "is required"})
			}
			continue
		}
		if msg := validatePropValue(d, val); msg != "" {
			violations = append(violations, ExtensionViolation{Property: d.Name, Message: msg})
		}
	}
	if len(violations) > 0 {
		return &ExtensionValidationError{EntityType: et, Violations: violations}
	}
	return nil
}

func validatePropValue(d PropertyDefinition, val any) string {
	switch d.Type {
	case PropString:
		s, ok := val.(string)
		if !ok {
			return "must be a string"
		}
		if d.MinLength != nil && len([]rune(s)) < *d.MinLength {
			return fmt.Sprintf("length must be >= %d", *d.MinLength)
		}
		if d.MaxLength != nil && len([]rune(s)) > *d.MaxLength {
			return fmt.Sprintf("length must be <= %d", *d.MaxLength)
		}
		if len(d.Enum) > 0 && !slices.Contains(d.Enum, s) {
			return fmt.Sprintf("must be one of %v", d.Enum)
		}
	case PropInt64:
		i, ok := asInt64(val)
		if !ok {
			return "must be an integer"
		}
		f := float64(i)
		if d.MinValue != nil && f < *d.MinValue {
			return fmt.Sprintf("must be >= %v", *d.MinValue)
		}
		if d.MaxValue != nil && f > *d.MaxValue {
			return fmt.Sprintf("must be <= %v", *d.MaxValue)
		}
	case PropFloat:
		f, ok := asFloat64(val)
		if !ok {
			return "must be a number"
		}
		if d.MinValue != nil && f < *d.MinValue {
			return fmt.Sprintf("must be >= %v", *d.MinValue)
		}
		if d.MaxValue != nil && f > *d.MaxValue {
			return fmt.Sprintf("must be <= %v", *d.MaxValue)
		}
	case PropBool:
		if _, ok := val.(bool); !ok {
			return "must be a boolean"
		}
	}
	if d.Validator != nil {
		if err := d.Validator(val); err != nil {
			return err.Error()
		}
	}
	return ""
}
