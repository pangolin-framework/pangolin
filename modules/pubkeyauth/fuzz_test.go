package pubkeyauth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
)

func FuzzVerifyChallengeAndHTTPRequest(f *testing.F) {
	ctx := context.Background()
	store, cleanup := newSQLiteStore(&testing.T{}, 2)
	defer cleanup()

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	svc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:        store,
		Accounts:     pubkeyauth.WithoutAccountCheck(),
		MaxBodyBytes: 1024,
		Clock:        clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		f.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	aliceCtx := bindUser(&testing.T{}, "alice", "t1")
	key, err := svc.ImportKey(aliceCtx, nil, pubkeyauth.ImportKeyRequest{
		PublicKey: pub,
		Hostname:  "fuzz-host",
	})
	if err != nil {
		f.Fatal(err)
	}
	ch, err := svc.IssueChallenge(ctx, key.ID)
	if err != nil {
		f.Fatal(err)
	}
	seedReq := httptest.NewRequest(http.MethodPost, "/admin/fuzz?k=1", strings.NewReader(`{"ok":true}`))
	_ = svc.Protocol().SignHTTPRequest(seedReq, key.ID, ch.Challenge, priv)

	f.Add(
		key.ID,
		ch.Challenge,
		seedReq.Header.Get(pubkeyauth.DefaultHeaderSignature),
		"/admin/fuzz?k=1",
		`{"ok":true}`,
		false,
	)
	f.Add("", "", "", "/bad", "", true)
	f.Add(key.ID, "not-valid-b64!!!", "sig", "/x", "body", false)

	f.Fuzz(func(t *testing.T, keyID, challenge, sig, target, body string, dupHeader bool) {
		req, err := http.NewRequest(http.MethodPost, "https://fuzz.local"+target, strings.NewReader(body))
		if err != nil {
			req, _ = http.NewRequest(http.MethodPost, "https://fuzz.local/fuzz", strings.NewReader(body))
			req.URL = &url.URL{Scheme: "https", Host: "fuzz.local", Path: "/fuzz", RawPath: target}
		}
		req.Header.Set(pubkeyauth.DefaultHeaderKeyID, keyID)
		req.Header.Set(pubkeyauth.DefaultHeaderChallenge, challenge)
		req.Header.Set(pubkeyauth.DefaultHeaderSignature, sig)
		if dupHeader {
			req.Header.Add(pubkeyauth.DefaultHeaderKeyID, keyID)
		}
		_, _, _ = svc.VerifyHTTPRequest(ctx, req)
		_, _, _ = svc.VerifyChallengeRequest(ctx, req)
		_, _ = pubkeyauth.DecodePublicKey(challenge)
	})
}
