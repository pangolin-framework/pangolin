package jsonschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode"
)

// DecodeStrict strictly decodes raw JSON bytes into T, rejecting oversized
// payloads, empty/null inputs, invalid JSON, duplicate or Unicode case-folded
// colliding keys, unknown fields, and trailing tokens, then invokes Validate().
func DecodeStrict[T any](raw []byte, maxBytes int64) (T, error) {
	var body T
	if maxBytes > 0 && int64(len(raw)) > maxBytes {
		return body, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrBodyTooLarge, len(raw), maxBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return body, fmt.Errorf("%w: empty, null, or invalid JSON", ErrMalformedJSON)
	}
	if err := rejectDuplicateJSONKeys(trimmed); err != nil {
		return body, fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return body, fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return body, fmt.Errorf("%w: trailing JSON token", ErrMalformedJSON)
	}
	if isNilValue(body) {
		return body, fmt.Errorf("%w: decoded value is nil", ErrMalformedJSON)
	}
	if v, ok := any(body).(interface{ Validate() error }); ok {
		if !isNilValue(v) {
			if err := v.Validate(); err != nil {
				return body, fmt.Errorf("%w: %w", ErrValidation, err)
			}
		}
	} else if v, ok := any(&body).(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return body, fmt.Errorf("%w: %w", ErrValidation, err)
		}
	}
	return body, nil
}

// CanonicalJSON marshals v into deterministic canonical JSON bytes (sorted
// object keys, preserved numbers via json.Number).
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return CanonicalJSONBytes(raw)
}

// CanonicalJSONBytes parses raw JSON (with UseNumber) and re-encodes it with
// deterministic sorted object keys. Rejects duplicate/folded keys.
func CanonicalJSONBytes(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid JSON", ErrMalformedJSON)
	}
	if err := rejectDuplicateJSONKeys(trimmed); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedJSON, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing JSON token", ErrMalformedJSON)
	}
	return json.Marshal(val)
}

func rejectDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type frame struct {
		isObj     bool
		expectKey bool
		seen      map[string]struct{}
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{isObj: true, expectKey: true, seen: map[string]struct{}{}})
			case '[':
				if len(stack) > 0 && stack[len(stack)-1].isObj {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{isObj: false})
			case '}', ']':
				if len(stack) == 0 {
					return ErrMalformedJSON
				}
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if len(stack) > 0 && stack[len(stack)-1].isObj {
			top := &stack[len(stack)-1]
			if top.expectKey {
				key, ok := tok.(string)
				if !ok {
					return ErrMalformedJSON
				}
				folded := canonicalFold(key)
				if _, dup := top.seen[folded]; dup {
					return fmt.Errorf("duplicate or folded JSON key %q", key)
				}
				top.seen[folded] = struct{}{}
				top.expectKey = false
			} else {
				top.expectKey = true
			}
		}
	}
}

func canonicalFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		minR := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minR {
				minR = next
			}
		}
		b.WriteRune(minR)
	}
	return b.String()
}

func isNilValue(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
