package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/domain"
)

const (
	// ExtensionEntityType is the entity type key used when validating audit
	// Record.Extra against a domain.ExtensionManager.
	ExtensionEntityType = "audit.record"

	defaultMaxExtraBytes = 64 * 1024
	defaultMaxExtraDepth = 8
	maxAttrKeyLength     = 128
	maxAttrValueLength   = 255
)

// SortOrder controls keyset cursor and query ordering on audit records.
type SortOrder string

const (
	OrderDesc SortOrder = "desc"
	OrderAsc  SortOrder = "asc"
)

var (
	// ErrSensitiveExtraKey indicates Record.Extra contained a prohibited sensitive
	// key or credential-shaped value while running in fail-closed guard mode.
	ErrSensitiveExtraKey = errors.New("AUDIT_SENSITIVE_EXTRA_KEY")
	// ErrExtraTooLarge indicates serialized Record.Extra exceeded MaxExtraBytes or MaxExtraDepth.
	ErrExtraTooLarge = errors.New("AUDIT_EXTRA_TOO_LARGE")
)

// Enricher mutates or populates Record fields (typically r.Extra) from ctx
// before validation, hashing, and persistence.
type Enricher func(ctx context.Context, r *Record) error

// ExtraRedactor optionally redacts or drops sensitive entries from Record.Extra.
// Return (replacement, true) to retain a redacted value or (nil, false) to drop
// the entry. When nil, sensitive keys fail closed with ErrSensitiveExtraKey.
type ExtraRedactor func(key string, val any) (any, bool)

// WriteExecutor is the minimal transactional SQL execution interface passed to
// WriteHook so sidecar writes participate atomically in the audit transaction.
type WriteExecutor interface {
	Exec(ctx context.Context, query string, args ...any) (int64, error)
}

// WriteHook executes custom same-transaction sidecar persistence after an audit
// record and its indexed attributes are written. Returning an error rolls back
// the entire audit transaction.
type WriteHook func(ctx context.Context, exec WriteExecutor, rec StoredRecord) error

// EntryHasher computes the deterministic hash-chain digest for one StoredRecord.
type EntryHasher func(seq int64, prevHash string, rec StoredRecord) string

var defaultSensitiveKeyTokens = map[string]struct{}{
	"password":         {},
	"passwd":           {},
	"pwd":              {},
	"secret":           {},
	"token":            {},
	"authorization":    {},
	"cookie":           {},
	"bearer":           {},
	"passphrase":       {},
	"privatekey":       {},
	"apikey":           {},
	"clientsecret":     {},
	"signingkey":       {},
	"sessionkey":       {},
	"credentialsecret": {},
}

func normalizeKeyTokens(key string) (collapsed string, tokens []string) {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return "", nil
	}
	var b strings.Builder
	b.Grow(len(lower))
	start := -1
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlnum {
			b.WriteByte(c)
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			tokens = append(tokens, lower[start:i])
			start = -1
		}
	}
	if start >= 0 {
		tokens = append(tokens, lower[start:])
	}
	return b.String(), tokens
}

func isSensitiveKey(key string, extraBlocked map[string]struct{}) bool {
	collapsed, tokens := normalizeKeyTokens(key)
	if collapsed == "" {
		return false
	}
	if _, ok := defaultSensitiveKeyTokens[collapsed]; ok {
		return true
	}
	if _, ok := extraBlocked[collapsed]; ok {
		return true
	}
	for _, tok := range tokens {
		if _, ok := defaultSensitiveKeyTokens[tok]; ok {
			return true
		}
		if _, ok := extraBlocked[tok]; ok {
			return true
		}
	}
	return false
}

func isSensitiveStringValue(s string) bool {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "bearer ") {
		return true
	}
	return false
}

type extraGuardConfig struct {
	maxBytes      int
	maxDepth      int
	extraBlocked  map[string]struct{}
	redactor      ExtraRedactor
	extensionMgr  *domain.ExtensionManager
}

func (c extraGuardConfig) effectiveMaxBytes() int {
	if c.maxBytes > 0 {
		return c.maxBytes
	}
	return defaultMaxExtraBytes
}

func (c extraGuardConfig) effectiveMaxDepth() int {
	if c.maxDepth > 0 {
		return c.maxDepth
	}
	return defaultMaxExtraDepth
}

