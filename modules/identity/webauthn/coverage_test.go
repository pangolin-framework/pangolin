package webauthn_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

func TestWebAuthnCBORCOSEAuthDataAndServiceCoverage(t *testing.T) {
	// CBOR encode/decode round-trip across all widths & types.
	bigBytes := bytes.Repeat([]byte{0xab}, 300)
	sample := webauthn.CBORMap{
		{Key: uint64(0), Value: uint64(23)},
		{Key: uint64(30), Value: uint64(300)},
		{Key: uint64(70000), Value: uint64(1 << 40)},
		{Key: int64(-1), Value: int64(-500)},
		{Key: "b", Value: bigBytes},
		{Key: "s", Value: "hello"},
		{Key: "arr", Value: []any{true, false, nil, int(7)}},
	}
	enc, err := webauthn.EncodeCBOR(sample)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := webauthn.DecodeCBORExact(enc)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := dec.(webauthn.CBORMap)
	if !ok {
		t.Fatalf("expected CBORMap, got %T", dec)
	}
	if v, ok := m.GetInt(0); !ok || v.(uint64) != 23 {
		t.Fatal("GetInt uint failed")
	}
	if v, ok := m.GetInt(-1); !ok || v.(int64) != -500 {
		t.Fatal("GetInt neg failed")
	}
	if _, ok := m.GetString("missing"); ok {
		t.Fatal("expected missing string")
	}
	// Reject unsupported encode type, trailing bytes, duplicate keys, invalid UTF-8, simple values, oversized arrays.
	if _, err := webauthn.EncodeCBOR(struct{}{}); err == nil {
		t.Fatal("expected encode error")
	}
	if _, err := webauthn.DecodeCBORExact(append(enc, 0x00)); err == nil {
		t.Fatal("expected trailing byte error")
	}
	dup, _ := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: int64(1), Value: "a"}, {Key: uint64(1), Value: "b"}})
	if _, err := webauthn.DecodeCBORExact(dup); err == nil {
		t.Fatal("expected duplicate key error")
	}
	if _, err := webauthn.DecodeCBORExact([]byte{0x62, 0xff, 0xfe}); err == nil {
		t.Fatal("expected invalid UTF-8 error")
	}
	if _, err := webauthn.DecodeCBORExact([]byte{0xbf, 0xff}); err == nil {
		t.Fatal("expected indefinite error")
	}
	if _, err := webauthn.DecodeCBORExact([]byte{0xf8, 0x30}); err == nil {
		t.Fatal("expected simple value error")
	}
	if _, err := webauthn.DecodeCBORExact([]byte{0x99, 0x01, 0x01}); err == nil {
		t.Fatal("expected oversized array error")
	}
	if _, err := webauthn.DecodeCBORExact([]byte{0x18}); err == nil {
		t.Fatal("expected truncated error")
	}
	// Reject RSA < 2048-bit.
	smallRSA, _ := rsa.GenerateKey(rand.Reader, 1024)
	var eb [4]byte
	binary.BigEndian.PutUint32(eb[:], uint32(smallRSA.E))
	smallCOSE, _ := webauthn.EncodeCBOR(webauthn.CBORMap{
		{Key: int64(1), Value: int64(3)},
		{Key: int64(3), Value: int64(webauthn.AlgRS256)},
		{Key: int64(-1), Value: smallRSA.N.Bytes()},
		{Key: int64(-2), Value: bytes.TrimLeft(eb[:], "\x00")},
	})
	if _, err := webauthn.ParseCOSEPublicKey(smallCOSE); err == nil {
		t.Fatal("expected weak RSA key rejected")
	}
	// Reject bad COSE kty / crv / non-map.
	nonMap, _ := webauthn.EncodeCBOR("hello")
	if _, err := webauthn.ParseCOSEPublicKey(nonMap); err == nil {
		t.Fatal("expected non-map rejected")
	}
	badKty, _ := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: int64(1), Value: int64(99)}})
	if _, err := webauthn.ParseCOSEPublicKey(badKty); err == nil {
		t.Fatal("expected bad kty rejected")
	}
	// AuthData with extensions map & trailing bytes rejection.
	var adBuf bytes.Buffer
	adBuf.Write(make([]byte, 32))
	adBuf.WriteByte(byte(webauthn.FlagUP | webauthn.FlagED))
	adBuf.Write(make([]byte, 4))
	ext, _ := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: "credProps", Value: true}})
	adBuf.Write(ext)
	if _, err := webauthn.ParseAuthenticatorData(adBuf.Bytes()); err != nil {
		t.Fatalf("valid extension authData failed: %v", err)
	}
	if _, err := webauthn.ParseAuthenticatorData(append(adBuf.Bytes(), 0x00)); err == nil {
		t.Fatal("expected trailing authData byte error")
	}
	if _, err := webauthn.ParseAttestationObject(nonMap); err == nil {
		t.Fatal("expected non-map attestation error")
	}

	// Service constructor & memory store edge cases.
	eph, _ := cache.NewMemoryEphemeral(16, cache.WithEphemeralClock(clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))))
	st := webauthn.NewMemoryStore()
	if _, err := webauthn.NewService(webauthn.Config{}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid RPID")
	}
	if _, err := webauthn.NewService(webauthn.Config{RPID: "example.com"}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected missing origins")
	}
	if _, err := webauthn.NewService(webauthn.Config{RPID: "example.com", AllowedOrigins: []string{"https://example.com"}}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected missing store/challenges")
	}
	if _, err := webauthn.NewService(webauthn.Config{RPID: "example.com", AllowedOrigins: []string{"https://example.com"}, Store: st, Challenges: eph, UserVerification: "bogus"}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid UV")
	}
	svc, _, _, _ := newTestEnv(t, webauthn.UserVerificationPreferred)
	ctx := context.Background()
	if len(webauthn.NewACRProvider(svc).SupportedACRs("t-1")) != 1 {
		t.Fatal("expected AAL3 ACR")
	}
	if _, err := svc.BeginMFA(ctx, "t-1", "nobody"); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound for MFA without credentials")
	}
	if _, err := webauthn.NewMFAProvider(svc).Verify(ctx, identity.MFASubject{TenantID: "t-1", AccountID: "a"}, identity.MFAProof{Code: "{bad"}); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatal("expected verification failed")
	}
	// MemoryStore not-found errors.
	now := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)).Now()
	if err := st.UpdateCredentialUsage(ctx, "t-1", "none", 0, 1, false, now); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if err := st.FreezeCredential(ctx, "t-1", "none", "r", now); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if err := st.RenameCredential(ctx, "t-1", "a", "none", "n", now); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if err := st.UnfreezeCredential(ctx, "t-1", "none", now); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if err := st.DeleteCredential(ctx, "t-1", "a", "none"); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
}
