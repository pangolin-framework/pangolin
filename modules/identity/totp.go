package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 / RFC 4226 TOTP standard uses HMAC-SHA1 for authenticator compatibility
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpPeriodSeconds = 30
	totpDigits        = 6
)

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// TOTPEnrollment is returned once when initiating TOTP 2FA enrollment.
type TOTPEnrollment struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

// GenerateTOTPSecret generates a cryptographically random 160-bit Base32 secret
// and its otpauth://totp/ provisioning URI.
func GenerateTOTPSecret(issuer, accountLabel string) (TOTPEnrollment, error) {
	if strings.TrimSpace(issuer) == "" {
		issuer = "panGOlin"
	}
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return TOTPEnrollment{}, err
	}
	secret := totpBase32.EncodeToString(raw)
	label := url.PathEscape(issuer + ":" + accountLabel)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return TOTPEnrollment{
		Secret: secret,
		URI:    "otpauth://totp/" + label + "?" + q.Encode(),
	}, nil
}

// GenerateTOTPCode computes the 6-digit RFC 6238 TOTP code and time step for secret at at.
func GenerateTOTPCode(secret string, at time.Time) (string, int64, error) {
	key, err := totpBase32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(key) < 10 {
		return "", 0, ErrInvalid
	}
	step := at.UTC().Unix() / totpPeriodSeconds
	return hotp(key, uint64(step)), step, nil
}

// VerifyTOTPCode validates a 6-digit RFC 6238 TOTP code allowing ±1 time step
// while rejecting any step <= lastUsedStep to prevent single-window replay.
func VerifyTOTPCode(secret, code string, at time.Time, lastUsedStep int64) (bool, int64) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits {
		return false, 0
	}
	key, err := totpBase32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(key) < 10 {
		return false, 0
	}
	nowStep := at.UTC().Unix() / totpPeriodSeconds
	for delta := int64(-1); delta <= 1; delta++ {
		step := nowStep + delta
		if step < 0 || step <= lastUsedStep {
			continue
		}
		candidate := hotp(key, uint64(step))
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(code)) == 1 {
			return true, step
		}
	}
	return false, 0
}

func hotp(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", bin%1_000_000)
}

// GenerateRecoveryCodes creates count single-use recovery codes and returns
// (plaintextCodes, sha256HexHashes).
func GenerateRecoveryCodes(count int) ([]string, []string, error) {
	if count <= 0 {
		count = 8
	}
	plain := make([]string, count)
	hashes := make([]string, count)
	for i := 0; i < count; i++ {
		var b [5]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, nil, err
		}
		h := strings.ToUpper(hex.EncodeToString(b[:]))
		code := h[:5] + "-" + h[5:]
		plain[i] = code
		hashes[i] = hashOpaqueToken(normalizeRecoveryCode(code))
	}
	return plain, hashes, nil
}

func normalizeRecoveryCode(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
}

func hashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

func generateOpaqueToken(prefix string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(b[:]), nil
}
