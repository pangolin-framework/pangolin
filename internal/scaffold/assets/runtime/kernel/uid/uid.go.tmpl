// Package uid provides an optional, zero-extra-dependency injectable UUID
// contract, RFC 9562 monotonic UUIDv7 / random UUIDv4 generators, and
// deterministic test fakes for panGOlin applications.
//
// Unlike kernel/clock, kernel/uid is strictly opt-in: tools/archguard does NOT
// enforce its usage, existing framework <prefix>_<hex> string identifiers remain
// unchanged, and polymorphic object_id columns continue to use string values.
package uid

import (
	"crypto/rand"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// ErrInvalidUUID is returned when parsing, unmarshaling, or scanning a value
// that is not a valid canonical UUID representation.
var ErrInvalidUUID = errors.New("UID_INVALID")

// UUID is a 16-byte RFC 9562 UUID stored in network (big-endian) byte order.
// Big-endian byte ordering matches canonical lowercase 8-4-4-4-12 text
// lexicographic order across PostgreSQL, MySQL, and SQLite.
type UUID [16]byte

// Nil is the all-zero UUID (00000000-0000-0000-0000-000000000000).
var Nil UUID

var randReader io.Reader = rand.Reader

// Parse parses a canonical 36-character 8-4-4-4-12 UUID string
// (case-insensitive hex). Any other format fails with ErrInvalidUUID.
func Parse(s string) (UUID, error) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return Nil, fmt.Errorf("%w: %q", ErrInvalidUUID, s)
	}
	var u UUID
	var dst [32]byte
	copy(dst[0:8], s[0:8])
	copy(dst[8:12], s[9:13])
	copy(dst[12:16], s[14:18])
	copy(dst[16:20], s[19:23])
	copy(dst[20:32], s[24:36])
	if _, err := hex.Decode(u[:], dst[:]); err != nil {
		return Nil, fmt.Errorf("%w: %q: %v", ErrInvalidUUID, s, err)
	}
	return u, nil
}

