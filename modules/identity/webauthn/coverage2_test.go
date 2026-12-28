package webauthn_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

func TestWebAuthnCBORCOSEAuthDataServiceExtra(t *testing.T) {
	// Deeply nested CBOR (> 16).
	deep := bytes.Repeat([]byte{0x81}, 20)
	deep = append(deep, 0x00)
	if _, err := webauthn.DecodeCBORExact(deep); err == nil {
		t.Fatal("expected depth overflow")
	}
	// Major type 6 tag unsupported.
	if _, err := webauthn.DecodeCBORExact([]byte{0xc0, 0x00}); err == nil {
		t.Fatal("expected major type 6 unsupported")
	}
	// Negative int overflow (-1 - (MaxInt64+1)).
	var negOv [9]byte
	negOv[0] = 0x3b // major 1, uint64 arg
	binary.BigEndian.PutUint64(negOv[1:], uint64(1)<<63)
	if _, err := webauthn.DecodeCBORExact(negOv[:]); err == nil {
		t.Fatal("expected negative int overflow")
	}
	// Duplicate map keys of bytes, bool, nil.
	for _, dupMap := range []webauthn.CBORMap{
		{{Key: []byte{1, 2}, Value: 1}, {Key: []byte{1, 2}, Value: 2}},
		{{Key: true, Value: 1}, {Key: true, Value: 2}},
		{{Key: nil, Value: 1}, {Key: nil, Value: 2}},
		{{Key: "k", Value: 1}, {Key: "k", Value: 2}},
	} {
		raw, _ := webauthn.EncodeCBOR(dupMap)
		if _, err := webauthn.DecodeCBORExact(raw); err == nil {
			t.Fatalf("expected dup key error for %+v", dupMap)
		}
	}
	// Multi-width integers (2-byte, 4-byte, 8-byte) & truncated payloads.
	for _, raw := range [][]byte{
		{0x19, 0x01},             // truncated uint16
		{0x1a, 0x00, 0x01},       // truncated uint32
		{0x1b, 0x00, 0x01, 0x02}, // truncated uint64
		{0x59, 0x01, 0x00, 0xaa}, // truncated bytes
		{0x98, 0x02, 0x01},       // truncated array
		{0xb9, 0x01, 0x01},       // oversized map
		{0xa1, 0x01},             // truncated map value
		{0x7f, 0xff},             // indefinite text
	} {
		if _, err := webauthn.DecodeCBORExact(raw); err == nil {
			t.Fatalf("expected decode error for %x", raw)
		}
	}
	// EncodeCBOR negative int & invalid UTF-8 & invalid nested.
	if _, err := webauthn.EncodeCBOR(string([]byte{0xff, 0xfe})); err == nil {
		t.Fatal("expected invalid UTF-8 encode err")
	}
	if _, err := webauthn.EncodeCBOR([]any{struct{}{}}); err == nil {
		t.Fatal("expected nested invalid encode err")
	}
	if _, err := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: struct{}{}, Value: 1}}); err == nil {
		t.Fatal("expected map key invalid encode err")
	}
	if _, err := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: "k", Value: struct{}{}}}); err == nil {
		t.Fatal("expected map val invalid encode err")
	}
	if _, err := webauthn.EncodeCBOR(int(-5)); err != nil {
		t.Fatal(err)
	}

	// COSE errors across EC2, OKP, RSA + zero-value Verify.
	var zeroCOSE webauthn.COSEKey
	if err := zeroCOSE.Verify(nil, nil); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected ErrInvalid zero COSEKey")
	}
	for _, m := range []webauthn.CBORMap{
		{},                                 // missing kty
		{{Key: int64(1), Value: int64(2)}}, // missing alg
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: "bad"}},                                                       // non-int alg
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: ^uint64(6)}},                                                  // uint64 wraparound
		{{Key: int64(1), Value: int64(1)}, {Key: int64(3), Value: ^uint64(7)}},                                                  // uint64 wraparound
		{{Key: int64(1), Value: int64(3)}, {Key: int64(3), Value: ^uint64(256)}},                                                // uint64 wraparound
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: int64(-99)}},                                                  // unsupported EC2 alg
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: int64(webauthn.AlgES256)}, {Key: int64(-1), Value: int64(2)}}, // wrong EC2 curve
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: int64(webauthn.AlgES256)}, {Key: int64(-1), Value: int64(1)}, {Key: int64(-2), Value: make([]byte, 16)}, {Key: int64(-3), Value: make([]byte, 32)}},
		{{Key: int64(1), Value: int64(2)}, {Key: int64(3), Value: int64(webauthn.AlgES256)}, {Key: int64(-1), Value: int64(1)}, {Key: int64(-2), Value: make([]byte, 32)}, {Key: int64(-3), Value: make([]byte, 32)}},
		{{Key: int64(1), Value: int64(1)}, {Key: int64(3), Value: int64(-99)}},                                                  // unsupported OKP alg
		{{Key: int64(1), Value: int64(1)}, {Key: int64(3), Value: int64(webauthn.AlgEdDSA)}, {Key: int64(-1), Value: int64(7)}}, // wrong OKP curve
		{{Key: int64(1), Value: int64(1)}, {Key: int64(3), Value: int64(webauthn.AlgEdDSA)}, {Key: int64(-1), Value: int64(6)}, {Key: int64(-2), Value: make([]byte, 10)}},
		{{Key: int64(1), Value: int64(3)}, {Key: int64(3), Value: int64(-99)}}, // unsupported RSA alg
		{{Key: int64(1), Value: int64(3)}, {Key: int64(3), Value: int64(webauthn.AlgRS256)}, {Key: int64(-1), Value: []byte{}}, {Key: int64(-2), Value: []byte{}}},
		{{Key: int64(1), Value: int64(3)}, {Key: int64(3), Value: int64(webauthn.AlgRS256)}, {Key: int64(-1), Value: bytes.Repeat([]byte{0xff}, 256)}, {Key: int64(-2), Value: []byte{0x04}}},                   // even exponent
		{{Key: int64(1), Value: int64(3)}, {Key: int64(3), Value: int64(webauthn.AlgRS256)}, {Key: int64(-1), Value: bytes.Repeat([]byte{0xff}, 256)}, {Key: int64(-2), Value: []byte{0x80, 0x00, 0x00, 0x01}}}, // exponent > 2^31-1
	} {
		raw, _ := webauthn.EncodeCBOR(m)
		if _, err := webauthn.ParseCOSEPublicKey(raw); err == nil {
			t.Fatalf("expected COSE error for %+v", m)
		}
	}
	// Bad signature verification for ES256, EdDSA, RS256.
	for _, alg := range []int{webauthn.AlgES256, webauthn.AlgEdDSA, webauthn.AlgRS256} {
		a := newTestAuth(t, alg)
		ck, err := webauthn.ParseCOSEPublicKey(a.coseRaw)
		if err != nil {
			t.Fatal(err)
		}
		if err := ck.Verify([]byte("msg"), []byte("badsig")); !errors.Is(err, webauthn.ErrVerificationFailed) {
			t.Fatalf("alg %d bad sig err = %v", alg, err)
		}
	}
	_ = rsa.GenerateKey

	// AuthData & AttestationObject error branches.
	if _, err := webauthn.ParseAuthenticatorData(make([]byte, 10)); err == nil {
		t.Fatal("expected short authData err")
	}
	atShort := make([]byte, 40)
	atShort[32] = byte(webauthn.FlagAT)
	if _, err := webauthn.ParseAuthenticatorData(atShort); err == nil {
		t.Fatal("expected truncated AT err")
	}
	atBadLen := make([]byte, 55)
	atBadLen[32] = byte(webauthn.FlagAT)
	if _, err := webauthn.ParseAuthenticatorData(atBadLen); err == nil {
		t.Fatal("expected zero credLen err")
	}
	extBad := make([]byte, 37)
	extBad[32] = byte(webauthn.FlagED)
	extNonMap, _ := webauthn.EncodeCBOR([]any{1})
	if _, err := webauthn.ParseAuthenticatorData(append(extBad, extNonMap...)); err == nil {
		t.Fatal("expected non-map ext err")
	}
	for _, attMap := range []webauthn.CBORMap{
		{},
		{{Key: "fmt", Value: ""}},
		{{Key: "fmt", Value: "none"}},
		{{Key: "fmt", Value: "none"}, {Key: "authData", Value: "not-bytes"}},
		{{Key: "fmt", Value: "none"}, {Key: "authData", Value: make([]byte, 37)}}, // missing AT
	} {
		raw, _ := webauthn.EncodeCBOR(attMap)
		if _, err := webauthn.ParseAttestationObject(raw); err == nil {
			t.Fatalf("expected AttestationObject err for %+v", attMap)
		}
	}
	// Bad attStmt type.
	auth := newTestAuth(t, webauthn.AlgEdDSA)
	var validAD bytes.Buffer
	validAD.Write(make([]byte, 32))
	validAD.WriteByte(byte(webauthn.FlagUP | webauthn.FlagAT))
	validAD.Write(make([]byte, 20))
	var cl [2]byte
	binary.BigEndian.PutUint16(cl[:], uint16(len(auth.credID)))
	validAD.Write(cl[:])
	validAD.Write(auth.credID)
	validAD.Write(auth.coseRaw)
	badStmt, _ := webauthn.EncodeCBOR(webauthn.CBORMap{{Key: "fmt", Value: "none"}, {Key: "authData", Value: validAD.Bytes()}, {Key: "attStmt", Value: "bad"}})
	if _, err := webauthn.ParseAttestationObject(badStmt); err == nil {
		t.Fatal("expected bad attStmt err")
	}

	// Service edge cases: empty args, crossOrigin, wrong type, expired challenge, OtherFactorChecker, nil MFAProvider.
	svc, idSvc, clk, _ := newTestEnv(t, webauthn.UserVerificationPreferred)
	ctx := context.Background()
	if _, err := svc.BeginRegistration(ctx, "", "a", "u", ""); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid")
	}
	if _, err := svc.FinishRegistration(ctx, "", "a", webauthn.RegistrationResponse{}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid")
	}
	if _, err := svc.BeginLogin(ctx, ""); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid")
	}
	if _, err := svc.BeginMFA(ctx, "", "a"); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid")
	}
	if _, err := svc.FinishMFA(ctx, "t-1", "", webauthn.AssertionResponse{}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid")
	}
	if err := svc.RenameCredential(ctx, "t-1", "a", "id", "  "); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected invalid name")
	}
	if _, err := webauthn.NewMFAProvider(nil).Required(ctx, identity.MFASubject{}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected nil svc err")
	}
	if _, err := webauthn.NewMFAProvider(nil).Verify(ctx, identity.MFASubject{}, identity.MFAProof{}); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatal("expected nil svc err")
	}
	// Cross-origin & wrong clientData type & missing UP flag & expired challenge.
	badCD, _ := json.Marshal(webauthn.ClientDataJSON{Type: "webauthn.get", Origin: "https://app.example.com"})
	if _, err := svc.FinishRegistration(ctx, "t-1", "a", webauthn.RegistrationResponse{ClientDataJSON: badCD}); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatal("expected wrong type err")
	}
	crossCD, _ := json.Marshal(webauthn.ClientDataJSON{Type: "webauthn.create", Origin: "https://app.example.com", CrossOrigin: true})
	if _, err := svc.FinishRegistration(ctx, "t-1", "a", webauthn.RegistrationResponse{ClientDataJSON: crossCD}); !errors.Is(err, webauthn.ErrOriginNotAllowed) {
		t.Fatal("expected cross origin err")
	}
	regOpts, _ := svc.BeginRegistration(ctx, "t-1", "acc1", "u", "")
	clk.Advance(10 * time.Minute)
	if _, err := svc.FinishRegistration(ctx, "t-1", "acc1", auth.regResponse(t, "app.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP, 0)); !errors.Is(err, webauthn.ErrChallengeInvalid) {
		t.Fatal("expected expired challenge err")
	}
	// DeleteCredential with OtherFactorChecker returning true and error.
	acc, _ := idSvc.CreateExternalAccount(ctx, "t-1", "ofc@example.com", "ofc", "OFC")
	eph, _ := cache.NewMemoryEphemeral(16, cache.WithEphemeralClock(clk))
	st := webauthn.NewMemoryStore()
	otherOK := true
	var otherErr error
	svcOFC, _ := webauthn.NewService(webauthn.Config{
		RPID: "app.example.com", AllowedOrigins: []string{"https://app.example.com"},
		Store: st, Challenges: eph, Clock: clk,
		OtherFactorChecker: func(context.Context, string, string) (bool, error) { return otherOK, otherErr },
	})
	ro, _ := svcOFC.BeginRegistration(ctx, "t-1", acc.ID, "ofc", "")
	c, err := svcOFC.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", ro.Challenge, webauthn.FlagUP, 0))
	if err != nil {
		t.Fatal(err)
	}
	otherErr = errors.New("checker down")
	if err := svcOFC.DeleteCredential(ctx, "t-1", acc.ID, c.ID, false); err == nil {
		t.Fatal("expected checker error")
	}
	otherErr = nil
	if err := svcOFC.DeleteCredential(ctx, "t-1", acc.ID, c.ID, false); err != nil {
		t.Fatalf("expected delete allowed when other factor exists: %v", err)
	}
	if err := svcOFC.DeleteCredential(ctx, "t-1", acc.ID, "missing", false); !errors.Is(err, webauthn.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	// Invalid credentialId length (>1023) & missing UP flag & malformed clientDataJSON.
	tooLong := make([]byte, 55)
	tooLong[32] = byte(webauthn.FlagAT)
	binary.BigEndian.PutUint16(tooLong[53:55], 1024)
	if _, err := webauthn.ParseAuthenticatorData(tooLong); err == nil {
		t.Fatal("expected credLen > 1023 error")
	}
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, webauthn.RegistrationResponse{ClientDataJSON: []byte("{bad")}); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatal("expected malformed clientData err")
	}
	roUP, _ := svc.BeginRegistration(ctx, "t-1", acc.ID, "ofc", "")
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", roUP.Challenge, 0, 0)); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatal("expected missing UP flag err")
	}
	_ = rand.Reader
}
