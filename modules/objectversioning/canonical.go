package objectversioning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// CollectionKeyRule declares the element identity field for an array at a
// JSON Pointer path (e.g. "/items" or "/orders/*/items" keyed by "id") so
// canonicalization sorts array items deterministically and Diff aligns elements
// by key instead of index.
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

type compiledKeyRule struct {
	segments []string
	keyField string
	literal  int
}

func compileKeyRules(rules []CollectionKeyRule) []compiledKeyRule {
	out := make([]compiledKeyRule, 0, len(rules))
	for _, r := range rules {
		p := strings.TrimSpace(r.JSONPath)
		kf := strings.TrimSpace(r.KeyField)
		if p == "" || kf == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		trimmed := strings.TrimPrefix(p, "/")
		var segs []string
		if trimmed != "" {
			segs = strings.Split(trimmed, "/")
		}
		lit := 0
		for _, seg := range segs {
			if seg != "*" {
				lit++
			}
		}
		out = append(out, compiledKeyRule{segments: segs, keyField: kf, literal: lit})
	}
	return out
}

func matchKeyRule(ruleSegs []string, rules []compiledKeyRule) (string, bool) {
	bestLit := -1
	bestField := ""
	for _, r := range rules {
		if len(r.segments) != len(ruleSegs) {
			continue
		}
		matched := true
		for i := range r.segments {
			if r.segments[i] != "*" && r.segments[i] != ruleSegs[i] {
				matched = false
				break
			}
		}
		if matched && r.literal >= bestLit {
			bestLit = r.literal
			bestField = r.keyField
		}
	}
	return bestField, bestLit >= 0
}

func canonicalizeNumber(n json.Number) (json.Number, error) {
	s := strings.TrimSpace(string(n))
	if s == "" {
		return "", fmt.Errorf("%w: empty number", ErrInvalid)
	}
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	mantissa := s
	exp := new(big.Int)
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa = s[:idx]
		expStr := s[idx+1:]
		if _, ok := exp.SetString(expStr, 10); !ok {
			return "", fmt.Errorf("%w: invalid number exponent %q", ErrInvalid, n)
		}
	}
	intPart := mantissa
	fracPart := ""
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		intPart = mantissa[:dot]
		fracPart = mantissa[dot+1:]
		if len(fracPart) > 0 {
			exp.Sub(exp, big.NewInt(int64(len(fracPart))))
		}
	}
	digits := strings.TrimLeft(intPart+fracPart, "0")
	if digits == "" {
		return json.Number("0"), nil
	}
	trimmed := strings.TrimRight(digits, "0")
	if tz := len(digits) - len(trimmed); tz > 0 {
		exp.Add(exp, big.NewInt(int64(tz)))
		digits = trimmed
	}

	const maxPlainPad = 1000
	dotPos := new(big.Int).Add(exp, big.NewInt(int64(len(digits))))
	var res string
	switch {
	case exp.Sign() >= 0 && exp.IsInt64() && exp.Int64() <= maxPlainPad:
		res = digits + strings.Repeat("0", int(exp.Int64()))
	case exp.Sign() < 0 && dotPos.Sign() > 0:
		pos := int(dotPos.Int64())
		res = digits[:pos] + "." + digits[pos:]
	case exp.Sign() < 0 && dotPos.Sign() <= 0 && dotPos.IsInt64() && dotPos.Int64() >= -maxPlainPad:
		res = "0." + strings.Repeat("0", int(-dotPos.Int64())) + digits
	default:
		sciExp := new(big.Int).Sub(dotPos, big.NewInt(1))
		if len(digits) == 1 {
			res = digits + "e" + sciExp.String()
		} else {
			res = digits[:1] + "." + digits[1:] + "e" + sciExp.String()
		}
	}
	if neg {
		res = "-" + res
	}
	return json.Number(res), nil
}

func normalizeNumbers(node any) (any, error) {
	switch tv := node.(type) {
	case json.Number:
		return canonicalizeNumber(tv)
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, v := range tv {
			nv, err := normalizeNumbers(v)
			if err != nil {
				return nil, err
			}
			out[k] = nv
		}
		return out, nil
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			nv, err := normalizeNumbers(item)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return out, nil
	default:
		return node, nil
	}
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
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing JSON data", ErrInvalid)
	}
	return normalizeNumbers(parsed)
}

func escapePointerToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

func escapeKeyToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	tok = strings.ReplaceAll(tok, "/", "~1")
	return strings.ReplaceAll(tok, "]", "~2")
}

func keyString(v any) string {
	switch kv := v.(type) {
	case nil:
		return "null"
	case string:
		return "s:" + kv
	case json.Number:
		return "n:" + kv.String()
	case bool:
		if kv {
			return "b:true"
		}
		return "b:false"
	default:
		var buf bytes.Buffer
		if err := writeCanonicalJSON(&buf, kv); err == nil {
			return "j:" + buf.String()
		}
		return fmt.Sprintf("v:%v", kv)
	}
}

type sortKey struct {
	group     int
	primary   string
	canonical string
}