func sanitizeExtraValue(key string, val any, depth int, cfg extraGuardConfig) (any, bool, error) {
	if depth > cfg.effectiveMaxDepth() {
		return nil, false, fmt.Errorf("%w: nesting depth exceeds %d", ErrExtraTooLarge, cfg.effectiveMaxDepth())
	}
	if key != "" && isSensitiveKey(key, cfg.extraBlocked) {
		if cfg.redactor == nil {
			return nil, false, fmt.Errorf("%w: %q", ErrSensitiveExtraKey, key)
		}
		redacted, keep := cfg.redactor(key, val)
		if !keep || redacted == nil {
			return nil, false, nil
		}
		if s, ok := redacted.(string); ok && isSensitiveStringValue(s) {
			return nil, false, fmt.Errorf("%w: %q", ErrSensitiveExtraKey, key)
		}
		return redacted, true, nil
	}
	switch tv := val.(type) {
	case string:
		if isSensitiveStringValue(tv) {
			if cfg.redactor == nil {
				return nil, false, fmt.Errorf("%w: bearer value in %q", ErrSensitiveExtraKey, key)
			}
			redacted, keep := cfg.redactor(key, tv)
			if !keep || redacted == nil {
				return nil, false, nil
			}
			return redacted, true, nil
		}
		return tv, true, nil
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, v := range tv {
			tk := strings.TrimSpace(k)
			if tk == "" || v == nil {
				continue
			}
			clean, keep, err := sanitizeExtraValue(tk, v, depth+1, cfg)
			if err != nil {
				return nil, false, err
			}
			if keep && clean != nil {
				out[tk] = clean
			}
		}
		return out, true, nil
	case []any:
		out := make([]any, 0, len(tv))
		for _, item := range tv {
			clean, keep, err := sanitizeExtraValue("", item, depth+1, cfg)
			if err != nil {
				return nil, false, err
			}
			if keep {
				out = append(out, clean)
			}
		}
		return out, true, nil
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return nil, false, fmt.Errorf("%w: non-finite float in %q", ErrInvalid, key)
		}
		return tv, true, nil
	case float32:
		if math.IsNaN(float64(tv)) || math.IsInf(float64(tv), 0) {
			return nil, false, fmt.Errorf("%w: non-finite float in %q", ErrInvalid, key)
		}
		return tv, true, nil
	default:
		return val, true, nil
	}
}

func prepareExtraProperties(extra domain.ExtraProperties, cfg extraGuardConfig) (domain.ExtraProperties, string, error) {
	ep := extra.Clone()
	if cfg.extensionMgr != nil {
		cfg.extensionMgr.ApplyDefaults(ExtensionEntityType, &ep)
		if err := cfg.extensionMgr.ValidateExtraProperties(ExtensionEntityType, ep); err != nil {
			return domain.ExtraProperties{}, "", fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	if len(ep.Keys()) == 0 {
		return domain.ExtraProperties{}, "{}", nil
	}
	rawMap := ep.Map()
	cleaned := make(map[string]any, len(rawMap))
	for k, v := range rawMap {
		cleanVal, keep, err := sanitizeExtraValue(k, v, 1, cfg)
		if err != nil {
			return domain.ExtraProperties{}, "", err
		}
		if keep && cleanVal != nil {
			cleaned[k] = cleanVal
		}
	}
	if len(cleaned) == 0 {
		return domain.ExtraProperties{}, "{}", nil
	}
	out := domain.NewExtraProperties(cleaned)
	encoded, err := out.MarshalJSON()
	if err != nil {
		return domain.ExtraProperties{}, "", fmt.Errorf("%w: marshal extra_properties: %v", ErrInvalid, err)
	}
	if len(encoded) > cfg.effectiveMaxBytes() {
		return domain.ExtraProperties{}, "", fmt.Errorf("%w: %d bytes exceeds limit %d", ErrExtraTooLarge, len(encoded), cfg.effectiveMaxBytes())
	}
	// Round-trip through UnmarshalJSON so json.Number / map types match DB reads identically.
	var normalized domain.ExtraProperties
	if err := normalized.UnmarshalJSON(encoded); err != nil {
		return domain.ExtraProperties{}, "", fmt.Errorf("%w: normalize extra_properties: %v", ErrInvalid, err)
	}
	canonicalBytes, err := normalized.MarshalJSON()
	if err != nil {
		return domain.ExtraProperties{}, "", fmt.Errorf("%w: canonicalize extra_properties: %v", ErrInvalid, err)
	}
	return normalized, string(canonicalBytes), nil
}

func canonicalExtraJSON(extra domain.ExtraProperties) string {
	if len(extra.Keys()) == 0 {
		return ""
	}
	b, err := extra.MarshalJSON()
	if err != nil || string(b) == "{}" {
		return ""
	}
	return string(b)
}

func formatScalarAttr(val any) (string, bool) {
	switch tv := val.(type) {
	case string:
		s := strings.TrimSpace(tv)
		if s == "" || len(s) > maxAttrValueLength {
			return "", false
		}
		return s, true
	case bool:
		return strconv.FormatBool(tv), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	case uint64:
		return strconv.FormatUint(tv, 10), true
	case json.Number:
		s := strings.TrimSpace(tv.String())
		if s == "" || len(s) > maxAttrValueLength {
			return "", false
		}
		return s, true
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return "", false
		}
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	default:
		return "", false
	}
}

func extractIndexedAttributes(extra domain.ExtraProperties, indexedKeys []string) []struct{ Key, Value string } {
	if len(indexedKeys) == 0 || len(extra.Keys()) == 0 {
		return nil
	}
	var out []struct{ Key, Value string }
	for _, k := range indexedKeys {
		v, ok := extra.Get(k)
		if !ok {
			continue
		}
		s, ok := formatScalarAttr(v)
		if !ok {
			continue
		}
		out = append(out, struct{ Key, Value string }{Key: k, Value: s})
	}
	return out
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		ts := strings.TrimSpace(s)
		if ts == "" {
			continue
		}
		if _, dup := seen[ts]; dup {
			continue
		}
		seen[ts] = struct{}{}
		out = append(out, ts)
	}
	return out
}

func effectiveActionFilter(single string, multi []string) []string {
	combined := make([]string, 0, len(multi)+1)
	if s := strings.TrimSpace(single); s != "" {
		combined = append(combined, s)
	}
	combined = append(combined, multi...)
	return dedupStrings(combined)
}

func sortedAttributeKeys(attrs map[string]string) []string {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
