package webauthn

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"unicode/utf8"
)

const (
	cborMaxDepth = 16
	cborMaxItems = 256
)

// CBORMapEntry stores one decoded CBOR map key/value pair without losing
// integer/bytes key types or ordering.
type CBORMapEntry struct {
	Key   any
	Value any
}

// CBORMap represents a decoded RFC 8949 map with duplicate-key rejection.
type CBORMap []CBORMapEntry

// GetInt returns the value associated with integer key k (matching int64 or uint64).
func (m CBORMap) GetInt(k int64) (any, bool) {
	for _, e := range m {
		switch ek := e.Key.(type) {
		case int64:
			if ek == k {
				return e.Value, true
			}
		case uint64:
			if k >= 0 && ek == uint64(k) {
				return e.Value, true
			}
		}
	}
	return nil, false
}

// GetString returns the value associated with text string key k.
func (m CBORMap) GetString(k string) (any, bool) {
	for _, e := range m {
		if ek, ok := e.Key.(string); ok && ek == k {
			return e.Value, true
		}
	}
	return nil, false
}

// DecodeCBORExact decodes one RFC 8949 CBOR data item and rejects trailing bytes.
func DecodeCBORExact(raw []byte) (any, error) {
	val, n, err := DecodeCBORPrefix(raw)
	if err != nil {
		return nil, err
	}
	if n != len(raw) {
		return nil, fmt.Errorf("%w: trailing CBOR bytes (%d)", ErrInvalid, len(raw)-n)
	}
	return val, nil
}

// DecodeCBORPrefix decodes one RFC 8949 CBOR data item from the prefix of raw
// and returns (value, bytesConsumed, error). Indefinite-length encodings, depth
// > 16, container item count > 256, invalid UTF-8, and duplicate map keys are
// strictly rejected.
func DecodeCBORPrefix(raw []byte) (any, int, error) {
	d := cborDecoder{buf: raw}
	val, err := d.decode(0)
	if err != nil {
		return nil, 0, err
	}
	return val, d.pos, nil
}

type cborDecoder struct {
	buf []byte
	pos int
}

func (d *cborDecoder) readByte() (byte, error) {
	if d.pos >= len(d.buf) {
		return 0, fmt.Errorf("%w: truncated CBOR", ErrInvalid)
	}
	b := d.buf[d.pos]
	d.pos++
	return b, nil
}

func (d *cborDecoder) readBytes(n uint64) ([]byte, error) {
	if n > uint64(len(d.buf)-d.pos) {
		return nil, fmt.Errorf("%w: truncated CBOR payload", ErrInvalid)
	}
	out := make([]byte, n)
	copy(out, d.buf[d.pos:d.pos+int(n)])
	d.pos += int(n)
	return out, nil
}

func (d *cborDecoder) readArg(ai byte) (uint64, error) {
	switch {
	case ai < 24:
		return uint64(ai), nil
	case ai == 24:
		b, err := d.readByte()
		return uint64(b), err
	case ai == 25:
		bs, err := d.readBytes(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(bs)), nil
	case ai == 26:
		bs, err := d.readBytes(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(bs)), nil
	case ai == 27:
		bs, err := d.readBytes(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(bs), nil
	default:
		return 0, fmt.Errorf("%w: indefinite or reserved CBOR additional info %d", ErrInvalid, ai)
	}
}

func (d *cborDecoder) decode(depth int) (any, error) {
	if depth > cborMaxDepth {
		return nil, fmt.Errorf("%w: CBOR nesting depth exceeded", ErrInvalid)
	}
	ib, err := d.readByte()
	if err != nil {
		return nil, err
	}
	major := ib >> 5
	ai := ib & 0x1f
	switch major {
	case 0: // unsigned integer
		return d.readArg(ai)
	case 1: // negative integer (-1 - arg)
		arg, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if arg > math.MaxInt64 {
			return nil, fmt.Errorf("%w: CBOR negative integer overflow", ErrInvalid)
		}
		return -1 - int64(arg), nil
	case 2: // byte string
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		return d.readBytes(n)
	case 3: // text string (strict UTF-8)
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		bs, err := d.readBytes(n)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(bs) {
			return nil, fmt.Errorf("%w: invalid UTF-8 in CBOR text", ErrInvalid)
		}
		return string(bs), nil
	case 4: // array
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, fmt.Errorf("%w: CBOR array too large (%d)", ErrInvalid, n)
		}
		arr := make([]any, n)
		for i := range int(n) {
			v, err := d.decode(depth + 1)
			if err != nil {
				return nil, err
			}
			arr[i] = v
		}
		return arr, nil
	case 5: // map
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, fmt.Errorf("%w: CBOR map too large (%d)", ErrInvalid, n)
		}
		entries := make(CBORMap, 0, n)
		seenRaw := make(map[string]struct{}, n)
		for range int(n) {
			kStart := d.pos
			k, err := d.decode(depth + 1)
			if err != nil {
				return nil, err
			}
			kRaw := string(d.buf[kStart:d.pos])
			if _, dup := seenRaw[kRaw]; dup {
				return nil, fmt.Errorf("%w: duplicate CBOR map key", ErrInvalid)
			}
			// Also catch semantically equal keys encoded with different widths (e.g. 1 vs 0x18 0x01).
			for _, prev := range entries {
				if cborKeysEqual(prev.Key, k) {
					return nil, fmt.Errorf("%w: duplicate CBOR map key", ErrInvalid)
				}
			}
			seenRaw[kRaw] = struct{}{}
			v, err := d.decode(depth + 1)
			if err != nil {
				return nil, err
			}
			entries = append(entries, CBORMapEntry{Key: k, Value: v})
		}
		return entries, nil
	case 7: // simple values
		switch ai {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22:
			return nil, nil
		default:
			return nil, fmt.Errorf("%w: unsupported CBOR simple value %d", ErrInvalid, ai)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported CBOR major type %d", ErrInvalid, major)
	}
}

