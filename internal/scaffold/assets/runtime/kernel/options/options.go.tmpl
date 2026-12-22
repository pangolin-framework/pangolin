// Package options provides opt-in, strongly typed startup options for
// Root-composed modules. It depends only on kernel/module, kernel/config, and
// the Go standard library.
//
// Options are materialized once inside kernel/runtime.StartRoot after
// readerWithDefaults succeeds and before comp.seal runs. Precedence is:
// Defaults() < Configure delegates (in order) < config.Reader keys
// (SetDefault < defaults < file < environment < cli).
//
// First-version exclusions: post-bind generic PostConfigure mutation, Named
// Options API (use di.NewKey or distinct Go types), per-request Snapshot
// rebinding, and hot-reload Monitor subscriptions.
package options

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

// Sentinel error categories returned via Error.Unwrap so callers can classify
// failures using errors.Is without inspecting raw configuration values.
var (
	ErrInvalidSpec        = errors.New("OPTIONS_INVALID_SPEC")
	ErrUnsupportedBuilder = errors.New("OPTIONS_UNSUPPORTED_BUILDER")
	ErrConfigure          = errors.New("OPTIONS_CONFIGURE_FAILED")
	ErrBind               = errors.New("OPTIONS_BIND_FAILED")
	ErrValidate           = errors.New("OPTIONS_VALIDATE_FAILED")
	ErrFreeze             = errors.New("OPTIONS_FREEZE_FAILED")
	ErrNotMaterialized    = errors.New("OPTIONS_NOT_MATERIALIZED")
)

// Stage identifies the options registration or materialization phase where a
// failure occurred.
type Stage string

const (
	StageRegister  Stage = "register"
	StageDefaults  Stage = "defaults"
	StageConfigure Stage = "configure"
	StageBind      Stage = "bind"
	StageValidate  Stage = "validate"
	StageFreeze    Stage = "freeze"
)

// FieldError carries a controlled field name and machine-readable code that
// Configure, Bind, or Validate callbacks may return (or wrap) to surface safe
// diagnostics without leaking raw configuration values.
type FieldError struct {
	Field string
	Code  string
}

// NewFieldError creates a FieldError with trimmed field and code values.
func NewFieldError(field, code string) error {
	return &FieldError{
		Field: strings.TrimSpace(field),
		Code:  strings.TrimSpace(code),
	}
}

func (e *FieldError) Error() string {
	if e == nil {
		return "invalid field"
	}
	if e.Field == "" && e.Code == "" {
		return "invalid field"
	}
	if e.Code == "" {
		return fmt.Sprintf("field=%s", e.Field)
	}
	if e.Field == "" {
		return fmt.Sprintf("code=%s", e.Code)
	}
	return fmt.Sprintf("field=%s code=%s", e.Field, e.Code)
}

// Error reports a sanitized options failure carrying only the category, module
// owner, options type name, stage, and optional controlled field/code markers.
// It never includes raw configuration values, arbitrary callback error text, or
// panic payloads.
type Error struct {
	Kind  error
	Owner string
	Type  string
	Stage Stage
	Field string
	Code  string
}

func (e *Error) Error() string {
	if e == nil {
		return "options error"
	}
	parts := make([]string, 0, 5)
	if e.Kind != nil {
		parts = append(parts, e.Kind.Error())
	} else {
		parts = append(parts, "options error")
	}
	if e.Owner != "" {
		parts = append(parts, "owner="+e.Owner)
	}
	if e.Type != "" {
		parts = append(parts, "type="+e.Type)
	}
	if e.Stage != "" {
		parts = append(parts, "stage="+string(e.Stage))
	}
	if e.Field != "" {
		parts = append(parts, "field="+e.Field)
	}
	if e.Code != "" {
		parts = append(parts, "code="+e.Code)
	}
	return strings.Join(parts, " ")
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Kind
}

// Configure mutates a cloned default value before config.Reader binding runs.
type Configure[T any] func(*T) error

// Spec defines the pure value factory, optional pre-bind Configure delegates,
// config.Reader binder, validator, and defensive Clone function for T.
type Spec[T any] struct {
	Defaults  func() T
	Configure []Configure[T]
	Bind      func(config.Reader, *T) error
	Validate  func(T) error
	Clone     func(T) T
}

// Options holds a frozen snapshot accessor for T. Each call to Value returns an
// isolated copy produced by Spec.Clone.
type Options[T any] struct {
	read func() T
}

// Value returns an isolated copy of the frozen options value, or the zero value
// of T when Options is uninitialized.
func (o Options[T]) Value() T {
	if o.read == nil {
		var zero T
		return zero
	}
	return o.read()
}

// NewStatic constructs an Options[T] snapshot from an already-validated value
// using clone to isolate both the stored snapshot and every Value call.
func NewStatic[T any](value T, clone func(T) T) (Options[T], error) {
	typeName := typeNameOf[T]()
	if clone == nil {
		return Options[T]{}, &Error{
			Kind:  ErrInvalidSpec,
			Type:  typeName,
			Stage: StageRegister,
			Field: "clone",
		}
	}
	snapshot := clone(value)
	return Options[T]{read: func() T { return clone(snapshot) }}, nil
}

