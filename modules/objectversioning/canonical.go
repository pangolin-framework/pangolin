package objectversioning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// CollectionKeyRule declares the element identity field for an array at a
// JSON Pointer path (e.g. "/items" keyed by "id") so canonicalization sorts
// array items deterministically and Diff aligns elements by key instead of index.
type CollectionKeyRule struct {
	JSONPath string
	KeyField string
}

// CollectionKey creates a CollectionKeyRule for path and keyField.
func CollectionKey(jsonPath, keyField string) CollectionKeyRule {
	p := strings.TrimSpace(jsonPath)
	if p != "" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return CollectionKeyRule{JSONPath: p, KeyField: strings.TrimSpace(keyField)}
}

// DiffOp is one RFC 6902 subset operation (add, remove, replace).
type DiffOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	From  any    `json:"from,omitempty"`
	Value any    `json:"value,omitempty"`
}

func rulesMap(rules []CollectionKeyRule) map[string]string {
	m := make(map[string]string, len(rules))
	for _, r := range rules {
		if r.JSONPath != "" && r.KeyField != "" {
			m[r.JSONPath] = r.KeyField
		}
	}
	return m
}

func decodeValue(raw any) (any, error) {
	var data []byte
	switch v := raw.(type) {
	case nil:
		return nil, ErrInvalid
	case json.RawMessage:
		data = v
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		data = b
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %v", ErrInvalid, err)
	}
	return parsed, nil
}

func escapePointerToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

func keyString(v any) string {
	switch kv := v.(type) {
	case string:
		return kv
	case json.Number:
		return kv.String()
	default:
		return fmt.Sprintf("%v", kv)
	}
}

func normalizeNode(node any, path string, keyRules map[string]string) any {
	switch tv := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, v := range tv {
			childPath := path + "/" + escapePointerToken(k)
			out[k] = normalizeNode(v, childPath, keyRules)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		keyField, hasKey := keyRules[path]
		for i, item := range tv {
			childPath := path + "/" + strconv.Itoa(i)
			if hasKey {
				if obj, ok := item.(map[string]any); ok {
					if kv, exists := obj[keyField]; exists {
						childPath = path + "/" + escapePointerToken(keyString(kv))
					}
				}
			}
			out[i] = normalizeNode(item, childPath, keyRules)
		}
		if hasKey {
			sort.SliceStable(out, func(i, j int) bool {
				mi, ok1 := out[i].(map[string]any)
				mj, ok2 := out[j].(map[string]any)
				if !ok1 || !ok2 {
					return false
				}
				return keyString(mi[keyField]) < keyString(mj[keyField])
			})
		}
		return out
	default:
		return node
	}
}

func writeCanonicalJSON(buf *bytes.Buffer, node any) error {
	switch tv := node.(type) {
	case map[string]any:
		keys := make([]string, 0, len(tv))
		for k := range tv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, tv[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range tv {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case json.Number:
		buf.WriteString(tv.String())
		return nil
	default:
		b, err := json.Marshal(tv)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}
}

// Canonicalize deterministically normalizes raw (struct, map, JSON bytes/string)
// by sorting object keys recursively and sorting arrays registered via
// CollectionKey rules, returning compact JSON text and its SHA-256 hex digest.
func Canonicalize(raw any, rules ...CollectionKeyRule) (content string, hash string, err error) {
	node, err := decodeValue(raw)
	if err != nil {
		return "", "", err
	}
	norm := normalizeNode(node, "", rulesMap(rules))
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, norm); err != nil {
		return "", "", err
	}
	content = buf.String()
	sum := sha256.Sum256([]byte(content))
	return content, hex.EncodeToString(sum[:]), nil
}

// Diff computes a flat RFC 6902 subset diff (add/remove/replace) between two
// JSON snapshots, aligning arrays registered via CollectionKey rules by their
// key field and all other arrays by index.
func Diff(fromJSON, toJSON string, rules ...CollectionKeyRule) ([]DiffOp, error) {
	a, err := decodeValue(fromJSON)
	if err != nil {
		return nil, err
	}
	b, err := decodeValue(toJSON)
	if err != nil {
		return nil, err
	}
	var ops []DiffOp
	diffNodes("", a, b, rulesMap(rules), &ops)
	return ops, nil
}

func diffNodes(path string, a, b any, keyRules map[string]string, ops *[]DiffOp) {
	if reflect.DeepEqual(a, b) {
		return
	}
	am, aIsMap := a.(map[string]any)
	bm, bIsMap := b.(map[string]any)
	if aIsMap && bIsMap {
		keySet := map[string]struct{}{}
		for k := range am {
			keySet[k] = struct{}{}
		}
		for k := range bm {
			keySet[k] = struct{}{}
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childPath := path + "/" + escapePointerToken(k)
			av, inA := am[k]
			bv, inB := bm[k]
			switch {
			case !inA && inB:
				*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bv})
			case inA && !inB:
				*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: av})
			default:
				diffNodes(childPath, av, bv, keyRules, ops)
			}
		}
		return
	}

	as, aIsSlice := a.([]any)
	bs, bIsSlice := b.([]any)
	if aIsSlice && bIsSlice {
		if keyField, ok := keyRules[path]; ok {
			diffKeyedSlice(path, as, bs, keyField, keyRules, ops)
			return
		}
		maxLen := max(len(as), len(bs))
		for i := 0; i < maxLen; i++ {
			childPath := path + "/" + strconv.Itoa(i)
			switch {
			case i >= len(as):
				*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bs[i]})
			case i >= len(bs):
				*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: as[i]})
			default:
				diffNodes(childPath, as[i], bs[i], keyRules, ops)
			}
		}
		return
	}

	*ops = append(*ops, DiffOp{Op: "replace", Path: path, From: a, Value: b})
}

func diffKeyedSlice(path string, a, b []any, keyField string, keyRules map[string]string, ops *[]DiffOp) {
	indexByKey := func(list []any) (map[string]any, bool) {
		m := make(map[string]any, len(list))
		for _, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			kv, exists := obj[keyField]
			if !exists {
				return nil, false
			}
			m[keyString(kv)] = obj
		}
		return m, true
	}
	am, okA := indexByKey(a)
	bm, okB := indexByKey(b)
	if !okA || !okB {
		*ops = append(*ops, DiffOp{Op: "replace", Path: path, From: a, Value: b})
		return
	}
	keySet := map[string]struct{}{}
	for k := range am {
		keySet[k] = struct{}{}
	}
	for k := range bm {
		keySet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		childPath := path + "[" + keyField + "=" + k + "]"
		av, inA := am[k]
		bv, inB := bm[k]
		switch {
		case !inA && inB:
			*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bv})
		case inA && !inB:
			*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: av})
		default:
			diffNodes(childPath, av, bv, keyRules, ops)
		}
	}
}
