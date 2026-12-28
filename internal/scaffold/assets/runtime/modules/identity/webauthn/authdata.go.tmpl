package webauthn

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// AuthFlags holds the WebAuthn authenticatorData flags byte.
type AuthFlags byte

const (
	FlagUP AuthFlags = 0x01 // User Present
	FlagUV AuthFlags = 0x04 // User Verified
	FlagBE AuthFlags = 0x08 // Backup Eligibility
	FlagBS AuthFlags = 0x10 // Backup State
	FlagAT AuthFlags = 0x40 // Attested Credential Data included
	FlagED AuthFlags = 0x80 // Extension Data included
)

func (f AuthFlags) UserPresent() bool    { return f&FlagUP != 0 }
func (f AuthFlags) UserVerified() bool   { return f&FlagUV != 0 }
func (f AuthFlags) BackupEligible() bool { return f&FlagBE != 0 }
func (f AuthFlags) BackupState() bool    { return f&FlagBS != 0 }
func (f AuthFlags) HasAttested() bool    { return f&FlagAT != 0 }
func (f AuthFlags) HasExtensions() bool  { return f&FlagED != 0 }

// AuthenticatorData is a parsed WebAuthn authenticatorData structure.
type AuthenticatorData struct {
	RPIDHash     [32]byte
	Flags        AuthFlags
	SignCount    uint32
	AAGUID       string
	CredentialID []byte
	COSEKeyRaw   []byte
	COSEKey      COSEKey
	Raw          []byte
}

// AttestationObject is a parsed WebAuthn attestationObject CBOR map.
type AttestationObject struct {
	Format   string
	AuthData AuthenticatorData
	AttStmt  CBORMap
}

// ParseAuthenticatorData strictly parses raw authenticatorData bytes.
func ParseAuthenticatorData(raw []byte) (AuthenticatorData, error) {
	if len(raw) < 37 {
		return AuthenticatorData{}, fmt.Errorf("%w: authenticatorData too short (%d bytes)", ErrInvalid, len(raw))
	}
	var ad AuthenticatorData
	copy(ad.RPIDHash[:], raw[0:32])
	ad.Flags = AuthFlags(raw[32])
	ad.SignCount = binary.BigEndian.Uint32(raw[33:37])
	ad.Raw = append([]byte(nil), raw...)

	pos := 37
	if ad.Flags.HasAttested() {
		if len(raw)-pos < 18 {
			return AuthenticatorData{}, fmt.Errorf("%w: truncated attested credential data", ErrInvalid)
		}
		ad.AAGUID = formatUUID16(raw[pos : pos+16])
		pos += 16
		credLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		pos += 2
		if credLen == 0 || credLen > 1023 || len(raw)-pos < credLen {
			return AuthenticatorData{}, fmt.Errorf("%w: invalid credentialId length %d", ErrInvalid, credLen)
		}
		ad.CredentialID = append([]byte(nil), raw[pos:pos+credLen]...)
		pos += credLen
		val, consumed, err := DecodeCBORPrefix(raw[pos:])
		if err != nil {
			return AuthenticatorData{}, fmt.Errorf("%w: invalid credentialPublicKey CBOR: %v", ErrInvalid, err)
		}
		m, ok := val.(CBORMap)
		if !ok {
			return AuthenticatorData{}, fmt.Errorf("%w: credentialPublicKey must be a CBOR map", ErrInvalid)
		}
		coseRaw := raw[pos : pos+consumed]
		ck, err := parseCOSEMap(m, coseRaw)
		if err != nil {
			return AuthenticatorData{}, err
		}
		ad.COSEKeyRaw = append([]byte(nil), coseRaw...)
		ad.COSEKey = ck
		pos += consumed
	}
	if ad.Flags.HasExtensions() {
		val, consumed, err := DecodeCBORPrefix(raw[pos:])
		if err != nil {
			return AuthenticatorData{}, fmt.Errorf("%w: invalid extension CBOR: %v", ErrInvalid, err)
		}
		if _, ok := val.(CBORMap); !ok {
			return AuthenticatorData{}, fmt.Errorf("%w: authenticatorData extensions must be a CBOR map", ErrInvalid)
		}
		pos += consumed
	}
	if pos != len(raw) {
		return AuthenticatorData{}, fmt.Errorf("%w: unexpected trailing bytes in authenticatorData (%d)", ErrInvalid, len(raw)-pos)
	}
	return ad, nil
}

// ParseAttestationObject decodes and validates a WebAuthn attestationObject.
func ParseAttestationObject(raw []byte) (AttestationObject, error) {
	val, err := DecodeCBORExact(raw)
	if err != nil {
		return AttestationObject{}, err
	}
	m, ok := val.(CBORMap)
	if !ok {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject must be a CBOR map", ErrInvalid)
	}
	fmtVal, ok := m.GetString("fmt")
	if !ok {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject missing fmt", ErrInvalid)
	}
	fmtStr, ok := fmtVal.(string)
	if !ok || fmtStr == "" {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject fmt must be non-empty string", ErrInvalid)
	}
	adVal, ok := m.GetString("authData")
	if !ok {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject missing authData", ErrInvalid)
	}
	adBytes, ok := adVal.([]byte)
	if !ok {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject authData must be bytes", ErrInvalid)
	}
	ad, err := ParseAuthenticatorData(adBytes)
	if err != nil {
		return AttestationObject{}, err
	}
	if !ad.Flags.HasAttested() {
		return AttestationObject{}, fmt.Errorf("%w: attestationObject authData missing AT flag", ErrInvalid)
	}
	var stmt CBORMap
	if sVal, has := m.GetString("attStmt"); has {
		if sm, ok := sVal.(CBORMap); ok {
			stmt = sm
		} else {
			return AttestationObject{}, fmt.Errorf("%w: attestationObject attStmt must be a CBOR map", ErrInvalid)
		}
	}
	return AttestationObject{Format: fmtStr, AuthData: ad, AttStmt: stmt}, nil
}

func formatUUID16(b []byte) string {
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