type configRegistrar interface {
	OnConfig(func(config.Reader) error) error
}

type ownerProvider interface {
	Owner() string
}

// Add registers a module-private Singleton Options[T] and schedules a single
// reader-only materialization callback to run after readerWithDefaults succeeds
// and before comp.seal executes.
//
// Bare T is intentionally not registered so mutable reference fields inside T
// cannot be silently aliased across consumers. Cross-module visibility requires
// explicit module Export and direct DependsOn edges.
func Add[T any](b module.RootBuilder, spec Spec[T]) error {
	typeName := typeNameOf[T]()
	if isNilInterface(b) {
		return &Error{Kind: ErrUnsupportedBuilder, Type: typeName, Stage: StageRegister}
	}
	owner := ""
	if op, ok := b.(ownerProvider); ok {
		owner = strings.TrimSpace(op.Owner())
	}
	reg, ok := b.(configRegistrar)
	if !ok {
		return &Error{Kind: ErrUnsupportedBuilder, Owner: owner, Type: typeName, Stage: StageRegister}
	}
	if missing := missingSpecField(spec); missing != "" {
		return &Error{Kind: ErrInvalidSpec, Owner: owner, Type: typeName, Stage: StageRegister, Field: missing}
	}
	steps := make([]Configure[T], len(spec.Configure))
	for i, fn := range spec.Configure {
		if fn == nil {
			return &Error{
				Kind:  ErrInvalidSpec,
				Owner: owner,
				Type:  typeName,
				Stage: StageRegister,
				Field: fmt.Sprintf("configure[%d]", i),
			}
		}
		steps[i] = fn
	}

	var readerFn atomic.Pointer[func() T]
	if err := module.AddSingleton(b.Services(), func() (Options[T], error) {
		fn := readerFn.Load()
		if fn == nil || *fn == nil {
			return Options[T]{}, &Error{
				Kind:  ErrNotMaterialized,
				Owner: owner,
				Type:  typeName,
				Stage: StageFreeze,
			}
		}
		return Options[T]{read: *fn}, nil
	}); err != nil {
		return err
	}

	err := reg.OnConfig(func(r config.Reader) (err error) {
		if isNilInterface(r) {
			return &Error{Kind: ErrBind, Owner: owner, Type: typeName, Stage: StageBind, Code: "nil_reader"}
		}
		stage := StageDefaults
		defer func() {
			if recover() != nil {
				err = &Error{
					Kind:  stageKind(stage),
					Owner: owner,
					Type:  typeName,
					Stage: stage,
					Code:  "panic",
				}
			}
		}()

		v := spec.Clone(spec.Defaults())
		stage = StageConfigure
		for _, fn := range steps {
			if e := fn(&v); e != nil {
				return safeError(ErrConfigure, owner, typeName, StageConfigure, e)
			}
		}
		// Clone after Configure so a delegate that retained *T cannot mutate the
		// value consumed by Bind, Validate, or the frozen snapshot.
		v = spec.Clone(v)

		stage = StageBind
		if e := spec.Bind(r, &v); e != nil {
			return safeError(ErrBind, owner, typeName, StageBind, e)
		}

		stage = StageValidate
		if e := spec.Validate(spec.Clone(v)); e != nil {
			return safeError(ErrValidate, owner, typeName, StageValidate, e)
		}

		stage = StageFreeze
		snapshot := spec.Clone(v)
		fn := func() T { return spec.Clone(snapshot) }
		readerFn.Store(&fn)
		return nil
	})
	if err != nil {
		return &Error{
			Kind:  ErrUnsupportedBuilder,
			Owner: owner,
			Type:  typeName,
			Stage: StageRegister,
			Code:  "registration_closed",
		}
	}
	return nil
}

func missingSpecField[T any](spec Spec[T]) string {
	switch {
	case spec.Defaults == nil:
		return "defaults"
	case spec.Bind == nil:
		return "bind"
	case spec.Validate == nil:
		return "validate"
	case spec.Clone == nil:
		return "clone"
	default:
		return ""
	}
}

func stageKind(stage Stage) error {
	switch stage {
	case StageConfigure:
		return ErrConfigure
	case StageBind:
		return ErrBind
	case StageValidate:
		return ErrValidate
	default:
		return ErrFreeze
	}
}

func safeError(kind error, owner, typeName string, stage Stage, cause error) error {
	out := &Error{
		Kind:  kind,
		Owner: owner,
		Type:  typeName,
		Stage: stage,
	}
	var fe *FieldError
	if errors.As(cause, &fe) && fe != nil {
		out.Field = strings.TrimSpace(fe.Field)
		out.Code = strings.TrimSpace(fe.Code)
	}
	return out
}

func typeNameOf[T any]() string {
	t := reflect.TypeFor[T]()
	if t == nil {
		return "<nil>"
	}
	return t.String()
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
