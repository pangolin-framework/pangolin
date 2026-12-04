package keyring_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/security/keyring"
)

type stubStore struct {
	activeFn        func(ctx context.Context, purpose string) (keyring.Key, error)
	getFn           func(ctx context.Context, purpose, keyID string) (keyring.Key, error)
	listFn          func(ctx context.Context, purpose string) ([]keyring.KeyMetadata, error)
	putIfNoActiveFn func(ctx context.Context, key keyring.Key) (keyring.Key, bool, error)
	rotateFn        func(ctx context.Context, next keyring.Key) error
	revokeFn        func(ctx context.Context, purpose, keyID string) error
}

func (s *stubStore) Active(ctx context.Context, purpose string) (keyring.Key, error) {
	if s.activeFn != nil {
		return s.activeFn(ctx, purpose)
	}
	return keyring.Key{}, keyring.ErrKeyNotFound
}

func (s *stubStore) Get(ctx context.Context, purpose, keyID string) (keyring.Key, error) {
	if s.getFn != nil {
		return s.getFn(ctx, purpose, keyID)
	}
	return keyring.Key{}, keyring.ErrKeyNotFound
}

func (s *stubStore) List(ctx context.Context, purpose string) ([]keyring.KeyMetadata, error) {
	if s.listFn != nil {
		return s.listFn(ctx, purpose)
	}
	return nil, nil
}

func (s *stubStore) PutIfNoActive(ctx context.Context, key keyring.Key) (keyring.Key, bool, error) {
	if s.putIfNoActiveFn != nil {
		return s.putIfNoActiveFn(ctx, key)
	}
	return key, true, nil
}

func (s *stubStore) Rotate(ctx context.Context, next keyring.Key) error {
	if s.rotateFn != nil {
		return s.rotateFn(ctx, next)
	}
	return nil
}

func (s *stubStore) Revoke(ctx context.Context, purpose, keyID string) error {
	if s.revokeFn != nil {
		return s.revokeFn(ctx, purpose, keyID)
	}
	return nil
}

func TestSecretBytesAndKeyHelpers(t *testing.T) {
	if keyring.Algorithm("UNKNOWN").Valid() {
		t.Fatalf("expected invalid algorithm")
	}
	if keyring.State("unknown").Valid() {
		t.Fatalf("expected invalid state")
	}

	empty := keyring.NewSecretBytes(nil)
	if !empty.IsEmpty() || empty.Len() != 0 || empty.Bytes() != nil {
		t.Fatalf("expected empty SecretBytes")
	}
	var nilSecret *keyring.SecretBytes
	nilSecret.Zero() // must not panic

	a := keyring.NewSecretBytes([]byte("abcd"))
	b := keyring.NewSecretBytes([]byte("abcd"))
	c := keyring.NewSecretBytes([]byte("abce"))
	d := keyring.NewSecretBytes([]byte("abc"))
	if !a.Equal(b) {
		t.Fatalf("expected equal SecretBytes")
	}
	if a.Equal(c) || a.Equal(d) {
		t.Fatalf("expected unequal SecretBytes")
	}

	loc := time.FixedZone("UTC+8", 8*3600)
	exp := time.Date(2027, 1, 2, 15, 4, 5, 0, loc)
	k := keyring.Key{
		ID:        "k_exp",
		Purpose:   "test.exp",
		Algorithm: keyring.AlgAES256GCM,
		State:     keyring.StateActive,
		CreatedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, loc),
		ExpiresAt: &exp,
		Material:  keyring.NewSecretBytes(make([]byte, 32)),
	}
	meta := k.Metadata()
	if meta.ExpiresAt == nil || !meta.ExpiresAt.Equal(exp.UTC()) {
		t.Fatalf("unexpected Metadata ExpiresAt: %v", meta.ExpiresAt)
	}
	cloned := k.Clone()
	if cloned.ExpiresAt == nil || cloned.ExpiresAt == k.ExpiresAt || !cloned.ExpiresAt.Equal(exp.UTC()) {
		t.Fatalf("expected deep-copied UTC ExpiresAt")
	}
}

