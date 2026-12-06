package policy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func byteToDecision(b byte) Decision {
	switch b % 3 {
	case 1:
		return Allow
	case 2:
		return Deny
	default:
		return Abstain
	}
}

func FuzzPolicyGrantEvaluation(f *testing.F) {
	f.Add(uint8(1), uint8(2), uint8(1), uint8(2), uint8(1), uint8(1), false, "books.write")
	f.Add(uint8(2), uint8(1), uint8(1), uint8(1), uint8(1), uint8(1), false, "books.write")
	f.Add(uint8(0), uint8(1), uint8(1), uint8(0), uint8(0), uint8(0), true, "books.write")
	f.Add(uint8(0), uint8(0), uint8(1), uint8(2), uint8(1), uint8(1), false, "books.read")
	f.Add(uint8(0), uint8(0), uint8(0), uint8(0), uint8(2), uint8(1), true, "books.read")

	f.Fuzz(func(t *testing.T, uCanon, uBare, r1, r2, ten, sys uint8, isService bool, perm string) {
		store := NewMemoryGrantStore()
		ctx := context.Background()
		target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		if strings.TrimSpace(perm) == "" {
			if err := store.SetGrant(ctx, Grant{Scope: target, Provider: ProviderTenant, ProviderKey: target.TenantID, Permission: perm, Decision: Allow}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("blank permission %q should fail ValidateGrant, got %v", perm, err)
			}
			return
		}
		dCanon := byteToDecision(uCanon)
		dBare := byteToDecision(uBare)
		dR1 := byteToDecision(r1)
		dR2 := byteToDecision(r2)
		dTen := byteToDecision(ten)
		dSys := byteToDecision(sys)

		kind := "user"
		if isService {
			kind = "service"
		}
		principal := scope.PrincipalRef{Kind: kind, ID: "actor"}

		for _, g := range []Grant{
			{Scope: target, Provider: ProviderUser, ProviderKey: PrincipalKey(principal), Permission: perm, Decision: dCanon},
			{Scope: target, Provider: ProviderUser, ProviderKey: principal.ID, Permission: perm, Decision: dBare},
			{Scope: target, Provider: ProviderRole, ProviderKey: "role-1", Permission: perm, Decision: dR1},
			{Scope: target, Provider: ProviderRole, ProviderKey: "role-2", Permission: perm, Decision: dR2},
			{Scope: target, Provider: ProviderTenant, ProviderKey: target.TenantID, Permission: perm, Decision: dTen},
			{Provider: ProviderSystem, ProviderKey: "system", Permission: perm, Decision: dSys},
		} {
			if err := store.SetGrant(ctx, g); err != nil {
				t.Fatalf("SetGrant(%+v) failed: %v", g, err)
			}
		}

		rules, err := store.SnapshotRules(ctx, target, principal, []string{"role-1", "role-2"}, perm)
		if err != nil {
			t.Fatalf("SnapshotRules unexpected error: %v", err)
		}
		allowed := Allowed(rules)

		// Invariant 1: explicit canonical user Deny ALWAYS denies.
		if dCanon == Deny && allowed {
			t.Fatalf("canonical Deny allowed: rules=%+v", rules)
		}
		// Invariant 2: for user principals, bare Deny ALWAYS denies (even with canonical Allow).
		if !isService && dBare == Deny && allowed {
			t.Fatalf("bare user Deny bypassed: rules=%+v", rules)
		}
		// Invariant 3: service principals NEVER inherit bare-ID grants.
		if isService && rules.User != dCanon {
			t.Fatalf("service principal matched bare grant: got User=%v want=%v (bare=%v)", rules.User, dCanon, dBare)
		}
		// Invariant 4: when User layer abstains, ANY role Deny MUST deny.
		if rules.User == Abstain && (dR1 == Deny || dR2 == Deny) && allowed {
			t.Fatalf("role Deny bypassed: rules=%+v", rules)
		}
		// Invariant 5: Allowed is invariant to permutation of Roles slice.
		reversed := rules
		reversed.Roles = append([]Decision(nil), rules.Roles...)
		slices.Reverse(reversed.Roles)
		if Allowed(reversed) != allowed {
			t.Fatalf("Allowed depended on Roles order: %+v vs %+v", rules, reversed)
		}
	})
}
