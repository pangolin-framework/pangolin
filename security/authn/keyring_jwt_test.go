package authn

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestKeyRingJWTAllAlgorithmsRotationRevocationAndImpersonation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

	for _, alg := range []keyring.Algorithm{keyring.AlgHS256, keyring.AlgEd25519, keyring.AlgES256, keyring.AlgRS256} {
		t.Run(string(alg), func(t *testing.T) {
			store, err := keyring.NewMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			mgr, err := keyring.NewManager(store,
				keyring.WithClock(clock.NewFake(now)),
				keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: alg}),
			)
			if err != nil {
				t.Fatal(err)
			}
			var blocked bool
			jwtSvc, err := NewKeyRingJWT(mgr, KeyRingJWTConfig{
				Issuer:    "https://auth.pangolin.local",
				Audience:  "pangolin-api",
				AccessTTL: 10 * time.Minute,
				Clock:     clock.NewFake(now),
				AccountChecker: func(_ context.Context, c TokenClaims) error {
					if blocked {
						return errors.New("account suspended")
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			tok, err := jwtSvc.Sign(ctx, TokenClaims{
				Subject:         "u-1",
				TenantID:        "t1",
				SessionID:       "s-1",
				AccountRevision: 3,
				AMR:             []string{"pwd", "totp"},
			})
			if err != nil {
				t.Fatalf("Sign(%s): %v", alg, err)
			}

			authedCtx, err := jwtSvc.Authenticate(ctx, tok)
			if err != nil {
				t.Fatalf("Authenticate(%s): %v", alg, err)
			}
			p, tenant, ok := identity.Identity(authedCtx)
			if !ok || p.ID != "u-1" || tenant != "t1" {
				t.Fatalf("Identity = (%+v, %q, %v)", p, tenant, ok)
			}

			// Tampered token rejected.
			parts := strings.Split(tok, ".")
			tampered := parts[0] + "." + parts[1] + ".AAAA" + parts[2][4:]
			if _, err := jwtSvc.Authenticate(ctx, tampered); !errors.Is(err, identity.ErrUnauthenticated) {
				t.Fatalf("tampered token accepted: %v", err)
			}

			// Instant suspension via AccountChecker takes effect immediately.
			blocked = true
			if _, err := jwtSvc.Authenticate(ctx, tok); !errors.Is(err, identity.ErrUnauthenticated) {
				t.Fatalf("suspended account accepted: %v", err)
			}
			blocked = false

			// Rotate key: old token still verifies via retiring key; after revoke it fails!
			k1, _ := mgr.Active(ctx, keyring.PurposeJWTSigning)
			if _, err := mgr.Rotate(ctx, keyring.PurposeJWTSigning, alg); err != nil {
				t.Fatal(err)
			}
			if _, err := jwtSvc.Authenticate(ctx, tok); err != nil {
				t.Fatalf("token signed by retiring key rejected: %v", err)
			}
			if err := mgr.Revoke(ctx, keyring.PurposeJWTSigning, k1.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := jwtSvc.Authenticate(ctx, tok); !errors.Is(err, identity.ErrUnauthenticated) {
				t.Fatalf("token signed by revoked key accepted: %v", err)
			}

			// Impersonation token preserves Actor + Subject.
			actor := scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "admin-9"}
			impTok, err := jwtSvc.Sign(ctx, TokenClaims{
				Subject:  "u-1",
				TenantID: "t1",
				Actor:    &actor,
				AMR:      []string{"impersonated"},
			})
			if err != nil {
				t.Fatal(err)
			}
			impCtx, err := jwtSvc.Authenticate(ctx, impTok)
			if err != nil {
				t.Fatalf("Authenticate impersonation: %v", err)
			}
			gotActor, ok := identity.Actor(impCtx)
			if !ok || gotActor != actor {
				t.Fatalf("Actor = (%+v, %v), want %+v", gotActor, ok, actor)
			}
		})
	}
}
