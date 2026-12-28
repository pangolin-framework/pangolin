package decisions

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

const redactedMask = "***"

var defaultSensitiveKeys = map[string]struct{}{
	"password":      {},
	"passwd":        {},
	"pwd":           {},
	"secret":        {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"id_token":      {},
	"api_key":       {},
	"apikey":        {},
	"authorization": {},
	"cookie":        {},
	"credential":    {},
	"credentials":   {},
	"private_key":   {},
	"privatekey":    {},
	"ssn":           {},
	"tax_id":        {},
	"credit_card":   {},
	"card_number":   {},
	"cvv":           {},
	"pin":           {},
}

func buildSensitiveSet(extra []string) map[string]struct{} {
	if len(extra) == 0 {
		return defaultSensitiveKeys
	}
	out := make(map[string]struct{}, len(defaultSensitiveKeys)+len(extra))
	for k := range defaultSensitiveKeys {
		out[k] = struct{}{}
	}
	for _, k := range extra {
		norm := normalizeKey(k)
		if norm != "" {
			out[norm] = struct{}{}
		}
	}
	return out
}

func normalizeKey(k string) string {
	return strings.ToLower(strings.TrimSpace(k))
}

func isSensitiveKey(k string, set map[string]struct{}) bool {
	norm := normalizeKey(k)
	if _, ok := set[norm]; ok {
		return true
	}
	compact := strings.ReplaceAll(strings.ReplaceAll(norm, "-", ""), "_", "")
	if _, ok := set[compact]; ok {
		return true
	}
	return false
}

func digestBytes(data []byte) BinaryDigest {
	sum := sha256.Sum256(data)
	return BinaryDigest{
		SHA256: hex.EncodeToString(sum[:]),
		Length: len(data),
	}
}

// RedactValue recursively masks sensitive struct/map fields as "***" and
// replaces []byte and BinaryAttachment payloads with {sha256, length} digests.
func RedactValue(v any, extraSensitive []string) (any, error) {
	sens := buildSensitiveSet(extraSensitive)
	return redactReflect(reflect.ValueOf(v), sens), nil
}

// Recover the declared type before logging provider JSON. If decoding fails,
// persist only a digest so malformed values cannot bypass tag-based redaction.
func redactDeclared(raw json.RawMessage, t reflect.Type, fields []string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	if t == nil {
		b, _ := RedactJSON(raw, fields)
		return b
	}
	v := reflect.New(t)
	if json.Unmarshal(raw, v.Interface()) == nil {
		cleaned, err := RedactValue(v.Elem().Interface(), fields)
		if err == nil {
			if b, err := json.Marshal(cleaned); err == nil {
				return b
			}
		}
	}
	b, _ := json.Marshal(digestBytes(raw))
	return b
}

// RedactJSON masks sensitive keys inside raw
// JSON bytes. If raw is empty it returns nil. If raw is malformed JSON it
// returns a redaction digest object so raw secrets are never persisted.
func RedactJSON(raw []byte, extraSensitive []string) ([]byte, error) {
	return redactJSONWithSet(raw, buildSensitiveSet(extraSensitive))
}

func redactJSONWithSet(raw []byte, sens map[string]struct{}) ([]byte, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return json.Marshal(digestBytes(raw))
	}
	clean := redactAnyJSON(parsed, sens)
	return json.Marshal(clean)
}

func redactAnyJSON(v any, sens map[string]struct{}) any {
	switch tv := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if isSensitiveKey(k, sens) {
				out[k] = redactedMask
				continue
			}
			out[k] = redactAnyJSON(val, sens)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = redactAnyJSON(item, sens)
		}
		return out
	default:
		return v
	}
}

func redactReflect(rv reflect.Value, sens map[string]struct{}) any {
	if !rv.IsValid() {
		return nil
	}
	for rv.Kind() == reflect.Ptr || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Type() == timeType {
		if t, ok := rv.Interface().(time.Time); ok {
			return t.UTC().Format(time.RFC3339Nano)
		}
	}
	if rv.Type() == attachType {
		if att, ok := rv.Interface().(BinaryAttachment); ok {
			return digestBytes(att.Data)
		}
	}
	if rv.Type() == bytesType {
		return digestBytes(rv.Bytes())
	}
	if rv.Type() == rawJSONType {
		redacted, err := redactJSONWithSet(rv.Bytes(), sens)
		if err != nil {
			return digestBytes(rv.Bytes())
		}
		var out any
		if json.Unmarshal(redacted, &out) == nil {
			return out
		}
		return digestBytes(rv.Bytes())
	}
	switch rv.Kind() {
	case reflect.Struct:
		out := make(map[string]any, rv.NumField())
		rt := rv.Type()
		for i := range rv.NumField() {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			jsonTag := sf.Tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			name, _, _ := strings.Cut(jsonTag, ",")
			inline := sf.Anonymous && name == ""
			if name == "" {
				name = sf.Name
			}
			if hasTagToken(sf.Tag.Get("decision"), "sensitive") || hasTagToken(sf.Tag.Get("pii"), "sensitive") || isSensitiveKey(name, sens) || isSensitiveKey(sf.Name, sens) {
				out[name] = redactedMask
				continue
			}
			if hasTagToken(sf.Tag.Get("decision"), "binary") {
				out[name] = redactBinaryField(rv.Field(i))
				continue
			}
			if inline {
				nested := redactReflect(rv.Field(i), sens)
				if nm, ok := nested.(map[string]any); ok {
					for k, v := range nm {
						out[k] = v
					}
					continue
				}
			}
			out[name] = redactReflect(rv.Field(i), sens)
		}
		return out
	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := stringifyMapKey(iter.Key())
			if isSensitiveKey(k, sens) {
				out[k] = redactedMask
				continue
			}
			out[k] = redactReflect(iter.Value(), sens)
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			b := make([]byte, rv.Len())
			for i := range rv.Len() {
				b[i] = byte(rv.Index(i).Uint())
			}
			return digestBytes(b)
		}
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = redactReflect(rv.Index(i), sens)
		}
		return out
	default:
		if rv.CanInterface() {
			return rv.Interface()
		}
		return nil
	}
}

func redactBinaryField(fv reflect.Value) BinaryDigest {
	for fv.Kind() == reflect.Ptr || fv.Kind() == reflect.Interface {
		if fv.IsNil() {
			return digestBytes(nil)
		}
		fv = fv.Elem()
	}
	if fv.Type() == attachType {
		return digestBytes(fv.Interface().(BinaryAttachment).Data)
	}
	if fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() == reflect.Uint8 {
		return digestBytes(fv.Bytes())
	}
	if fv.Kind() == reflect.String {
		if decoded, err := base64.StdEncoding.DecodeString(fv.String()); err == nil {
			return digestBytes(decoded)
		}
		return digestBytes([]byte(fv.String()))
	}
	if fv.Kind() == reflect.Struct && fv.CanInterface() {
		if data, err := json.Marshal(fv.Interface()); err == nil {
			return digestBytes(data)
		}
	}
	return digestBytes(nil)
}

func hasTagToken(tag, want string) bool {
	for _, part := range strings.Split(tag, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}
	return false
}

func stringifyMapKey(k reflect.Value) string {
	if k.Kind() == reflect.String {
		return k.String()
	}
	if b, err := json.Marshal(k.Interface()); err == nil {
		return strings.Trim(string(b), `"`)
	}
	return ""
}