func TestKeyAccessorsAndValidationErrors(t *testing.T) {
	// Revoked symmetric & asymmetric keys fail closed.
	revSym := keyring.Key{
		ID:        "k_rev_sym",
		Purpose:   "p",
		Algorithm: keyring.AlgAES256GCM,
		State:     keyring.StateRevoked,
		Material:  keyring.NewSecretBytes(make([]byte, 32)),
	}
	if _, err := revSym.SymmetricKey(); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked, got %v", err)
	}
	if err := keyring.ValidateKey(revSym); err != nil {
		t.Fatalf("expected valid revoked key to pass ValidateKey, got %v", err)
	}

	// Wrong symmetric sizes.
	shortAES := revSym
	shortAES.State = keyring.StateActive
	shortAES.Material = keyring.NewSecretBytes(make([]byte, 16))
	if _, err := shortAES.SymmetricKey(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for 16-byte AES key, got %v", err)
	}
	if err := keyring.ValidateKey(shortAES); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ValidateKey ErrInvalid for 16-byte AES key, got %v", err)
	}

	shortHS := shortAES
	shortHS.Algorithm = keyring.AlgHS256
	if _, err := shortHS.SymmetricKey(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for 16-byte HS256 key, got %v", err)
	}

	// Revoked signer & PublicKey error.
	revAsym := keyring.Key{
		ID:        "k_rev_ed",
		Purpose:   "p",
		Algorithm: keyring.AlgEd25519,
		State:     keyring.StateRevoked,
		Material:  keyring.NewSecretBytes(make([]byte, 64)),
	}
	if _, err := revAsym.Signer(); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked for Signer, got %v", err)
	}
	if _, err := revAsym.PublicKey(); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("expected ErrKeyRevoked for PublicKey, got %v", err)
	}

	// Invalid Ed25519 length.
	badEd := revAsym
	badEd.State = keyring.StateActive
	badEd.Material = keyring.NewSecretBytes([]byte("short"))
	if _, err := badEd.Signer(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad Ed25519, got %v", err)
	}
	if err := keyring.ValidateKey(badEd); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ValidateKey ErrInvalid for bad Ed25519, got %v", err)
	}

	// Invalid ES256: bad DER and wrong curve (P-384).
	badESDER := keyring.Key{ID: "es1", Purpose: "p", Algorithm: keyring.AlgES256, State: keyring.StateActive, Material: keyring.NewSecretBytes([]byte("not-der"))}
	if _, err := badESDER.Signer(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad ES256 DER, got %v", err)
	}
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa P384: %v", err)
	}
	p384DER, _ := x509.MarshalPKCS8PrivateKey(p384Key)
	wrongCurve := keyring.Key{ID: "es2", Purpose: "p", Algorithm: keyring.AlgES256, State: keyring.StateActive, Material: keyring.NewSecretBytes(p384DER)}
	if _, err := wrongCurve.Signer(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for P-384 ES256, got %v", err)
	}

	// Invalid RS256: bad DER and < 2048-bit RSA (1024-bit).
	badRSADER := keyring.Key{ID: "rs1", Purpose: "p", Algorithm: keyring.AlgRS256, State: keyring.StateActive, Material: keyring.NewSecretBytes([]byte("not-der"))}
	if _, err := badRSADER.Signer(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad RS256 DER, got %v", err)
	}
	smallRSA, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("rsa 1024: %v", err)
	}
	smallRSADER, _ := x509.MarshalPKCS8PrivateKey(smallRSA)
	weakRSA := keyring.Key{ID: "rs2", Purpose: "p", Algorithm: keyring.AlgRS256, State: keyring.StateActive, Material: keyring.NewSecretBytes(smallRSADER)}
	if _, err := weakRSA.Signer(); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for 1024-bit RS256, got %v", err)
	}

	// ValidateKey structural errors.
	badKeys := []keyring.Key{
		{ID: "", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: strings.Repeat("x", 129), Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: "k1", Purpose: " bad ", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: "k1", Purpose: "p", Algorithm: keyring.Algorithm("NOPE"), State: keyring.StateActive, Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: "k1", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.State("NOPE"), Material: keyring.NewSecretBytes(make([]byte, 32))},
		{ID: "k1", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive},
	}
	for i, bk := range badKeys {
		if err := keyring.ValidateKey(bk); !errors.Is(err, keyring.ErrInvalid) {
			t.Fatalf("case %d: expected ErrInvalid, got %v", i, err)
		}
	}

	// GenerateKey error cases and zero time.
	if _, err := keyring.GenerateKey(" bad", keyring.AlgAES256GCM, time.Time{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad purpose")
	}
	if _, err := keyring.GenerateKey("p", keyring.Algorithm("BAD"), time.Time{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad alg")
	}
	kZeroNow, err := keyring.GenerateKey("p", keyring.AlgAES256GCM, time.Time{})
	if err != nil || kZeroNow.CreatedAt.IsZero() {
		t.Fatalf("GenerateKey zero time: k=%+v err=%v", kZeroNow, err)
	}
}

func TestManagerOptionsAndErrorPaths(t *testing.T) {
	store, _ := keyring.NewMemoryStore()

	if _, err := keyring.NewManager(nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil store")
	}
	if _, err := keyring.NewManager(store, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil option")
	}
	if _, err := keyring.NewManager(store, keyring.WithClock(nil)); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil clock")
	}
	if _, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{" ": keyring.AlgAES256GCM})); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad auto-init purpose")
	}
	if _, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{"p": keyring.Algorithm("BAD")})); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad auto-init alg")
	}

	mgr, err := keyring.NewManager(store)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	// nil ctx, canceled ctx, invalid purpose/args across all Manager methods.
	if _, err := mgr.Active(nil, "p"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Active nil ctx: %v", err)
	}
	if _, err := mgr.Active(canceled, "p"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Active canceled: %v", err)
	}
	if _, err := mgr.Active(context.Background(), " bad"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Active bad purpose: %v", err)
	}

	if _, err := mgr.EnsureActive(nil, "p", keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("EnsureActive nil ctx: %v", err)
	}
	if _, err := mgr.EnsureActive(canceled, "p", keyring.AlgAES256GCM); !errors.Is(err, context.Canceled) {
		t.Fatalf("EnsureActive canceled: %v", err)
	}
	if _, err := mgr.EnsureActive(context.Background(), "", keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("EnsureActive bad purpose: %v", err)
	}
	if _, err := mgr.EnsureActive(context.Background(), "p", keyring.Algorithm("BAD")); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("EnsureActive bad alg: %v", err)
	}

	if _, err := mgr.Get(nil, "p", "k1"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Get nil ctx: %v", err)
	}
	if _, err := mgr.Get(context.Background(), "p", " "); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Get empty keyID: %v", err)
	}
	if _, err := mgr.Get(canceled, "p", "k1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get canceled: %v", err)
	}
	if _, err := mgr.Get(context.Background(), "", "k1"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Get bad purpose: %v", err)
	}
	if _, err := mgr.Get(context.Background(), "p", "missing"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Get missing: %v", err)
	}

	if _, err := mgr.List(nil, "p"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("List nil ctx: %v", err)
	}
	if _, err := mgr.List(canceled, "p"); !errors.Is(err, context.Canceled) {
		t.Fatalf("List canceled: %v", err)
	}
	if _, err := mgr.List(context.Background(), ""); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("List bad purpose: %v", err)
	}

	if _, err := mgr.Rotate(nil, "p", keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate nil ctx: %v", err)
	}
	if _, err := mgr.Rotate(canceled, "p", keyring.AlgAES256GCM); !errors.Is(err, context.Canceled) {
		t.Fatalf("Rotate canceled: %v", err)
	}
	if _, err := mgr.Rotate(context.Background(), "", keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate bad purpose: %v", err)
	}

	if err := mgr.Revoke(nil, "p", "k1"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Revoke nil ctx: %v", err)
	}
	if err := mgr.Revoke(context.Background(), "p", " "); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Revoke empty keyID: %v", err)
	}
	if err := mgr.Revoke(canceled, "p", "k1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Revoke canceled: %v", err)
	}
	if err := mgr.Revoke(context.Background(), "", "k1"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Revoke bad purpose: %v", err)
	}
	if err := mgr.Revoke(context.Background(), "p", "missing"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Revoke missing: %v", err)
	}

	// Stub store returning revoked active key or unexpected errors.
	boom := errors.New("backend failure")
	revStub := &stubStore{
		activeFn: func(context.Context, string) (keyring.Key, error) {
			return keyring.Key{ID: "r1", Purpose: "p", State: keyring.StateRevoked}, nil
		},
	}
	revMgr, _ := keyring.NewManager(revStub)
	if _, err := revMgr.Active(context.Background(), "p"); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("Active revoked key: %v", err)
	}
	if _, err := revMgr.EnsureActive(context.Background(), "p", keyring.AlgAES256GCM); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("EnsureActive revoked key: %v", err)
	}

	errStub := &stubStore{
		activeFn: func(context.Context, string) (keyring.Key, error) { return keyring.Key{}, boom },
	}
	errMgr, _ := keyring.NewManager(errStub)
	if _, err := errMgr.EnsureActive(context.Background(), "p", keyring.AlgAES256GCM); !errors.Is(err, boom) {
		t.Fatalf("EnsureActive backend err: %v", err)
	}
	putErrStub := &stubStore{
		putIfNoActiveFn: func(context.Context, keyring.Key) (keyring.Key, bool, error) { return keyring.Key{}, false, boom },
	}
	putErrMgr, _ := keyring.NewManager(putErrStub)
	if _, err := putErrMgr.EnsureActive(context.Background(), "p", keyring.AlgAES256GCM); !errors.Is(err, boom) {
		t.Fatalf("EnsureActive PutIfNoActive err: %v", err)
	}
}

