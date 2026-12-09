package propagation

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// FuzzVerifyContextToken verifies that arbitrary or tampered X-Pangolin-Context
// tokens never panic and never verify under HS256 or Ed25519 signers.
func FuzzVerifyContextToken(f *testing.F) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	msHS, err := keyring.NewMemoryStore()
	if err != nil {
		f.Fatal(err)
	}
	ringHS, err := keyring.NewManager(msHS)
	if err != nil {
		f.Fatal(err)
	}
	if _, err := ringHS.EnsureActive(ctx, PurposePropagation, keyring.AlgHS256); err != nil {
		f.Fatal(err)
	}
	hsSigner, err := NewSigner(ringHS, "orders-api",
		WithAllowedCallers("orders-api"),
		WithClock(clock.NewFake(now)),
	)
	if err != nil {
		f.Fatal(err)
	}
	validHS, err := hsSigner.Sign(ctx, Claims{
		Principal: scope.PrincipalRef{Kind: "user", ID: "u-1"},
		TenantID:  "t-1",
		Scope:     scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"},
	})
	if err != nil {
		f.Fatal(err)
	}

	msEd, err := keyring.NewMemoryStore()
	if err != nil {
		f.Fatal(err)
	}
	ringEd, err := keyring.NewManager(msEd)
	if err != nil {
		f.Fatal(err)
	}
	if _, err := ringEd.EnsureActive(ctx, PurposePropagation, keyring.AlgEd25519); err != nil {
		f.Fatal(err)
	}
	edSigner, err := NewSigner(ringEd, "orders-api",
		WithAllowedCallers("orders-api"),
		WithClock(clock.NewFake(now)),
	)
	if err != nil {
		f.Fatal(err)
	}
	validEd, err := edSigner.Sign(ctx, Claims{
		Principal: scope.PrincipalRef{Kind: "user", ID: "u-1"},
		TenantID:  "t-1",
		Scope:     scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"},
	})
	if err != nil {
		f.Fatal(err)
	}

	f.Add("")
	f.Add("invalid")
	f.Add("a.b.c")
	f.Add(validHS)
	f.Add(validEd)
	f.Add(validHS + "x")
	f.Add(strings.Replace(validHS, ".", "..", 1))

	f.Fuzz(func(t *testing.T, tok string) {
		if claims, err := hsSigner.Verify(ctx, tok); err == nil {
			if tok != validHS {
				t.Fatalf("unexpected HS256 verification of non-issued token %q -> %+v", tok, claims)
			}
		}
		if claims, err := edSigner.Verify(ctx, tok); err == nil {
			if tok != validEd {
				t.Fatalf("unexpected Ed25519 verification of non-issued token %q -> %+v", tok, claims)
			}
		}
	})
}