func buildSortKey(item any, keyField string) sortKey {
	var buf bytes.Buffer
	_ = writeCanonicalJSON(&buf, item)
	canon := buf.String()
	if m, ok := item.(map[string]any); ok {
		if kv, exists := m[keyField]; exists {
			return sortKey{group: 0, primary: keyString(kv), canonical: canon}
		}
		return sortKey{group: 1, canonical: canon}
	}
	return sortKey{group: 2, canonical: canon}
}

func appendSeg(base []string, seg string) []string {
	next := make([]string, len(base)+1)
	copy(next, base)
	next[len(base)] = seg
	return next
}

func normalizeNode(node any, ruleSegs []string, keyRules []compiledKeyRule) any {
	switch tv := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, v := range tv {
			childSegs := appendSeg(ruleSegs, escapePointerToken(k))
			out[k] = normalizeNode(v, childSegs, keyRules)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		keyField, hasKey := matchKeyRule(ruleSegs, keyRules)
		for i, item := range tv {
			seg := strconv.Itoa(i)
			if hasKey {
				if obj, ok := item.(map[string]any); ok {
					if kv, exists := obj[keyField]; exists {
						seg = escapePointerToken(keyString(kv))
					}
				}
			}
			out[i] = normalizeNode(item, appendSeg(ruleSegs, seg), keyRules)
		}
		if hasKey && len(out) > 1 {
			keys := make([]sortKey, len(out))
			order := make([]int, len(out))
			for i, item := range out {
				keys[i] = buildSortKey(item, keyField)
				order[i] = i
			}
			sort.SliceStable(order, func(i, j int) bool {
				ki, kj := keys[order[i]], keys[order[j]]
				if ki.group != kj.group {
					return ki.group < kj.group
				}
				if ki.primary != kj.primary {
					return ki.primary < kj.primary
				}
				return ki.canonical < kj.canonical
			})
			sorted := make([]any, len(out))
			for i, idx := range order {
				sorted[i] = out[idx]
			}
			out = sorted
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
// by sorting object keys recursively, normalizing JSON numbers, and sorting
// arrays registered via CollectionKey rules, returning compact JSON text and
// its SHA-256 hex digest.
func Canonicalize(raw any, rules ...CollectionKeyRule) (content string, hash string, err error) {
	node, err := decodeValue(raw)
	if err != nil {
		return "", "", err
	}
	norm := normalizeNode(node, nil, compileKeyRules(rules))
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
	diffNodes("", nil, a, b, compileKeyRules(rules), &ops)
	return ops, nil
}

func diffNodes(displayPath string, ruleSegs []string, a, b any, keyRules []compiledKeyRule, ops *[]DiffOp) {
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
			tok := escapePointerToken(k)
			childPath := displayPath + "/" + tok
			childSegs := appendSeg(ruleSegs, tok)
			av, inA := am[k]
			bv, inB := bm[k]
			switch {
			case !inA && inB:
				*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bv})
			case inA && !inB:
				*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: av})
			default:
				diffNodes(childPath, childSegs, av, bv, keyRules, ops)
			}
		}
		return
	}

	as, aIsSlice := a.([]any)
	bs, bIsSlice := b.([]any)
	if aIsSlice && bIsSlice {
		if keyField, ok := matchKeyRule(ruleSegs, keyRules); ok {
			diffKeyedSlice(displayPath, ruleSegs, as, bs, keyField, keyRules, ops)
			return
		}
		diffIndexSlice(displayPath, ruleSegs, as, bs, keyRules, ops)
		return
	}

	*ops = append(*ops, DiffOp{Op: "replace", Path: displayPath, From: a, Value: b})
}

func diffIndexSlice(displayPath string, ruleSegs []string, as, bs []any, keyRules []compiledKeyRule, ops *[]DiffOp) {
	maxLen := max(len(as), len(bs))
	for i := 0; i < maxLen; i++ {
		idxStr := strconv.Itoa(i)
		childPath := displayPath + "/" + idxStr
		childSegs := appendSeg(ruleSegs, idxStr)
		switch {
		case i >= len(as):
			*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bs[i]})
		case i >= len(bs):
			*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: as[i]})
		default:
			diffNodes(childPath, childSegs, as[i], bs[i], keyRules, ops)
		}
	}
}

func diffKeyedSlice(displayPath string, ruleSegs []string, a, b []any, keyField string, keyRules []compiledKeyRule, ops *[]DiffOp) {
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
			ks := keyString(kv)
			if _, dup := m[ks]; dup {
				return nil, false
			}
			m[ks] = obj
		}
		return m, true
	}
	am, okA := indexByKey(a)
	bm, okB := indexByKey(b)
	if !okA || !okB {
		diffIndexSlice(displayPath, ruleSegs, a, b, keyRules, ops)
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
		childPath := displayPath + "[" + escapeKeyToken(keyField) + "=" + escapeKeyToken(k) + "]"
		childSegs := appendSeg(ruleSegs, escapePointerToken(k))
		av, inA := am[k]
		bv, inB := bm[k]
		switch {
		case !inA && inB:
			*ops = append(*ops, DiffOp{Op: "add", Path: childPath, Value: bv})
		case inA && !inB:
			*ops = append(*ops, DiffOp{Op: "remove", Path: childPath, From: av})
		default:
			diffNodes(childPath, childSegs, av, bv, keyRules, ops)
		}
	}
}