// MustParse parses s as a UUID and panics if s is invalid.
func MustParse(s string) UUID {
	u, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// IsZero reports whether u is the Nil UUID.
func (u UUID) IsZero() bool { return u == Nil }

// Version returns the RFC 9562 version nibble (high 4 bits of octet 6).
func (u UUID) Version() uint8 { return u[6] >> 4 }

// Variant returns the RFC 9562 variant nibble derived from octet 8.
func (u UUID) Variant() uint8 {
	switch {
	case (u[8] & 0x80) == 0x00:
		return 0
	case (u[8] & 0xc0) == 0x80:
		return 2
	case (u[8] & 0xe0) == 0xc0:
		return 6
	default:
		return 7
	}
}

// String formats u as canonical lowercase 8-4-4-4-12 hexadecimal text.
func (u UUID) String() string {
	var buf [36]byte
	hex.Encode(buf[0:8], u[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], u[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], u[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], u[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], u[10:16])
	return string(buf[:])
}

// MarshalText implements encoding.TextMarshaler.
func (u UUID) MarshalText() ([]byte, error) {
	return []byte(u.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (u *UUID) UnmarshalText(text []byte) error {
	parsed, err := Parse(string(text))
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

// MarshalJSON implements json.Marshaler.
func (u UUID) MarshalJSON() ([]byte, error) {
	return json.Marshal(u.String())
}

// UnmarshalJSON implements json.Unmarshaler. JSON null decodes to Nil;
// non-string JSON values fail with ErrInvalidUUID.
func (u *UUID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*u = Nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("%w: expected JSON string", ErrInvalidUUID)
	}
	parsed, err := Parse(s)
	if err != nil {
		return err
	}
	*u = parsed
	return nil
}

// Value implements driver.Valuer, returning the canonical 36-character string
// for portability across PostgreSQL (UUID/TEXT), MySQL (VARCHAR/CHAR), and SQLite (TEXT).
func (u UUID) Value() (driver.Value, error) {
	return u.String(), nil
}

// Scan implements sql.Scanner, accepting nil, canonical 36-character string,
// 36-byte text slice, or raw 16-byte binary slice.
func (u *UUID) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*u = Nil
		return nil
	case string:
		parsed, err := Parse(v)
		if err != nil {
			return err
		}
		*u = parsed
		return nil
	case []byte:
		switch len(v) {
		case 16:
			copy(u[:], v)
			return nil
		case 36:
			parsed, err := Parse(string(v))
			if err != nil {
				return err
			}
			*u = parsed
			return nil
		default:
			return fmt.Errorf("%w: invalid byte length %d", ErrInvalidUUID, len(v))
		}
	default:
		return fmt.Errorf("%w: unsupported scan type %T", ErrInvalidUUID, src)
	}
}

// Generator produces UUID values. Implementations must be safe for concurrent use.
type Generator interface {
	NewUUID() (UUID, error)
}

// Func adapts a plain func() (UUID, error) into a Generator. A nil Func falls
// back to NewV7(nil).
type Func func() (UUID, error)

// NewUUID implements Generator.
func (f Func) NewUUID() (UUID, error) {
	if f == nil {
		return NewV7(nil).NewUUID()
	}
	return f()
}

// Effective returns g when non-nil (and not typed-nil), or NewV7(clk) when nil.
func Effective(g Generator, clk clock.Clock) Generator {
	if IsNilGenerator(g) {
		return NewV7(clk)
	}
	return g
}

// IsNilGenerator reports whether g is nil or holds a typed nil value.
func IsNilGenerator(g Generator) bool {
	if g == nil {
		return true
	}
	v := reflect.ValueOf(g)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// MustNew generates a UUID using Effective(g, nil) and panics on error.
func MustNew(g Generator) UUID {
	u, err := Effective(g, nil).NewUUID()
	if err != nil {
		panic(err)
	}
	return u
}

// NewString generates a canonical lowercase UUID string using Effective(g, nil).
func NewString(g Generator) (string, error) {
	u, err := Effective(g, nil).NewUUID()
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

type v7Generator struct {
	clk     clock.Clock
	mu      sync.Mutex
	lastMs  int64
	lastSeq uint16
	started bool
}

// NewV7 returns a thread-safe, strictly monotonic RFC 9562 §5.7 UUID Version 7
// generator backed by clock.Effective(clk) and crypto/rand.
func NewV7(clk clock.Clock) Generator {
	return &v7Generator{clk: clock.Effective(clk)}
}

func (g *v7Generator) NewUUID() (UUID, error) {
	rawMs := g.clk.Now().UnixMilli()
	if rawMs < 0 {
		rawMs = 0
	}
	rawMs &= 0x0000ffffffffffff

	g.mu.Lock()
	defer g.mu.Unlock()

	var u UUID
	var ms int64
	if !g.started || rawMs > g.lastMs {
		var rnd [10]byte
		if _, err := io.ReadFull(randReader, rnd[:]); err != nil {
			return Nil, fmt.Errorf("uid v7 entropy: %w", err)
		}
		ms = rawMs
		// Clear MSB of the 12-bit monotonic sequence (rand_a) so at least
		// 2048 same-millisecond UUIDs fit before millisecond rollover.
		g.lastSeq = ((uint16(rnd[0]) << 8) | uint16(rnd[1])) & 0x07ff
		g.lastMs = ms
		g.started = true
		copy(u[8:16], rnd[2:10])
	} else {
		var rnd [8]byte
		if _, err := io.ReadFull(randReader, rnd[:]); err != nil {
			return Nil, fmt.Errorf("uid v7 entropy: %w", err)
		}
		g.lastSeq++
		if g.lastSeq > 0x0fff {
			g.lastMs++
			g.lastSeq = 0
		}
		ms = g.lastMs
		copy(u[8:16], rnd[:])
	}

	ms &= 0x0000ffffffffffff
	u[0] = byte(ms >> 40)
	u[1] = byte(ms >> 32)
	u[2] = byte(ms >> 24)
	u[3] = byte(ms >> 16)
	u[4] = byte(ms >> 8)
	u[5] = byte(ms)
	u[6] = 0x70 | byte((g.lastSeq>>8)&0x0f)
	u[7] = byte(g.lastSeq & 0xff)
	u[8] = (u[8] & 0x3f) | 0x80
	return u, nil
}

type v4Generator struct{}

// NewV4 returns a thread-safe RFC 9562 UUID Version 4 generator backed by crypto/rand.
func NewV4() Generator { return v4Generator{} }

func (v4Generator) NewUUID() (UUID, error) {
	var u UUID
	if _, err := io.ReadFull(randReader, u[:]); err != nil {
		return Nil, fmt.Errorf("uid v4 entropy: %w", err)
	}
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return u, nil
}
