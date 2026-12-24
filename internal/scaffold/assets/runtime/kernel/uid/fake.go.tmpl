package uid

import (
	"encoding/binary"
	"sync"
)

// Fake is a thread-safe deterministic Generator for unit and integration tests.
type Fake struct {
	mu        sync.Mutex
	seed      []UUID
	prefix    uint64
	hasPrefix bool
	index     int
	seq       uint64
	err       error
	generated []UUID
}

// NewFake creates a Fake that returns seed values in order and then emits
// deterministic sequential UUIDv7-shaped values starting at counter 1:
// 00000000-0000-7000-8000-<12-hex-counter>.
func NewFake(seed ...UUID) *Fake {
	cp := make([]UUID, len(seed))
	copy(cp, seed)
	return &Fake{seed: cp}
}

// NewSequentialFake creates a Fake embedding the lower 48 bits of prefix in
// the timestamp field, version 7 + zero rand_a, RFC 9562 variant, and a
// 1-based monotonic counter in the trailing bytes.
func NewSequentialFake(prefix uint64) *Fake {
	return &Fake{
		prefix:    prefix & 0x0000ffffffffffff,
		hasPrefix: true,
	}
}

// NewUUID implements Generator.
func (f *Fake) NewUUID() (UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return Nil, f.err
	}
	var u UUID
	if f.index < len(f.seed) {
		u = f.seed[f.index]
		f.index++
	} else {
		f.seq++
		if f.hasPrefix {
			u[0] = byte(f.prefix >> 40)
			u[1] = byte(f.prefix >> 32)
			u[2] = byte(f.prefix >> 24)
			u[3] = byte(f.prefix >> 16)
			u[4] = byte(f.prefix >> 8)
			u[5] = byte(f.prefix)
		}
		u[6] = 0x70
		u[7] = 0x00
		binary.BigEndian.PutUint64(u[8:16], f.seq)
		u[8] = (u[8] & 0x3f) | 0x80
	}
	f.generated = append(f.generated, u)
	return u, nil
}

// SetError configures an error returned by subsequent NewUUID calls. Pass nil
// to resume deterministic generation.
func (f *Fake) SetError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// Reset rewinds the seed cursor, counter, error, and recorded output slice.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.index = 0
	f.seq = 0
	f.err = nil
	f.generated = nil
}

// Count returns the number of UUIDs emitted since creation or the last Reset.
func (f *Fake) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.generated)
}

// Generated returns a copy of all UUIDs emitted since creation or the last Reset.
func (f *Fake) Generated() []UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]UUID, len(f.generated))
	copy(out, f.generated)
	return out
}
