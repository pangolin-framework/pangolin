package identity

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// PasswordParams configures Argon2id password hashing and minimum length.
type PasswordParams struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
	SaltLen     uint32
	KeyLen      uint32
	MinLength   int
}

// DefaultPasswordParams returns OWASP-aligned Argon2id defaults.
func DefaultPasswordParams() PasswordParams {
	return PasswordParams{
		MemoryKiB:   64 * 1024,
		Iterations:  3,
		Parallelism: 2,
		SaltLen:     16,
		KeyLen:      32,
		MinLength:   8,
	}
}

func (p PasswordParams) normalized() PasswordParams {
	d := DefaultPasswordParams()
	if p.MemoryKiB == 0 {
		p.MemoryKiB = d.MemoryKiB
	}
	if p.Iterations == 0 {
		p.Iterations = d.Iterations
	}
	if p.Parallelism == 0 {
		p.Parallelism = d.Parallelism
	}
	if p.SaltLen == 0 {
		p.SaltLen = d.SaltLen
	}
	if p.KeyLen == 0 {
		p.KeyLen = d.KeyLen
	}
	if p.MinLength <= 0 {
		p.MinLength = d.MinLength
	}
	return p
}

// HashPassword hashes password with Argon2id and encodes it in standard PHC format.
func HashPassword(password string, params PasswordParams) (string, error) {
	p := params.normalized()
	if len(password) < p.MinLength || len(password) > 1024 {
		return "", fmt.Errorf("%w: password length must be between %d and 1024 bytes", ErrInvalid, p.MinLength)
	}
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, p.KeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		p.MemoryKiB,
		p.Iterations,
		p.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

const (
	maxPasswordBytes     = 1024
	maxArgon2MemoryKiB   = 4 * 1024 * 1024 // 4 GiB hard safety cap against malicious PHC strings
	maxArgon2Iterations  = 100
	maxArgon2Parallelism = 255
	maxArgon2DecodedLen  = 1024
)

// VerifyPassword compares password against a PHC-encoded Argon2id hash in constant time.
func VerifyPassword(password, encoded string) (bool, error) {
	if len(password) > maxPasswordBytes {
		return false, fmt.Errorf("%w: password length exceeds %d bytes", ErrInvalid, maxPasswordBytes)
	}
	if password == "" || encoded == "" {
		return false, nil
	}
	salt, expected, p, err := decodePasswordHash(encoded)
	if err != nil {
		return false, err
	}
	actual := argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

// ValidatePasswordHash validates imported Argon2id PHC strings without
// deriving a key. Require at least 8 salt bytes, 16 digest bytes and the
// minimum memory for the encoded lane count.
func ValidatePasswordHash(encoded string) error {
	salt, digest, p, err := decodePasswordHash(encoded)
	if err != nil || len(salt) < 8 || len(digest) < 16 || p.MemoryKiB < 8*uint32(p.Parallelism) || strings.ContainsAny(encoded, "\r\n") {
		return ErrInvalid
	}
	return nil
}

func decodePasswordHash(encoded string) ([]byte, []byte, PasswordParams, error) {
	if len(encoded) > 4096 {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	if !strings.HasPrefix(parts[2], "v=") {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	version, err := strconv.Atoi(parts[2][2:])
	if err != nil || version != argon2.Version {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	var mem, timeCost uint32
	var threads uint8
	var seenM, seenT, seenP bool
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return nil, nil, PasswordParams{}, ErrInvalid
		}
		v, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return nil, nil, PasswordParams{}, ErrInvalid
		}
		switch pair[0] {
		case "m":
			if seenM || v == 0 || v > maxArgon2MemoryKiB {
				return nil, nil, PasswordParams{}, ErrInvalid
			}
			mem = uint32(v)
			seenM = true
		case "t":
			if seenT || v == 0 || v > maxArgon2Iterations {
				return nil, nil, PasswordParams{}, ErrInvalid
			}
			timeCost = uint32(v)
			seenT = true
		case "p":
			if seenP || v == 0 || v > maxArgon2Parallelism {
				return nil, nil, PasswordParams{}, ErrInvalid
			}
			threads = uint8(v)
			seenP = true
		default:
			return nil, nil, PasswordParams{}, ErrInvalid
		}
	}
	if !seenM || !seenT || !seenP || mem == 0 || timeCost == 0 || threads == 0 {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 || len(salt) > maxArgon2DecodedLen {
		return nil, nil, PasswordParams{}, ErrInvalid
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) == 0 || len(expected) > maxArgon2DecodedLen {
		return nil, nil, PasswordParams{}, ErrInvalid
	}

	return salt, expected, PasswordParams{MemoryKiB: mem, Iterations: timeCost, Parallelism: threads}, nil
}
