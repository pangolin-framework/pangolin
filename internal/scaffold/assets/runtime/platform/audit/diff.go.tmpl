package audit

import (
	"fmt"
	"reflect"
	"strings"
)

// FieldChange represents one explicitly recorded field mutation in Record.Extra["changes"].
type FieldChange struct {
	Field  string `json:"field"`
	Old    any    `json:"old"`
	New    any    `json:"new"`
	Masked bool   `json:"masked,omitempty"`
}

// DiffBuilder constructs an explicit, reflection-free list of changed fields
// for Record.Extra["changes"]. Unmasked sensitive field names fail closed with
// ErrSensitiveExtraKey; use Masked for redacted changes on sensitive fields.
type DiffBuilder struct {
	changes []FieldChange
	err     error
}

// NewDiff creates an empty DiffBuilder.
func NewDiff() *DiffBuilder { return &DiffBuilder{} }

func (d *DiffBuilder) record(field string, before, after any, masked bool) *DiffBuilder {
	if d == nil || d.err != nil {
		return d
	}
	name := strings.TrimSpace(field)
	if name == "" {
		d.err = fmt.Errorf("%w: diff field name required", ErrInvalid)
		return d
	}
	if !masked && isSensitiveKey(name, nil) {
		d.err = fmt.Errorf("%w: unmasked sensitive diff field %q", ErrSensitiveExtraKey, name)
		return d
	}
	if reflect.DeepEqual(before, after) {
		return d
	}
	d.changes = append(d.changes, FieldChange{
		Field:  name,
		Old:    before,
		New:    after,
		Masked: masked,
	})
	return d
}

// String records a string field change when before != after.
func (d *DiffBuilder) String(field, before, after string) *DiffBuilder {
	return d.record(field, before, after, false)
}

// Int64 records an int64 field change when before != after.
func (d *DiffBuilder) Int64(field string, before, after int64) *DiffBuilder {
	return d.record(field, before, after, false)
}

// Bool records a bool field change when before != after.
func (d *DiffBuilder) Bool(field string, before, after bool) *DiffBuilder {
	return d.record(field, before, after, false)
}

// Masked records a pre-masked change (e.g. bank account or email) without
// tripping the sensitive-key rejection guard. Callers MUST pass masked values.
func (d *DiffBuilder) Masked(field, beforeMasked, afterMasked string) *DiffBuilder {
	if d != nil && d.err == nil {
		if isSensitiveStringValue(beforeMasked) || isSensitiveStringValue(afterMasked) {
			d.err = fmt.Errorf("%w: bearer token detected in masked diff field %q", ErrSensitiveExtraKey, field)
			return d
		}
	}
	return d.record(field, beforeMasked, afterMasked, true)
}

// Any records an arbitrary scalar/value change when !reflect.DeepEqual(before, after).
func (d *DiffBuilder) Any(field string, before, after any) *DiffBuilder {
	return d.record(field, before, after, false)
}

// Changes returns the accumulated changed fields or the first validation error.
func (d *DiffBuilder) Changes() ([]FieldChange, error) {
	if d == nil {
		return nil, nil
	}
	if d.err != nil {
		return nil, d.err
	}
	out := make([]FieldChange, len(d.changes))
	copy(out, d.changes)
	return out, nil
}

// Apply writes accumulated changes into r.Extra["changes"] when non-empty.
func (d *DiffBuilder) Apply(r *Record) error {
	if r == nil {
		return ErrInvalid
	}
	changes, err := d.Changes()
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	raw := make([]any, len(changes))
	for i, ch := range changes {
		entry := map[string]any{
			"field": ch.Field,
			"old":   ch.Old,
			"new":   ch.New,
		}
		if ch.Masked {
			entry["masked"] = true
		}
		raw[i] = entry
	}
	r.Extra = r.Extra.Clone()
	r.Extra.Set("changes", raw)
	return nil
}
