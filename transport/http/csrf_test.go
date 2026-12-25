package http_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

type memKeyStore struct {
	mu   sync.Mutex
	keys map[string]keyring.Key
}

func newMemKeyStore() *memKeyStore { return &memKeyStore{keys: map[string]keyring.Key{}} }

func (s *memKeyStore) Active(_ context.Context, purpose string) (keyring.Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.keys {
		if k.Purpose == purpose && k.State == keyring.StateActive {
			return k, nil
		}
	}
	return keyring.Key{}, keyring.ErrKeyNotFound
}

func (s *memKeyStore) Get(_ context.Context, purpose, keyID string) (keyring.Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[purpose+"\x00"+keyID]
	if !ok {
		return keyring.Key{}, keyring.ErrKeyNotFound
	}
	return k, nil
}

func (s *memKeyStore) List(_ context.Context, purpose string) ([]keyring.KeyMetadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []keyring.KeyMetadata
	for _, k := range s.keys {
		if k.Purpose == purpose {
			out = append(out, k.Metadata())
		}
	}
	return out, nil
}

func (s *memKeyStore) PutIfNoActive(_ context.Context, key keyring.Key) (keyring.Key, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.keys {
		if k.Purpose == key.Purpose && k.State == keyring.StateActive {
			return k, false, nil
		}
	}
	s.keys[key.Purpose+"\x00"+key.ID] = key
	return key, true, nil
}

func (s *memKeyStore) Rotate(_ context.Context, next keyring.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, k := range s.keys {
		if k.Purpose == next.Purpose && k.State == keyring.StateActive {
			k.State = keyring.StateRetiring
			s.keys[id] = k
		}
	}
	s.keys[next.Purpose+"\x00"+next.ID] = next
	return nil
}

func (s *memKeyStore) Revoke(_ context.Context, purpose, keyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := purpose + "\x00" + keyID
	k, ok := s.keys[id]
	if !ok {
		return keyring.ErrKeyNotFound
	}
	k.State = keyring.StateRevoked
	s.keys[id] = k
	return nil
}

func newTestKeyRing(t *testing.T) keyring.KeyRing {
	t.Helper()
	clk := clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	mgr, err := keyring.NewManager(newMemKeyStore(), keyring.WithClock(clk))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := mgr.EnsureActive(t.Context(), keyring.PurposeRequestSigning, keyring.AlgHS256); err != nil {
		t.Fatalf("EnsureActive: %v", err)
	}
	return mgr
}

func TestCSRFProtectorRotationAndChecks(t *testing.T) {
	ring := newTestKeyRing(t)
	if _, err := phttp.NewCSRFProtector(phttp.CSRFConfig{}); err == nil {
		t.Fatal("expected error for nil KeyRing")
	}
	if _, err := phttp.NewCSRFProtector(phttp.CSRFConfig{KeyRing: ring, AllowedOrigins: []string{"bad"}}); err == nil {
		t.Fatal("expected error for bad AllowedOrigins")
	}

	p, err := phttp.NewCSRFProtector(phttp.CSRFConfig{
		KeyRing:        ring,
		AllowedOrigins: []string{"https://app.example.com"},
	})
	if err != nil {
		t.Fatalf("NewCSRFProtector: %v", err)
	}
	tok, err := p.Token(t.Context(), "sess-1")
	if err != nil {
		t.Fatalf("Token: %v", err)
	}

	// Valid header token + matching Origin.
	req := httptest.NewRequest(http.MethodPost, "https://app.example.com/submit", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-CSRF-Token", tok)
	if err := p.Verify(req, "sess-1"); err != nil {
		t.Fatalf("expected valid CSRF, got %v", err)
	}

	// Wrong session fails.
	if err := p.Verify(req, "sess-2"); !errors.Is(err, phttp.ErrCSRFRejected) {
		t.Fatalf("expected ErrCSRFRejected for wrong session, got %v", err)
	}

	// Form field token succeeds AND preserves r.Body.
	formBody := "_csrf=" + tok + "&title=book"
	formReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/submit", strings.NewReader(formBody))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formReq.Header.Set("Referer", "https://app.example.com/page")
	if err := p.Verify(formReq, "sess-1"); err != nil {
		t.Fatalf("expected valid form CSRF, got %v", err)
	}
	restored, err := io.ReadAll(formReq.Body)
	if err != nil || string(restored) != formBody {
		t.Fatalf("body not restored: err=%v body=%q", err, string(restored))
	}

	// Cross-site Sec-Fetch-Site fails.
	crossReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/submit", nil)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossReq.Header.Set("X-CSRF-Token", tok)
	if err := p.Verify(crossReq, "sess-1"); !errors.Is(err, phttp.ErrCSRFRejected) {
		t.Fatalf("expected cross-site rejected, got %v", err)
	}

	// Mismatched Origin fails.
	evilReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/submit", nil)
	evilReq.Header.Set("Origin", "https://evil.example.com")
	evilReq.Header.Set("X-CSRF-Token", tok)
	if err := p.Verify(evilReq, "sess-1"); !errors.Is(err, phttp.ErrCSRFRejected) {
		t.Fatalf("expected evil origin rejected, got %v", err)
	}

	// Key rotation keeps old retiring key valid, revoking it rejects.
	kid, _, _ := strings.Cut(tok, ".")
	if _, err := ring.Rotate(t.Context(), keyring.PurposeRequestSigning, keyring.AlgHS256); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if err := p.Verify(req, "sess-1"); err != nil {
		t.Fatalf("expected retiring key valid, got %v", err)
	}
	if err := ring.Revoke(t.Context(), keyring.PurposeRequestSigning, kid); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if err := p.Verify(req, "sess-1"); !errors.Is(err, phttp.ErrCSRFRejected) {
		t.Fatalf("expected revoked key rejected, got %v", err)
	}

	// SessionCSRFCredentials integration.
	ext := phttp.SessionCSRFCredentials("sid", p)
	tok2, err := p.Token(t.Context(), "s-ok")
	if err != nil {
		t.Fatalf("Token 2: %v", err)
	}
	safeReq := httptest.NewRequest(http.MethodGet, "https://app.example.com/x", nil)
	safeReq.AddCookie(&http.Cookie{Name: "sid", Value: "s-ok"})
	if cred, ok, err := ext(safeReq); err != nil || !ok || cred.Value != "s-ok" {
		t.Fatalf("safe cookie ext: cred=%+v ok=%v err=%v", cred, ok, err)
	}
	unsafeReq := httptest.NewRequest(http.MethodPost, "https://app.example.com/x", nil)
	unsafeReq.AddCookie(&http.Cookie{Name: "sid", Value: "s-ok"})
	unsafeReq.Header.Set("Origin", "https://app.example.com")
	if _, _, err := ext(unsafeReq); !errors.Is(err, phttp.ErrCSRFRejected) {
		t.Fatalf("expected missing token rejected, got %v", err)
	}
	unsafeReq.Header.Set("X-CSRF-Token", tok2)
	if cred, ok, err := ext(unsafeReq); err != nil || !ok || cred.Value != "s-ok" {
		t.Fatalf("unsafe cookie with CSRF: cred=%+v ok=%v err=%v", cred, ok, err)
	}

	// Nil protector fails closed on unsafe method.
	nilExt := phttp.SessionCSRFCredentials("sid", nil)
	if _, _, err := nilExt(unsafeReq); !errors.Is(err, phttp.ErrCookieUnsafeMethod) {
		t.Fatalf("expected ErrCookieUnsafeMethod for nil protector, got %v", err)
	}
}
