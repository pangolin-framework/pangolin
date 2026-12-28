package webauthn_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	"github.com/pangolin-framework/pangolin/platform/cache"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type testAuth struct {
	alg      int
	credID   []byte
	aaguid   [16]byte
	coseRaw  []byte
	signFunc func(msg []byte) []byte
}

func newTestAuth(t testing.TB, alg int) *testAuth {
	t.Helper()
	var credID [16]byte
	_, _ = rand.Read(credID[:])
	var aaguid [16]byte
	copy(aaguid[:], "pangolin-aaguid1")
	a := &testAuth{alg: alg, credID: credID[:], aaguid: aaguid}

	switch alg {
	case webauthn.AlgES256:
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		x := make([]byte, 32)
		y := make([]byte, 32)
		priv.X.FillBytes(x)
		priv.Y.FillBytes(y)
		raw, err := webauthn.EncodeCBOR(webauthn.CBORMap{
			{Key: int64(1), Value: int64(2)},
			{Key: int64(3), Value: int64(webauthn.AlgES256)},
			{Key: int64(-1), Value: int64(1)},
			{Key: int64(-2), Value: x},
			{Key: int64(-3), Value: y},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.coseRaw = raw
		a.signFunc = func(msg []byte) []byte {
			sum := sha256.Sum256(msg)
			sig, err := ecdsa.SignASN1(rand.Reader, priv, sum[:])
			if err != nil {
				t.Fatal(err)
			}
			return sig
		}
	case webauthn.AlgEdDSA:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := webauthn.EncodeCBOR(webauthn.CBORMap{
			{Key: int64(1), Value: int64(1)},
			{Key: int64(3), Value: int64(webauthn.AlgEdDSA)},
			{Key: int64(-1), Value: int64(6)},
			{Key: int64(-2), Value: []byte(pub)},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.coseRaw = raw
		a.signFunc = func(msg []byte) []byte {
			return ed25519.Sign(priv, msg)
		}
	case webauthn.AlgRS256:
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		var eBuf [4]byte
		binary.BigEndian.PutUint32(eBuf[:], uint32(priv.E))
		eTrim := bytes.TrimLeft(eBuf[:], "\x00")
		raw, err := webauthn.EncodeCBOR(webauthn.CBORMap{
			{Key: int64(1), Value: int64(3)},
			{Key: int64(3), Value: int64(webauthn.AlgRS256)},
			{Key: int64(-1), Value: priv.N.Bytes()},
			{Key: int64(-2), Value: eTrim},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.coseRaw = raw
		a.signFunc = func(msg []byte) []byte {
			sum := sha256.Sum256(msg)
			sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
			if err != nil {
				t.Fatal(err)
			}
			return sig
		}
	default:
		t.Fatalf("unsupported alg %d", alg)
	}
	return a
}

func (a *testAuth) regResponse(t testing.TB, rpID, origin, challenge string, flags webauthn.AuthFlags, signCount uint32) webauthn.RegistrationResponse {
	t.Helper()
	rpHash := sha256.Sum256([]byte(rpID))
	var buf bytes.Buffer
	buf.Write(rpHash[:])
	buf.WriteByte(byte(flags | webauthn.FlagAT))
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf.Write(sc[:])
	buf.Write(a.aaguid[:])
	var cidLen [2]byte
	binary.BigEndian.PutUint16(cidLen[:], uint16(len(a.credID)))
	buf.Write(cidLen[:])
	buf.Write(a.credID)
	buf.Write(a.coseRaw)
	attObj, err := webauthn.EncodeCBOR(webauthn.CBORMap{
		{Key: "fmt", Value: "none"},
		{Key: "attStmt", Value: webauthn.CBORMap{}},
		{Key: "authData", Value: buf.Bytes()},
	})
	if err != nil {
		t.Fatal(err)
	}
	cd, _ := json.Marshal(webauthn.ClientDataJSON{Type: "webauthn.create", Challenge: challenge, Origin: origin})
	return webauthn.RegistrationResponse{
		Name:              "TestKey",
		ClientDataJSON:    cd,
		AttestationObject: attObj,
		Transports:        []string{"internal"},
	}
}

func (a *testAuth) assertResponse(t testing.TB, rpID, origin, challenge string, flags webauthn.AuthFlags, signCount uint32) webauthn.AssertionResponse {
	t.Helper()
	rpHash := sha256.Sum256([]byte(rpID))
	var buf bytes.Buffer
	buf.Write(rpHash[:])
	buf.WriteByte(byte(flags))
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	buf.Write(sc[:])
	authData := buf.Bytes()
	cd, _ := json.Marshal(webauthn.ClientDataJSON{Type: "webauthn.get", Challenge: challenge, Origin: origin})
	cdHash := sha256.Sum256(cd)
	signed := append(append([]byte(nil), authData...), cdHash[:]...)
	sig := a.signFunc(signed)
	return webauthn.AssertionResponse{
		CredentialID:      base64.RawURLEncoding.EncodeToString(a.credID),
		ClientDataJSON:    cd,
		AuthenticatorData: authData,
		Signature:         sig,
	}
}

func newTestEnv(t testing.TB, uv webauthn.UserVerificationRequirement) (*webauthn.Service, *identity.Service, *clock.Fake, *webauthn.MemoryStore) {
	svc, id, clk, st, _ := configuredEnv(t, uv)
	return svc, id, clk, st
}

func configuredEnv(t testing.TB, uv webauthn.UserVerificationRequirement) (*webauthn.Service, *identity.Service, *clock.Fake, *webauthn.MemoryStore, identity.Config) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ms, keyring.WithClock(clk), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := identity.Config{
		Store:    identity.NewMemoryStore(),
		KeyRing:  kr,
		Issuer:   "https://id.test",
		Audience: "https://api.test",
		Clock:    clk,
	}
	idSvc, err := identity.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	eph, err := cache.NewMemoryEphemeral(256, cache.WithEphemeralClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	st := webauthn.NewMemoryStore()
	svc, err := webauthn.NewService(webauthn.Config{
		RPID:               "app.example.com",
		RPDisplayName:      "Example",
		AllowedOrigins:     []string{"https://app.example.com"},
		AllowLocalhostHTTP: false,
		UserVerification:   uv,
		Store:              st,
		Challenges:         eph,
		Identity:           idSvc,
		Clock:              clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, idSvc, clk, st, cfg
}

func TestWebAuthnAlgorithmsCeremoniesMFAAndACR(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		alg  int
	}{
		{"ES256", webauthn.AlgES256},
		{"EdDSA", webauthn.AlgEdDSA},
		{"RS256", webauthn.AlgRS256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, idSvc, clk, mem, cfg := configuredEnv(t, webauthn.UserVerificationRequired)
			const password = "New-Passphrase-473!"
			acc, err := idSvc.Register(ctx, identity.RegisterRequest{TenantID: "t-1", Username: "alice", Email: "alice@example.com", Password: password})
			if err != nil {
				t.Fatal(err)
			}
			auth := newTestAuth(t, tc.alg)
			regOpts, err := svc.BeginRegistration(ctx, "t-1", acc.ID, acc.Username, acc.DisplayName)
			if err != nil {
				t.Fatal(err)
			}
			cred, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV|webauthn.FlagBE, 0))
			if err != nil {
				t.Fatalf("FinishRegistration: %v", err)
			}
			if cred.Algorithm != tc.alg {
				t.Fatalf("alg = %d, want %d", cred.Algorithm, tc.alg)
			}
			// Synced Passkey login: signCount 0 -> 0 MUST succeed!
			loginOpts, err := svc.BeginLogin(ctx, "t-1")
			if err != nil {
				t.Fatal(err)
			}
			tokens, gotCred, err := svc.FinishLogin(ctx, "t-1", auth.assertResponse(t, "app.example.com", "https://app.example.com", loginOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV|webauthn.FlagBE|webauthn.FlagBS, 0), "127.0.0.1", "ua")
			if err != nil {
				t.Fatalf("FinishLogin (0->0 synced passkey): %v", err)
			}
			if tokens.AccessToken == "" || !gotCred.BackupState {
				t.Fatalf("unexpected tokens/cred: %+v", gotCred)
			}
			// MFA provider + ACRProvider
			mfaProv := webauthn.NewMFAProvider(svc)
			req, err := mfaProv.Required(ctx, identity.MFASubject{TenantID: "t-1", AccountID: acc.ID})
			if err != nil || !req {
				t.Fatalf("MFA Required = (%v, %v)", req, err)
			}
			mfaOpts, err := svc.BeginMFA(ctx, "t-1", acc.ID)
			if err != nil {
				t.Fatal(err)
			}
			mfaRaw, _ := json.Marshal(auth.assertResponse(t, "app.example.com", "https://app.example.com", mfaOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0))
			amr, err := mfaProv.Verify(ctx, identity.MFASubject{TenantID: "t-1", AccountID: acc.ID}, identity.MFAProof{Code: string(mfaRaw)})
			if err != nil || amr != secid.MethodWebAuthn {
				t.Fatalf("MFA Verify = (%q, %v)", amr, err)
			}
			acr := webauthn.NewACRProvider(svc)
			login, err := identity.NewServiceWithMFA(cfg, mfaProv)
			if err != nil {
				t.Fatal(err)
			}
			challenge, e := svc.BeginMFA(ctx, "t-1", acc.ID)
			if e != nil {
				t.Fatal(e)
			}
			proof, e := json.Marshal(auth.assertResponse(t, "app.example.com", "https://app.example.com", challenge.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0))
			if e != nil {
				t.Fatal(e)
			}
			second, e := login.Login(ctx, identity.LoginRequest{TenantID: "t-1", Identifier: "alice", Password: password, TOTPCode: string(proof)})
			if e != nil {
				t.Fatal(e)
			}
			if got, e := acr.ResolveACR(ctx, "t-1", acc.ID, second.SessionID, true); e != nil || got != webauthn.ACRLevelAAL3 {
				t.Fatal("password and WebAuthn", got, e)
			}
			noUV, e := idSvc.IssueTokensForPasskeyLogin(ctx, "t-1", acc.ID, nil, false, "", "")
			if e != nil {
				t.Fatal(e)
			}
			if ok, e := cfg.Store.(identity.SessionAuthenticationStore).HasSessionAuthentication(ctx, "t-1", noUV.SessionID, secid.MethodWebAuthn); e != nil || !ok {
				t.Fatal("lost passkey method", e)
			}
			for _, q := range [][3]string{{"t-1", acc.ID, noUV.SessionID}, {"t-2", acc.ID, tokens.SessionID}, {"t-1", "other", tokens.SessionID}} {
				if got, e := acr.ResolveACR(ctx, q[0], q[1], q[2], true); e != nil || got != "" {
					t.Fatal("wrong assurance", q, got, e)
				}
			}
			if got, err := acr.ResolveACR(ctx, "t-1", acc.ID, "unrelated", true); err != nil || got != "" {
				t.Errorf("unrelated session got %q, %v", got, err)
			}
			if got, err := acr.ResolveACR(ctx, "t-1", acc.ID, tokens.SessionID, true); err != nil || got != webauthn.ACRLevelAAL3 {
				t.Fatalf("ResolveACR = (%q, %v)", got, err)
			}
			if got, err := acr.ResolveACR(ctx, "t-1", acc.ID, tokens.SessionID, false); err != nil || got != "" {
				t.Fatalf("ResolveACR(unverified) = (%q, %v)", got, err)
			}
			if e := mem.FreezeCredential(ctx, "t-1", cred.ID, "test", clk.Now()); e != nil {
				t.Fatal(e)
			}
			if got, e := acr.ResolveACR(ctx, "t-1", acc.ID, tokens.SessionID, true); e != nil || got != "" {
				t.Fatal("frozen credential", got, e)
			}
		})
	}
}

func TestWebAuthnCloneDetectionReplayOriginAndLastFactor(t *testing.T) {
	ctx := context.Background()
	// Reject wildcard and non-HTTPS origins unless explicit localhost opt-in.
	eph, _ := cache.NewMemoryEphemeral(64, cache.WithEphemeralClock(clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))))
	st := webauthn.NewMemoryStore()
	for _, badOrig := range []string{"https://*.example.com", "http://app.example.com", "https://app.example.com/path", "http://localhost:8080"} {
		if _, err := webauthn.NewService(webauthn.Config{
			RPID: "app.example.com", AllowedOrigins: []string{badOrig}, Store: st, Challenges: eph,
		}); !errors.Is(err, webauthn.ErrOriginNotAllowed) {
			t.Fatalf("origin %q expected ErrOriginNotAllowed, got %v", badOrig, err)
		}
	}
	if _, err := webauthn.NewService(webauthn.Config{
		RPID: "localhost", AllowedOrigins: []string{"http://localhost:3000"}, AllowLocalhostHTTP: true, Store: st, Challenges: eph,
	}); err != nil {
		t.Fatalf("explicit localhost opt-in failed: %v", err)
	}

	svc, idSvc, _, mem := newTestEnv(t, webauthn.UserVerificationRequired)
	acc, err := idSvc.CreateExternalAccount(ctx, "t-1", "bob@example.com", "bob", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	auth := newTestAuth(t, webauthn.AlgES256)
	regOpts, _ := svc.BeginRegistration(ctx, "t-1", acc.ID, acc.Username, "")
	// Wrong origin rejected.
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://evil.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 1)); !errors.Is(err, webauthn.ErrOriginNotAllowed) {
		t.Fatalf("evil origin err = %v", err)
	}
	// Wrong RPID hash rejected (re-issue challenge first? origin check ran before consume, so challenge still valid!).
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "evil.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 1)); !errors.Is(err, webauthn.ErrRPIDMismatch) {
		t.Fatalf("wrong rpId err = %v", err)
	}
	// Replaying consumed challenge MUST fail.
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 1)); !errors.Is(err, webauthn.ErrChallengeInvalid) {
		t.Fatalf("replay err = %v", err)
	}
	// Valid registration with signCount = 5.
	regOpts2, _ := svc.BeginRegistration(ctx, "t-1", acc.ID, acc.Username, "")
	cred, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", regOpts2.Challenge, webauthn.FlagUP|webauthn.FlagUV, 5))
	if err != nil {
		t.Fatal(err)
	}
	// Missing UV flag rejected.
	l0, _ := svc.BeginLogin(ctx, "t-1")
	if _, _, err := svc.FinishLogin(ctx, "t-1", auth.assertResponse(t, "app.example.com", "https://app.example.com", l0.Challenge, webauthn.FlagUP, 6), "", ""); !errors.Is(err, webauthn.ErrUserVerificationRequired) {
		t.Fatalf("missing UV err = %v", err)
	}
	// Normal advancing signCount 5 -> 6 succeeds.
	l1, _ := svc.BeginLogin(ctx, "t-1")
	if _, _, err := svc.FinishLogin(ctx, "t-1", auth.assertResponse(t, "app.example.com", "https://app.example.com", l1.Challenge, webauthn.FlagUP|webauthn.FlagUV, 6), "", ""); err != nil {
		t.Fatalf("signCount 5->6 failed: %v", err)
	}
	// Last-factor protection blocks deletion of sole credential on passwordless account.
	if err := svc.DeleteCredential(ctx, "t-1", acc.ID, cred.ID, false); !errors.Is(err, webauthn.ErrLastFactorProtected) {
		t.Fatalf("last factor err = %v, want ErrLastFactorProtected", err)
	}
	// Regressing/equal signCount 6 -> 6 triggers clone freeze!
	l2, _ := svc.BeginLogin(ctx, "t-1")
	if _, _, err := svc.FinishLogin(ctx, "t-1", auth.assertResponse(t, "app.example.com", "https://app.example.com", l2.Challenge, webauthn.FlagUP|webauthn.FlagUV, 6), "", ""); !errors.Is(err, webauthn.ErrCloneDetected) {
		t.Fatalf("clone err = %v, want ErrCloneDetected", err)
	}
	got, _, _ := mem.GetCredentialByID(ctx, "t-1", cred.ID)
	if !got.Frozen || got.FrozenReason != "clone_detected" {
		t.Fatalf("credential not frozen after clone: %+v", got)
	}
	// Frozen credential blocked on further login.
	l3, _ := svc.BeginLogin(ctx, "t-1")
	if _, _, err := svc.FinishLogin(ctx, "t-1", auth.assertResponse(t, "app.example.com", "https://app.example.com", l3.Challenge, webauthn.FlagUP|webauthn.FlagUV, 99), "", ""); !errors.Is(err, webauthn.ErrCredentialFrozen) {
		t.Fatalf("frozen cred err = %v, want ErrCredentialFrozen", err)
	}
	// Admin unfreeze + rename + admin override delete.
	if err := svc.UnfreezeCredential(ctx, "t-1", cred.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.RenameCredential(ctx, "t-1", acc.ID, cred.ID, "Office YubiKey"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCredential(ctx, "t-1", acc.ID, cred.ID, true); err != nil {
		t.Fatal(err)
	}
}

func TestWebAuthnConcurrentChallengeConsumeAndSignCountRace(t *testing.T) {
	ctx := context.Background()
	svc, idSvc, _, _ := newTestEnv(t, webauthn.UserVerificationPreferred)
	acc, err := idSvc.CreateExternalAccount(ctx, "t-1", "race@example.com", "race", "Race")
	if err != nil {
		t.Fatal(err)
	}
	auth := newTestAuth(t, webauthn.AlgEdDSA)
	regOpts, _ := svc.BeginRegistration(ctx, "t-1", acc.ID, acc.Username, "")
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, "app.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 1)); err != nil {
		t.Fatal(err)
	}
	// 16 goroutines race to consume the exact same login challenge: exactly 1 succeeds!
	loginOpts, _ := svc.BeginLogin(ctx, "t-1")
	resp := auth.assertResponse(t, "app.example.com", "https://app.example.com", loginOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 2)
	const n = 16
	start := make(chan struct{})
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, _, err := svc.FinishLogin(ctx, "t-1", resp, "", ""); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 winning assertion for single challenge, got %d", wins.Load())
	}
}

