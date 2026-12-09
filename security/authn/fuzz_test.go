package authn

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func FuzzKeyRingJWTParseAndVerify(f *testing.F) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	store, err := keyring.NewMemoryStore()
	if err != nil {
		f.Fatal(err)
	}
	mgr, err := keyring.NewManager(store,
		keyring.WithClock(clock.NewFake(now)),
		keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}),
	)
	if err != nil {
		f.Fatal(err)
	}
	svc, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{
		Issuer:   "https://auth.pangolin.local",
		Audience: "pangolin-api",
		Clock:    clock.NewFake(now),
	})
	if err != nil {
		f.Fatal(err)
	}
	ctx := context.Background()
	validHS, err := svc.Sign(ctx, TokenClaims{Subject: "u-fuzz", TenantID: "t1"})
	if err != nil {
		f.Fatal(err)
	}
	_, _ = mgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	validEd, err := svc.Sign(ctx, TokenClaims{Subject: "u-ed", TenantID: "t1"})
	if err != nil {
		f.Fatal(err)
	}
	_, _ = mgr.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgES256)
	validES, err := svc.Sign(ctx, TokenClaims{Subject: "u-es", TenantID: "t1"})
	if err != nil {
		f.Fatal(err)
	}

	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"k1"}`))
	f.Add(validHS)
	f.Add(validEd)
	f.Add(validES)
	f.Add("")
	f.Add("a.b")
	f.Add("a.b.c.d")
	f.Add(noneHdr + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://auth.pangolin.local","aud":"pangolin-api","sub":"u","tenant_id":"t1","exp":9999999999}`)) + ".")
	f.Add(strings.Repeat("x", 20000))

	f.Fuzz(func(t *testing.T, token string) {
		claims, err := svc.ParseAndVerify(ctx, token)
		if err != nil {
			return
		}
		// Any accepted token MUST satisfy strict issuer/subject/tenant invariants.
		if claims.Issuer != "https://auth.pangolin.local" || claims.Subject == "" || claims.TenantID == "" {
			t.Fatalf("accepted invalid claims: %+v", claims)
		}
	})
}
