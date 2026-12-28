package webauthn

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"fmt"
	"math"
	"math/big"
)

// COSEKey holds a validated WebAuthn public key (ES256, EdDSA, or RS256 >= 2048-bit).
type COSEKey struct {
	Algorithm int
	Raw       []byte
	pub       crypto.PublicKey
}

// ParseCOSEPublicKey parses and validates a CBOR-encoded COSE_Key.
func ParseCOSEPublicKey(raw []byte) (COSEKey, error) {
	val, err := DecodeCBORExact(raw)
	if err != nil {
		return COSEKey{}, err
	}
	m, ok := val.(CBORMap)
	if !ok {
		return COSEKey{}, fmt.Errorf("%w: COSE_Key must be a CBOR map", ErrInvalid)
	}
	return parseCOSEMap(m, raw)
}

func parseCOSEMap(m CBORMap, raw []byte) (COSEKey, error) {
	kty, ok := getCOSEInt(m, 1)
	if !ok {
		return COSEKey{}, fmt.Errorf("%w: COSE_Key missing kty", ErrInvalid)
	}
	alg, hasAlg := getCOSEInt(m, 3)
	if !hasAlg {
		return COSEKey{}, fmt.Errorf("%w: COSE_Key missing alg", ErrInvalid)
	}
	rawCopy := append([]byte(nil), raw...)

	switch kty {
	case 2: // EC2 (P-256 / ES256)
		if alg != AlgES256 {
			return COSEKey{}, fmt.Errorf("%w: unsupported EC2 COSE algorithm %d", ErrInvalid, alg)
		}
		crv, ok := getCOSEInt(m, -1)
		if !ok || crv != 1 {
			return COSEKey{}, fmt.Errorf("%w: EC2 key must use P-256 curve (crv=1)", ErrInvalid)
		}
		x, okX := getCOSEBytes(m, -2)
		y, okY := getCOSEBytes(m, -3)
		if !okX || !okY || len(x) != 32 || len(y) != 32 {
			return COSEKey{}, fmt.Errorf("%w: invalid P-256 coordinates", ErrInvalid)
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], x)
		copy(uncompressed[33:65], y)
		// ecdh.P256().NewPublicKey validates point-on-curve and rejects point at infinity.
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return COSEKey{}, fmt.Errorf("%w: P-256 point invalid", ErrInvalid)
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(x),
			Y:     new(big.Int).SetBytes(y),
		}
		return COSEKey{Algorithm: AlgES256, Raw: rawCopy, pub: pub}, nil

	case 1: // OKP (Ed25519 / EdDSA)
		if alg != AlgEdDSA {
			return COSEKey{}, fmt.Errorf("%w: unsupported OKP COSE algorithm %d", ErrInvalid, alg)
		}
		crv, ok := getCOSEInt(m, -1)
		if !ok || crv != 6 {
			return COSEKey{}, fmt.Errorf("%w: OKP key must use Ed25519 curve (crv=6)", ErrInvalid)
		}
		x, okX := getCOSEBytes(m, -2)
		if !okX || len(x) != ed25519.PublicKeySize {
			return COSEKey{}, fmt.Errorf("%w: invalid Ed25519 public key length", ErrInvalid)
		}
		pub := ed25519.PublicKey(append([]byte(nil), x...))
		return COSEKey{Algorithm: AlgEdDSA, Raw: rawCopy, pub: pub}, nil

	case 3: // RSA (RS256 >= 2048-bit)
		if alg != AlgRS256 {
			return COSEKey{}, fmt.Errorf("%w: unsupported RSA COSE algorithm %d", ErrInvalid, alg)
		}
		nBytes, okN := getCOSEBytes(m, -1)
		eBytes, okE := getCOSEBytes(m, -2)
		if !okN || !okE || len(nBytes) == 0 || len(eBytes) == 0 || len(eBytes) > 8 {
			return COSEKey{}, fmt.Errorf("%w: invalid RSA key parameters", ErrInvalid)
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < 2048 {
			return COSEKey{}, fmt.Errorf("%w: RSA modulus must be at least 2048 bits (got %d)", ErrInvalid, n.BitLen())
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() || eBig.BitLen() > 31 {
			return COSEKey{}, fmt.Errorf("%w: RSA exponent out of range", ErrInvalid)
		}
		e := int(eBig.Int64())
		if e < 3 || e%2 == 0 {
			return COSEKey{}, fmt.Errorf("%w: invalid RSA exponent %d", ErrInvalid, e)
		}
		pub := &rsa.PublicKey{N: n, E: e}
		return COSEKey{Algorithm: AlgRS256, Raw: rawCopy, pub: pub}, nil

	default:
		return COSEKey{}, fmt.Errorf("%w: unsupported COSE kty %d", ErrInvalid, kty)
	}
}

// Verify verifies signature over message using the COSEKey algorithm.
func (k COSEKey) Verify(message, signature []byte) error {
	switch pub := k.pub.(type) {
	case *ecdsa.PublicKey:
		sum := sha256.Sum256(message)
		if !ecdsa.VerifyASN1(pub, sum[:], signature) {
			return ErrVerificationFailed
		}
		return nil
	case ed25519.PublicKey:
		if len(signature) != ed25519.SignatureSize || !ed25519.Verify(pub, message, signature) {
			return ErrVerificationFailed
		}
		return nil
	case *rsa.PublicKey:
		sum := sha256.Sum256(message)
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], signature); err != nil {
			return ErrVerificationFailed
		}
		return nil
	default:
		return ErrInvalid
	}
}

func getCOSEInt(m CBORMap, key int64) (int, bool) {
	v, ok := m.GetInt(key)
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		if int64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case uint64:
		if n > uint64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func getCOSEBytes(m CBORMap, key int64) ([]byte, bool) {
	v, ok := m.GetInt(key)
	if !ok {
		return nil, false
	}
	bs, ok := v.([]byte)
	return bs, ok
}