func FuzzCBORCOSEAndAuthData(f *testing.F) {
	f.Add([]byte{0xa1, 0x01, 0x02})
	f.Add([]byte{0xbf, 0xff}) // indefinite length map
	f.Add(make([]byte, 37))
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = webauthn.DecodeCBORExact(data)
		_, _ = webauthn.ParseCOSEPublicKey(data)
		_, _ = webauthn.ParseAuthenticatorData(data)
		_, _ = webauthn.ParseAttestationObject(data)
	})
}

func BenchmarkWebAuthnVerifyAssertion(b *testing.B) {
	ctx := context.Background()
	svc, idSvc, _, _ := newTestEnv(b, webauthn.UserVerificationPreferred)
	acc, err := idSvc.CreateExternalAccount(ctx, "t-1", "bench@example.com", "bench", "Bench")
	if err != nil {
		b.Fatal(err)
	}
	auth := newTestAuth(b, webauthn.AlgEdDSA)
	regOpts, _ := svc.BeginRegistration(ctx, "t-1", acc.ID, acc.Username, "")
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(b, "app.example.com", "https://app.example.com", regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0)); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		opts, err := svc.BeginMFA(ctx, "t-1", acc.ID)
		if err != nil {
			b.Fatal(err)
		}
		resp := auth.assertResponse(b, "app.example.com", "https://app.example.com", opts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0)
		if _, err := svc.FinishMFA(ctx, "t-1", acc.ID, resp); err != nil {
			b.Fatal(err)
		}
	}
}
