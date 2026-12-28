package cel

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// DecodeInputJSON decodes a JSON object into CEL runtime values using UseNumber
// and type-guided coercion from env so integers preserve int64/uint64 precision
// and timestamps, durations, and bytes decode to their native Go types.
func DecodeInputJSON(raw json.RawMessage, env *TypeEnv) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON input: %w", ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data in JSON input", ErrInvalid)
	}
	if root == nil {
		return nil, nil
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: JSON input must be an object", ErrInvalid)
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		t := TypeDyn
		if env != nil {
			if declared, found := env.Lookup(k); found {
				t = declared
			}
		}
		cv, err := coerceJSONValue(v, t)
		if err != nil {
			return nil, fmt.Errorf("%w: field %q: %w", ErrInvalid, k, err)
		}
		out[k] = cv
	}
	return out, nil
}

func coerceJSONValue(v any, t Type) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch tv := v.(type) {
	case json.Number:
		return coerceJSONNumber(tv, t)
	case string:
		switch t.Kind {
		case KindTimestamp:
			ts, err := time.Parse(time.RFC3339Nano, tv)
			if err != nil {
				return nil, fmt.Errorf("invalid timestamp %q: %w", tv, err)
			}
			return ts, nil
		case KindDuration:
			d, err := time.ParseDuration(tv)
			if err != nil {
				return nil, fmt.Errorf("invalid duration %q: %w", tv, err)
			}
			return d, nil
		case KindBytes:
			bs, err := base64.StdEncoding.DecodeString(tv)
			if err != nil {
				return nil, fmt.Errorf("invalid base64 bytes: %w", err)
			}
			return bs, nil
		default:
			return tv, nil
		}
	case []any:
		elemType := TypeDyn
		if t.Kind == KindList && t.Elem != nil {
			elemType = *t.Elem
		}
		out := make([]any, len(tv))
		for i, item := range tv {
			cv, err := coerceJSONValue(item, elemType)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			out[i] = cv
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			subType := TypeDyn
			switch t.Kind {
			case KindObject:
				if ft, ok := t.Fields[k]; ok {
					subType = ft
				}
			case KindMap:
				if t.Val != nil {
					subType = *t.Val
				}
			}
			cv, err := coerceJSONValue(val, subType)
			if err != nil {
				return nil, fmt.Errorf(".%s: %w", k, err)
			}
			out[k] = cv
		}
		return out, nil
	default:
		return tv, nil
	}
}

func coerceJSONNumber(n json.Number, t Type) (any, error) {
	s := n.String()
	switch t.Kind {
	case KindInt:
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid int64 %q: %w", s, err)
		}
		return i, nil
	case KindUint:
		u, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid uint64 %q: %w", s, err)
		}
		return u, nil
	case KindDouble:
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid float64 %q: %w", s, err)
		}
		return f, nil
	default:
		if !strings.ContainsAny(s, ".eE") {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i, nil
			}
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q: %w", s, err)
		}
		return f, nil
	}
}
