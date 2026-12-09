package authn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type errBodyReader struct{}

func (errBodyReader) Read([]byte) (int, error) { return 0, errors.New("body read error") }
func (errBodyReader) Close() error             { return nil }

func makeSignedRawJWT(t *testing.T, key keyring.Key, headerJSON, claimsJSON []byte) string {
	t.Helper()
	input := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sig, err := signJWTInput(key, []byte(input))
	if err != nil {
		t.Fatalf("signJWTInput: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestKeyRingJWTConfigSignVerifyAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	store, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := keyring.NewManager(store, keyring.WithClock(clock.NewFake(now)))
	if err != nil {
		t.Fatal(err)
	}

	// Constructor error & default cases.
	if _, err := NewKeyRingJWT(nil, KeyRingJWTConfig{Issuer: "iss", Audience: "aud"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("nil keyring expected ErrInvalid, got %v", err)
	}
	if _, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{Issuer: "", Audience: "aud"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("empty issuer expected ErrInvalid, got %v", err)
	}
	if _, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{Issuer: "iss", Audience: "aud", ClockSkew: -time.Second}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("negative skew expected ErrInvalid, got %v", err)
	}
	// Default AccessTTL, Purpose, and Clock.
	defaultSvc, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{Issuer: "https://iss.local/", Audience: "api"})
	if err != nil {
		t.Fatalf("NewKeyRingJWT defaults: %v", err)
	}
	if defaultSvc.cfg.Purpose != keyring.PurposeJWTSigning || defaultSvc.cfg.AccessTTL != 15*time.Minute || defaultSvc.cfg.Clock == nil {
		t.Fatalf("unexpected defaults: %+v", defaultSvc.cfg)
	}
	if defaultSvc.cfg.Clock.Now().IsZero() {
		t.Fatalf("default clock returned zero time")
	}

	// Nil receiver checks.
	var nilSvc *KeyRingJWT
	if _, err := nilSvc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("nilSvc.Sign: %v", err)
	}
	if _, err := nilSvc.ParseAndVerify(ctx, "a.b.c"); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("nilSvc.ParseAndVerify: %v", err)
	}
	if _, err := nilSvc.AuthenticateCredential(ctx, identity.Credential{Kind: identity.BearerKind, Value: "x"}); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("nilSvc.AuthenticateCredential: %v", err)
	}

	// Sign validation & missing active key & unsupported algorithm key.
	if _, err := defaultSvc.Sign(nil, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Sign nil ctx")
	}
	if _, err := defaultSvc.Sign(canceled, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sign canceled")
	}
	if _, err := defaultSvc.Sign(ctx, TokenClaims{Subject: "", TenantID: "t1"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Sign empty sub")
	}
	if _, err := defaultSvc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Sign missing key: %v", err)
	}

	// Put AES key under jwt purpose -> Sign fails with ErrInvalid via signJWTInput.
	aesKey, _ := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgAES256GCM, now)
	_, _, _ = store.PutIfNoActive(ctx, aesKey)
	if _, err := defaultSvc.Sign(ctx, TokenClaims{Subject: "u1", TenantID: "t1"}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Sign with AES key: %v", err)
	}

	// Rotate to HS256 key for ParseAndVerify edge cases.
	hsKey, err := mgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgHS256)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{
		Issuer:    "https://iss.local",
		Audience:  "api",
		ClockSkew: 5 * time.Second,
		Clock:     clock.NewFake(now),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify wrong credential kind.
	if _, err := svc.Verify(ctx, identity.Credential{Kind: "basic", Value: "abc"}); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("Verify non-bearer: %v", err)
	}

	// ParseAndVerify structural & claim failure cases.
	hdrValid, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": hsKey.ID})
	hdrNone, _ := json.Marshal(map[string]string{"alg": "none", "kid": hsKey.ID})
	hdrWrongAlg, _ := json.Marshal(map[string]string{"alg": "EdDSA", "kid": hsKey.ID})
	hdrMissingKid, _ := json.Marshal(map[string]string{"alg": "HS256"})

	badTokens := []struct {
		name string
		tok  string
	}{
		{"empty", ""},
		{"oversize", strings.Repeat("a", identity.MaxCredentialBytes+1)},
		{"two_parts", "a.b"},
		{"bad_hdr_b64", "!!!.b.c"},
		{"missing_kid", base64.RawURLEncoding.EncodeToString(hdrMissingKid) + ".e30.c"},
		{"unsupported_alg", base64.RawURLEncoding.EncodeToString(hdrNone) + ".e30.c"},
		{"alg_mismatch", base64.RawURLEncoding.EncodeToString(hdrWrongAlg) + ".e30.c"},
		{"bad_sig_b64", base64.RawURLEncoding.EncodeToString(hdrValid) + ".e30.!!!"},
		{"bad_claims_json", makeSignedRawJWT(t, hsKey, hdrValid, []byte("{bad-json"))},
		{"bad_aud_type", makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://iss.local","aud":123,"sub":"u1","tenant_id":"t1","exp":9999999999}`))},
		{"wrong_iss", makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://other","aud":"api","sub":"u1","tenant_id":"t1","exp":9999999999}`))},
		{"wrong_aud", makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://iss.local","aud":"other","sub":"u1","tenant_id":"t1","exp":9999999999}`))},
		{"expired", makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://iss.local","aud":"api","sub":"u1","tenant_id":"t1","exp":1}`))},
		{"future_nbf", makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://iss.local","aud":"api","sub":"u1","tenant_id":"t1","nbf":9999999999,"exp":9999999999}`))},
	}
	for _, tc := range badTokens {
		if _, err := svc.ParseAndVerify(ctx, tc.tok); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("ParseAndVerify(%s): expected ErrUnauthenticated, got %v", tc.name, err)
		}
	}
	if _, err := svc.ParseAndVerify(canceled, "a.b.c"); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("ParseAndVerify canceled: %v", err)
	}

	// Single string audience and empty pk (defaults to user) succeeds.
	singleAudTok := makeSignedRawJWT(t, hsKey, hdrValid, []byte(`{"iss":"https://iss.local","aud":"api","sub":"u1","tenant_id":"t1","exp":9999999999}`))
	parsed, err := svc.ParseAndVerify(ctx, singleAudTok)
	if err != nil || parsed.PrincipalKind != identity.PrincipalUser || len(parsed.Audience) != 1 || parsed.Audience[0] != "api" {
		t.Fatalf("ParseAndVerify single aud: %+v err=%v", parsed, err)
	}

	// Context canceled inside AccountChecker causes ParseAndVerify to reject.
	ctxCancel, cancelFn := context.WithCancel(ctx)
	cancelSvc, _ := NewKeyRingJWT(mgr, KeyRingJWTConfig{
		Issuer:   "https://iss.local",
		Audience: "api",
		Clock:    clock.NewFake(now),
		AccountChecker: func(context.Context, TokenClaims) error {
			cancelFn()
			return nil
		},
	})
	if _, err := cancelSvc.ParseAndVerify(ctxCancel, singleAudTok); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated when ctx canceled in AccountChecker, got %v", err)
	}
}

func TestSignAndVerifyJWTInputErrorBranches(t *testing.T) {
	badKeys := []keyring.Key{
		{ID: "k1", Algorithm: keyring.AlgHS256, State: keyring.StateRevoked, Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: "k2", Algorithm: keyring.AlgEd25519, State: keyring.StateRevoked, Material: keyring.NewSecretBytes(make([]byte, 64))},
		{ID: "k3", Algorithm: keyring.AlgES256, State: keyring.StateRevoked, Material: keyring.NewSecretBytes([]byte("bad"))},
		{ID: "k4", Algorithm: keyring.AlgRS256, State: keyring.StateRevoked, Material: keyring.NewSecretBytes([]byte("bad"))},
		{ID: "k5", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, Material: keyring.NewSecretBytes(make([]byte, 32))},
	}
	for _, k := range badKeys {
		if _, err := signJWTInput(k, []byte("abc")); err == nil {
			t.Fatalf("signJWTInput(%s) expected error", k.Algorithm)
		}
		if err := verifyJWTInput(k, []byte("abc"), []byte("sig")); err == nil {
			t.Fatalf("verifyJWTInput(%s) expected error", k.Algorithm)
		}
	}

	// ES256 short signature length rejected.
	esKey, _ := keyring.GenerateKey("p", keyring.AlgES256, time.Now().UTC())
	if err := verifyJWTInput(esKey, []byte("abc"), []byte("too-short")); err == nil {
		t.Fatalf("expected ES256 short sig error")
	}
	// Ed25519 short signature length rejected.
	edKey, _ := keyring.GenerateKey("p", keyring.AlgEd25519, time.Now().UTC())
	if err := verifyJWTInput(edKey, []byte("abc"), []byte("too-short")); err == nil {
		t.Fatalf("expected Ed25519 short sig error")
	}
}

func TestValidatorExtraBranches(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	// fetchKeys with invalid URL.
	badURLClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"keys":[]}`))}, nil
	})}
	vBadURL := NewValidator("https://iss.local", "api", "://invalid-url", badURLClient)
	if _, err := vBadURL.fetchKeys(ctx); !errors.Is(err, errJWKSFetch) {
		t.Fatalf("fetchKeys invalid URL: %v", err)
	}

	// fetchKeys with body read error.
	errBodyClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: errBodyReader{}}, nil
	})}
	vErrBody := NewValidator("https://iss.local", "api", "https://jwks.local/keys", errBodyClient)
	if _, err := vErrBody.fetchKeys(ctx); err == nil {
		t.Fatalf("fetchKeys body read error expected error")
	}

	// refreshKeys with pre-canceled ctx returns false without network.
	if vErrBody.refreshKeys(canceled) {
		t.Fatalf("refreshKeys with canceled ctx must return false")
	}

	// Verify with invalid audience JSON, bad signature base64, wrong cred kind, nil ctx, and canceled ctx.
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"k1"}`))
	badAudClaims := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://iss.local","aud":123,"sub":"u1","tenant_id":"t1","exp":9999999999}`))
	goodClaims := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://iss.local","aud":["api"],"sub":"u1","tenant_id":"t1","exp":9999999999}`))
	for name, cred := range map[string]identity.Credential{
		"non_bearer":  {Kind: "basic", Value: "a.b.c"},
		"bad_aud":     {Kind: identity.BearerKind, Value: hdr + "." + badAudClaims + ".AAAA"},
		"bad_sig_b64": {Kind: identity.BearerKind, Value: hdr + "." + goodClaims + ".!!!"},
	} {
		if _, err := vErrBody.Verify(ctx, cred); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("Verify(%s): expected ErrUnauthenticated, got %v", name, err)
		}
	}
	if _, err := vErrBody.Verify(canceled, identity.Credential{Kind: identity.BearerKind, Value: hdr + "." + goodClaims + ".AAAA"}); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("Verify canceled expected ErrUnauthenticated")
	}

	// Nil-receiver SetClock is a safe no-op, and KeyPolicy.Clock wires deterministic clock directly.
	var nilValidator *Validator
	nilValidator.SetClock(clock.NewSentinelFake())
	fake := clock.NewSentinelFake()
	vClk := NewValidatorWithPolicy("https://iss.local", "api", "https://jwks.local/keys", errBodyClient, KeyPolicy{Clock: fake})
	if !vClk.now().Equal(clock.SentinelTime) {
		t.Fatalf("KeyPolicy.Clock now = %v, want %v", vClk.now(), clock.SentinelTime)
	}
}