func TestEncryptorsEdgeCasesAndStaticEncryptor(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	if _, err := keyring.NewAESGCMEncryptor(nil, true); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil keyring")
	}
	var nilEnc *keyring.AESGCMEncryptor
	if _, err := nilEnc.Encrypt(ctx, "p", []byte("hi"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("nil Encrypt: %v", err)
	}
	if _, err := nilEnc.Decrypt(ctx, "p", []byte("pgk1:a.b.c"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("nil Decrypt: %v", err)
	}

	store, _ := keyring.NewMemoryStore()
	mgr, _ := keyring.NewManager(store)
	noAuto, _ := keyring.NewAESGCMEncryptor(mgr, false)

	if _, err := noAuto.Encrypt(nil, "p", []byte("hi"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Encrypt nil ctx: %v", err)
	}
	if _, err := noAuto.Encrypt(canceled, "p", []byte("hi"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Encrypt canceled: %v", err)
	}
	if _, err := noAuto.Encrypt(ctx, "p", []byte("hi"), nil); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Encrypt autoInit=false missing key: %v", err)
	}
	// Put an active AES key and encrypt with autoInit=false.
	k, _ := keyring.GenerateKey("p", keyring.AlgAES256GCM, time.Now().UTC())
	_, _, _ = store.PutIfNoActive(ctx, k)
	ct, err := noAuto.Encrypt(ctx, "p", []byte("payload"), []byte("aad"))
	if err != nil {
		t.Fatalf("Encrypt autoInit=false: %v", err)
	}
	pt, err := noAuto.Decrypt(ctx, "p", ct, []byte("aad"))
	if err != nil || !bytes.Equal(pt, []byte("payload")) {
		t.Fatalf("Decrypt autoInit=false: pt=%q err=%v", pt, err)
	}

	// Non-symmetric key under purpose fails sealAESGCM and openAESGCM.
	edKey, _ := keyring.GenerateKey("p.ed", keyring.AlgEd25519, time.Now().UTC())
	_, _, _ = store.PutIfNoActive(ctx, edKey)
	if _, err := noAuto.Encrypt(ctx, "p.ed", []byte("x"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid sealing with Ed25519 key, got %v", err)
	}
	fakeEnv := []byte("pgk1:" +
		base64.RawURLEncoding.EncodeToString([]byte(edKey.ID)) + "." +
		base64.RawURLEncoding.EncodeToString(make([]byte, 12)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sealed-bytes-here")))
	if _, err := noAuto.Decrypt(ctx, "p.ed", fakeEnv, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid opening with Ed25519 key, got %v", err)
	}

	// Wrong nonce length fails openAESGCM.
	badNonceEnv := []byte("pgk1:" +
		base64.RawURLEncoding.EncodeToString([]byte(k.ID)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("short")) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sealed-bytes-here")))
	if _, err := noAuto.Decrypt(ctx, "p", badNonceEnv, nil); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for wrong nonce size, got %v", err)
	}

	// Malformed envelopes across parseEnvelope branches.
	for _, bad := range [][]byte{
		[]byte("no-prefix"),
		[]byte("pgk1:onlytwo.parts"),
		[]byte("pgk1:!!!.a.b"),
		[]byte("pgk1:.a.b"),
		[]byte("pgk1:YQ.!!!.b"),
		[]byte("pgk1:YQ..b"),
		[]byte("pgk1:YQ.YQ.!!!"),
		[]byte("pgk1:YQ.YQ."),
	} {
		if _, err := noAuto.Decrypt(ctx, "p", bad, nil); !errors.Is(err, keyring.ErrDecryptFailed) {
			t.Fatalf("expected ErrDecryptFailed for %q, got %v", bad, err)
		}
	}

	// Decrypt with nil ctx, canceled ctx, and non-notfound backend error.
	if _, err := noAuto.Decrypt(nil, "p", ct, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Decrypt nil ctx: %v", err)
	}
	if _, err := noAuto.Decrypt(canceled, "p", ct, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Decrypt canceled: %v", err)
	}
	boom := errors.New("db down")
	errRing, _ := keyring.NewManager(&stubStore{
		getFn: func(context.Context, string, string) (keyring.Key, error) { return keyring.Key{}, boom },
	})
	errEnc, _ := keyring.NewAESGCMEncryptor(errRing, false)
	if _, err := errEnc.Decrypt(ctx, "p", ct, nil); !errors.Is(err, boom) {
		t.Fatalf("expected backend error passthrough, got %v", err)
	}

	// StaticEncryptor tests.
	if _, err := keyring.StaticEncryptor("", make([]byte, 32)); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty keyID")
	}
	if _, err := keyring.StaticEncryptor("kek-1", make([]byte, 16)); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for short KEK")
	}
	rawKEK := make([]byte, 32)
	_, _ = rand.Read(rawKEK)
	sEnc, err := keyring.StaticEncryptor("kek-1", rawKEK)
	if err != nil {
		t.Fatalf("StaticEncryptor: %v", err)
	}
	if _, err := sEnc.Encrypt(nil, "wrap", []byte("data"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("static Encrypt nil ctx: %v", err)
	}
	if _, err := sEnc.Encrypt(canceled, "wrap", []byte("data"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("static Encrypt canceled: %v", err)
	}
	if _, err := sEnc.Encrypt(ctx, " ", []byte("data"), nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("static Encrypt bad purpose: %v", err)
	}
	wrapped, err := sEnc.Encrypt(ctx, "wrap", []byte("secret-dek"), []byte("kid:k1"))
	if err != nil {
		t.Fatalf("static Encrypt: %v", err)
	}
	unwrapped, err := sEnc.Decrypt(ctx, "wrap", wrapped, []byte("kid:k1"))
	if err != nil || !bytes.Equal(unwrapped, []byte("secret-dek")) {
		t.Fatalf("static Decrypt: %q err=%v", unwrapped, err)
	}
	if _, err := sEnc.Decrypt(nil, "wrap", wrapped, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("static Decrypt nil ctx: %v", err)
	}
	if _, err := sEnc.Decrypt(canceled, "wrap", wrapped, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("static Decrypt canceled: %v", err)
	}
	if _, err := sEnc.Decrypt(ctx, "", wrapped, nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("static Decrypt bad purpose: %v", err)
	}
	if _, err := sEnc.Decrypt(ctx, "wrap", []byte("bad"), nil); !errors.Is(err, keyring.ErrDecryptFailed) {
		t.Fatalf("static Decrypt bad envelope: %v", err)
	}
	// Wrong kid for static encryptor.
	otherEnc, _ := keyring.StaticEncryptor("kek-2", rawKEK)
	if _, err := otherEnc.Decrypt(ctx, "wrap", wrapped, []byte("kid:k1")); !errors.Is(err, keyring.ErrDecryptFailed) || !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected ErrDecryptFailed+ErrKeyNotFound for wrong static kid, got %v", err)
	}
}

func TestMemoryStoreStaticStoreAndConfigLoadingEdgeCases(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	k1 := keyring.Key{ID: "k_b", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateActive, CreatedAt: now, Material: keyring.NewSecretBytes(make([]byte, 32))}
	k2 := keyring.Key{ID: "k_a", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateRetiring, CreatedAt: now, Material: keyring.NewSecretBytes(make([]byte, 32))}
	k1Dup := k1
	k1Dup.State = keyring.StateRetiring
	kActive2 := k2
	kActive2.State = keyring.StateActive

	if _, err := keyring.NewMemoryStore(keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid initial key")
	}
	if _, err := keyring.NewMemoryStore(k1, k1Dup); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate initial key")
	}
	if _, err := keyring.NewMemoryStore(k1, kActive2); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for multiple active keys")
	}

	ms, err := keyring.NewMemoryStore(k1, k2)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	// List tie-breaker on equal CreatedAt sorts by ID ascending.
	list, err := ms.List(ctx, "p")
	if err != nil || len(list) != 2 || list[0].ID != "k_a" || list[1].ID != "k_b" {
		t.Fatalf("unexpected List tie-break order: %+v err=%v", list, err)
	}

	// Context validation on MemoryStore methods.
	if _, err := ms.Active(nil, "p"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Active nil ctx")
	}
	if _, err := ms.Active(canceled, "p"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Active canceled")
	}
	if _, err := ms.Get(nil, "p", "k_a"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Get nil ctx")
	}
	if _, err := ms.Get(canceled, "p", "k_a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get canceled")
	}
	if _, err := ms.List(nil, "p"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("List nil ctx")
	}
	if _, err := ms.List(canceled, "p"); !errors.Is(err, context.Canceled) {
		t.Fatalf("List canceled")
	}
	if _, _, err := ms.PutIfNoActive(nil, k1); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive nil ctx")
	}
	if _, _, err := ms.PutIfNoActive(canceled, k1); !errors.Is(err, context.Canceled) {
		t.Fatalf("PutIfNoActive canceled")
	}
	if _, _, err := ms.PutIfNoActive(ctx, keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive invalid key")
	}
	if _, _, err := ms.PutIfNoActive(ctx, k2); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive non-active key")
	}
	// Revoke active key k_b, then try PutIfNoActive with duplicate ID k_a.
	if err := ms.Revoke(ctx, "p", "k_b"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	dupActive := k2
	dupActive.State = keyring.StateActive
	if _, _, err := ms.PutIfNoActive(ctx, dupActive); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("PutIfNoActive duplicate ID: %v", err)
	}

	if err := ms.Rotate(nil, k1); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate nil ctx")
	}
	if err := ms.Rotate(canceled, k1); !errors.Is(err, context.Canceled) {
		t.Fatalf("Rotate canceled")
	}
	if err := ms.Rotate(ctx, keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate invalid key")
	}
	if err := ms.Rotate(ctx, k2); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate non-active key")
	}
	if err := ms.Rotate(ctx, dupActive); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Rotate duplicate ID")
	}

	if err := ms.Revoke(nil, "p", "k_a"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("Revoke nil ctx")
	}
	if err := ms.Revoke(canceled, "p", "k_a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Revoke canceled")
	}
	if err := ms.Revoke(ctx, "p", "nope"); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("Revoke missing")
	}

	// StaticStore Get, List, PutIfNoActive, and invalid NewStaticStore.
	if _, err := keyring.NewStaticStore(keyring.Key{}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("NewStaticStore invalid key")
	}
	ss, err := keyring.NewStaticStore(k1, k2)
	if err != nil {
		t.Fatalf("NewStaticStore: %v", err)
	}
	got, err := ss.Get(ctx, "p", "k_a")
	if err != nil || got.ID != "k_a" {
		t.Fatalf("StaticStore.Get: %+v err=%v", got, err)
	}
	sList, err := ss.List(ctx, "p")
	if err != nil || len(sList) != 2 {
		t.Fatalf("StaticStore.List: %+v err=%v", sList, err)
	}
	existing, created, err := ss.PutIfNoActive(ctx, k1)
	if err != nil || created || existing.ID != "k_b" {
		t.Fatalf("StaticStore.PutIfNoActive existing: id=%q created=%v err=%v", existing.ID, created, err)
	}

	// LoadStaticStoreFromConfig errors & defaults.
	if _, err := keyring.LoadStaticStoreFromConfig(nil); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil config.Reader")
	}
	if _, err := keyring.LoadStaticStoreFromConfig(mapConfig{}, keyring.ConfigKeySpec{ConfigKey: "missing", Purpose: "p", Algorithm: keyring.AlgAES256GCM}); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound for missing config key")
	}
	if _, err := keyring.LoadStaticStoreFromConfig(mapConfig{"k": "hex:zzzz"}, keyring.ConfigKeySpec{ConfigKey: "k", Purpose: "p", Algorithm: keyring.AlgAES256GCM}); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad hex")
	}
	raw32 := make([]byte, 32)
	for i := range raw32 {
		raw32[i] = byte(i + 1)
	}
	// Empty KeyID defaults to ConfigKey, standard padded base64 decoding works.
	ssCfg, err := keyring.LoadStaticStoreFromConfig(
		mapConfig{"cfg.key.1": base64.StdEncoding.EncodeToString(raw32)},
		keyring.ConfigKeySpec{ConfigKey: "cfg.key.1", Purpose: "p", Algorithm: keyring.AlgAES256GCM, State: keyring.StateRetiring},
	)
	if err != nil {
		t.Fatalf("LoadStaticStoreFromConfig default kid: %v", err)
	}
	cfgKey, err := ssCfg.Get(ctx, "p", "cfg.key.1")
	if err != nil || cfgKey.State != keyring.StateRetiring {
		t.Fatalf("expected default kid and retiring state, got %+v err=%v", cfgKey, err)
	}

	// DecodeKeyMaterial errors & encodings.
	if _, err := keyring.DecodeKeyMaterial("   "); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty DecodeKeyMaterial")
	}
	if _, err := keyring.DecodeKeyMaterial("hex:"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty hex")
	}
	if _, err := keyring.DecodeKeyMaterial("!!!not-base64!!!"); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad base64")
	}
}