func cborKeysEqual(a, b any) bool {
	switch av := a.(type) {
	case uint64:
		switch bv := b.(type) {
		case uint64:
			return av == bv
		case int64:
			return bv >= 0 && av == uint64(bv)
		}
	case int64:
		switch bv := b.(type) {
		case int64:
			return av == bv
		case uint64:
			return av >= 0 && uint64(av) == bv
		}
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case []byte:
		bv, ok := b.([]byte)
		return ok && bytes.Equal(av, bv)
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	}
	return false
}

// EncodeCBOR encodes a subset of Go values (uint64, int, int64, []byte, string,
// []any, CBORMap, bool, nil) into canonical definite-length RFC 8949 CBOR.
func EncodeCBOR(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeCBORValue(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCBORHeader(buf *bytes.Buffer, major byte, arg uint64) {
	prefix := major << 5
	switch {
	case arg < 24:
		buf.WriteByte(prefix | byte(arg))
	case arg <= math.MaxUint8:
		buf.WriteByte(prefix | 24)
		buf.WriteByte(byte(arg))
	case arg <= math.MaxUint16:
		buf.WriteByte(prefix | 25)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(arg))
		buf.Write(b[:])
	case arg <= math.MaxUint32:
		buf.WriteByte(prefix | 26)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(arg))
		buf.Write(b[:])
	default:
		buf.WriteByte(prefix | 27)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], arg)
		buf.Write(b[:])
	}
}

func encodeCBORValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteByte(0xf6)
	case bool:
		if x {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
	case uint64:
		writeCBORHeader(buf, 0, x)
	case int:
		if x >= 0 {
			writeCBORHeader(buf, 0, uint64(x))
		} else {
			writeCBORHeader(buf, 1, uint64(-1-int64(x)))
		}
	case int64:
		if x >= 0 {
			writeCBORHeader(buf, 0, uint64(x))
		} else {
			writeCBORHeader(buf, 1, uint64(-1-x))
		}
	case []byte:
		writeCBORHeader(buf, 2, uint64(len(x)))
		buf.Write(x)
	case string:
		if !utf8.ValidString(x) {
			return fmt.Errorf("%w: invalid UTF-8 string", ErrInvalid)
		}
		writeCBORHeader(buf, 3, uint64(len(x)))
		buf.WriteString(x)
	case []any:
		writeCBORHeader(buf, 4, uint64(len(x)))
		for _, el := range x {
			if err := encodeCBORValue(buf, el); err != nil {
				return err
			}
		}
	case CBORMap:
		writeCBORHeader(buf, 5, uint64(len(x)))
		for _, e := range x {
			if err := encodeCBORValue(buf, e.Key); err != nil {
				return err
			}
			if err := encodeCBORValue(buf, e.Value); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%w: unsupported CBOR encode type %T", ErrInvalid, v)
	}
	return nil
}
