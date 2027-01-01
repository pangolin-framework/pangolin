package paging

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

const cursorEnvelopeVersion = 1

type cursorEnvelope[P any] struct {
	Version int    `json:"v"`
	Binding string `json:"b"`
	Payload P      `json:"p"`
}

// BindingDigest returns a deterministic 32-char lowercase hex SHA-256 digest
// over length-prefixed parts so distinct tuples cannot collide across boundaries.
func BindingDigest(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s|", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

type bindingPair struct {
	key   string
	value string
}

// Binding builds a deterministic, order-independent SHA-256 binding digest
// tying a cursor to its tenant/scope, principal, sorts, and filter predicates.
type Binding struct {
	pairs []bindingPair
}

// NewBinding returns an empty Binding builder.
func NewBinding() *Binding {
	return &Binding{}
}

// Add appends a named binding component and returns b for chaining.
func (b *Binding) Add(key, value string) *Binding {
	if b == nil {
		return nil
	}
	b.pairs = append(b.pairs, bindingPair{key: key, value: value})
	return b
}

// Digest sorts all added pairs by (key, value) and returns a length-prefixed
// 32-char lowercase hex SHA-256 digest.
func (b *Binding) Digest() string {
	h := sha256.New()
	if b != nil && len(b.pairs) > 0 {
		sorted := make([]bindingPair, len(b.pairs))
		copy(sorted, b.pairs)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].key != sorted[j].key {
				return sorted[i].key < sorted[j].key
			}
			return sorted[i].value < sorted[j].value
		})
		for _, p := range sorted {
			_, _ = fmt.Fprintf(h, "%d:%s=%d:%s|", len(p.key), p.key, len(p.value), p.value)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// EncodeRawJSONCursor encodes payload directly as Base64RawURL JSON without an
// envelope. It exists to let legacy cursor formats (such as modules/apikey's
// v0.8.2 wire format) reuse strict encoding/decoding without breaking clients.
func EncodeRawJSONCursor[P any](payload P) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("%w: %w: marshal cursor: %v", ErrInvalid, ErrCursorInvalid, err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeRawJSONCursor strictly decodes a Base64RawURL JSON cursor, enforcing a
// pre-decode length bound, DisallowUnknownFields, and no trailing tokens.
func DecodeRawJSONCursor[P any](raw string, maxLen int) (P, error) {
	var zero P
	if maxLen <= 0 {
		maxLen = DefaultMaxCursorLength
	}
	if raw == "" || len(raw) > maxLen {
		return zero, fmt.Errorf("%w: %w: cursor empty or exceeds max length %d", ErrInvalid, ErrCursorInvalid, maxLen)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return zero, fmt.Errorf("%w: %w: malformed base64 cursor", ErrInvalid, ErrCursorInvalid)
	}
	return decodeStrictCursorJSON[P](decoded)
}

// EncodeCursor wraps payload in a versioned, binding-checked cursor envelope
// encoded as Base64RawURL. When len(hmacKey) > 0, it appends a detached
// HMAC-SHA256 tag over the base64 payload segment separated by ".".
func EncodeCursor[P any](payload P, binding string, hmacKey []byte) (string, error) {
	env := cursorEnvelope[P]{
		Version: cursorEnvelopeVersion,
		Binding: binding,
		Payload: payload,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("%w: %w: marshal cursor envelope: %v", ErrInvalid, ErrCursorInvalid, err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	if len(hmacKey) == 0 {
		return encoded, nil
	}
	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// DecodeCursor validates length, optional HMAC-SHA256 signature (verified in
// constant time before JSON decoding), envelope version, and expectedBinding
// (constant-time compare). Mismatched bindings return ErrCursorMismatch
// wrapping ErrInvalid; all other failures return ErrCursorInvalid wrapping ErrInvalid.
func DecodeCursor[P any](raw, expectedBinding string, hmacKey []byte, maxLen int) (P, error) {
	var zero P
	if maxLen <= 0 {
		maxLen = DefaultMaxCursorLength
	}
	if raw == "" || len(raw) > maxLen {
		return zero, fmt.Errorf("%w: %w: cursor empty or exceeds max length %d", ErrInvalid, ErrCursorInvalid, maxLen)
	}
	payloadSeg := raw
	if len(hmacKey) > 0 {
		seg, sigSeg, ok := strings.Cut(raw, ".")
		if !ok || seg == "" || sigSeg == "" || strings.ContainsRune(sigSeg, '.') {
			return zero, fmt.Errorf("%w: %w: signed cursor required", ErrInvalid, ErrCursorInvalid)
		}
		gotSig, err := base64.RawURLEncoding.DecodeString(sigSeg)
		if err != nil || len(gotSig) != sha256.Size {
			return zero, fmt.Errorf("%w: %w: invalid cursor signature encoding", ErrInvalid, ErrCursorInvalid)
		}
		mac := hmac.New(sha256.New, hmacKey)
		_, _ = mac.Write([]byte(seg))
		if !hmac.Equal(gotSig, mac.Sum(nil)) {
			return zero, fmt.Errorf("%w: %w: invalid cursor signature", ErrInvalid, ErrCursorInvalid)
		}
		payloadSeg = seg
	} else if strings.ContainsRune(raw, '.') {
		return zero, fmt.Errorf("%w: %w: unexpected signed cursor", ErrInvalid, ErrCursorInvalid)
	}

	decoded, err := base64.RawURLEncoding.DecodeString(payloadSeg)
	if err != nil {
		return zero, fmt.Errorf("%w: %w: malformed base64 cursor", ErrInvalid, ErrCursorInvalid)
	}
	env, err := decodeStrictCursorJSON[cursorEnvelope[P]](decoded)
	if err != nil {
		return zero, err
	}
	if env.Version != cursorEnvelopeVersion {
		return zero, fmt.Errorf("%w: %w: unsupported cursor version %d", ErrInvalid, ErrCursorInvalid, env.Version)
	}
	if subtle.ConstantTimeCompare([]byte(env.Binding), []byte(expectedBinding)) != 1 {
		return zero, fmt.Errorf("%w: %w: cursor does not match scope or filters", ErrInvalid, ErrCursorMismatch)
	}
	return env.Payload, nil
}

func decodeStrictCursorJSON[T any](raw []byte) (T, error) {
	var out T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return out, fmt.Errorf("%w: %w: malformed cursor JSON", ErrInvalid, ErrCursorInvalid)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return out, fmt.Errorf("%w: %w: trailing cursor token", ErrInvalid, ErrCursorInvalid)
	}
	return out, nil
}
