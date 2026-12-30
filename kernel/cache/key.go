package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrInvalid indicates an invalid cache key, option, TTL, store, or codec.
var ErrInvalid = errors.New("CACHE_INVALID")

const hostPartition = "host"

// Key is a comparable, structured cache key immune to delimiter injection.
// Host-global entries created via HostKey carry an unexported host marker
// (with Partition == "host") and are encoded with a disjoint ":h:" marker so
// tenant partitions (":t:") — including the single-tenant default "host" —
// can never collide with them.
type Key struct {
	Namespace string
	Partition string
	Kind      string
	ID        string
	host      bool
}

func validateSegment(s string) error {
	if s == "" || strings.TrimSpace(s) != s {
		return ErrInvalid
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f || b == '*' {
			return ErrInvalid
		}
	}
	return nil
}

// escapeSegment applies url.PathEscape (which escapes %, /, spaces, etc.) and
// additionally escapes ':' (which url.PathEscape leaves unescaped), producing
// an injective encoding free of ':', '/', and '*'.
func escapeSegment(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), ":", "%3A")
}

func buildKey(namespace, partition, kind string, parts []string, isHost bool) (Key, error) {
	if err := validateSegment(namespace); err != nil {
		return Key{}, fmt.Errorf("%w: namespace", err)
	}
	if err := validateSegment(kind); err != nil {
		return Key{}, fmt.Errorf("%w: kind", err)
	}
	if !isHost {
		if err := validateSegment(partition); err != nil {
			return Key{}, fmt.Errorf("%w: partition", err)
		}
	}
	if len(parts) == 0 {
		return Key{}, fmt.Errorf("%w: at least one id part required", ErrInvalid)
	}
	escaped := make([]string, len(parts))
	for i, p := range parts {
		if err := validateSegment(p); err != nil {
			return Key{}, fmt.Errorf("%w: id part %d", err, i)
		}
		escaped[i] = escapeSegment(p)
	}
	return Key{
		Namespace: namespace,
		Partition: partition,
		Kind:      kind,
		ID:        strings.Join(escaped, "/"),
		host:      isHost,
	}, nil
}

// NewKey creates a tenant-partitioned structured cache key encoded under ":t:".
// Tenant partitions — including tenancy.DefaultHostTenantID ("host") — stay
// disjoint from host-global keys created via HostKey (encoded under ":h:").
func NewKey(namespace, partition, kind string, parts ...string) (Key, error) {
	return buildKey(namespace, partition, kind, parts, false)
}

// HostKey creates an explicit host-global structured cache key disjoint from
// all tenant-partitioned keys.
func HostKey(namespace, kind string, parts ...string) (Key, error) {
	return buildKey(namespace, hostPartition, kind, parts, true)
}

// Encode serializes k into a backend-safe, collision-free string key using
// optional prefix and disjoint ":h:" (host) vs ":t:" (tenant) markers.
func Encode(prefix string, k Key) (string, error) {
	if prefix != "" {
		if err := validateSegment(prefix); err != nil {
			return "", fmt.Errorf("%w: prefix", err)
		}
	}
	if err := validateSegment(k.Namespace); err != nil {
		return "", fmt.Errorf("%w: namespace", err)
	}
	if err := validateSegment(k.Partition); err != nil {
		return "", fmt.Errorf("%w: partition", err)
	}
	if err := validateSegment(k.Kind); err != nil {
		return "", fmt.Errorf("%w: kind", err)
	}
	if err := validateSegment(k.ID); err != nil || strings.ContainsRune(k.ID, ':') {
		return "", fmt.Errorf("%w: id", ErrInvalid)
	}
	var body string
	if k.host {
		if k.Partition != hostPartition {
			return "", ErrInvalid
		}
		body = escapeSegment(k.Namespace) + ":h:" + escapeSegment(k.Kind) + ":" + k.ID
	} else {
		body = escapeSegment(k.Namespace) + ":t:" + escapeSegment(k.Partition) + ":" + escapeSegment(k.Kind) + ":" + k.ID
	}
	if prefix != "" {
		return escapeSegment(prefix) + ":" + body, nil
	}
	return body, nil
}

// MarshalJSON preserves the distinction between host-global and tenant keys.
// The zero Key marshals as JSON null for optional struct fields.
func (k Key) MarshalJSON() ([]byte, error) {
	if k == (Key{}) {
		return []byte("null"), nil
	}
	if _, err := Encode("", k); err != nil {
		return nil, err
	}
	type fields Key
	return json.Marshal(struct {
		fields
		Host bool
	}{fields(k), k.host})
}

// UnmarshalJSON rejects ambiguous legacy "host" partitions.
// A top-level JSON null is a no-op, leaving the receiver unchanged.
func (k *Key) UnmarshalJSON(data []byte) error {
	if k == nil {
		return ErrInvalid
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type fields Key
	var wire struct {
		fields
		Host *bool
	}
	// Duplicate fields (including case variants) can change a key's scope
	// depending on which value the decoder keeps.
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ErrInvalid
	}
	seen := make(map[string]bool, 5)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := tok.(string)
		if !ok {
			return ErrInvalid
		}
		name = strings.ToLower(name)
		if seen[name] {
			return ErrInvalid
		}
		seen[name] = true
		var dest any
		switch name {
		case "namespace":
			dest = &wire.Namespace
		case "partition":
			dest = &wire.Partition
		case "kind":
			dest = &wire.Kind
		case "id":
			dest = &wire.ID
		case "host":
			dest = &wire.Host
		default:
			dest = new(json.RawMessage)
		}
		if err := dec.Decode(dest); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if seen["host"] && wire.Host == nil {
		return ErrInvalid
	}
	next := Key(wire.fields)
	if wire.Host == nil && next.Partition == hostPartition {
		return ErrInvalid
	}
	next.host = wire.Host != nil && *wire.Host
	if _, err := Encode("", next); err != nil {
		return err
	}
	*k = next
	return nil
}
