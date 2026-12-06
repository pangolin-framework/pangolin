package scope_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_SCP_01_ScopeRefEqualityAndTenantIDRule(t *testing.T) {
	t.Run("happy-all-three-fields-must-match", func(t *testing.T) {
		a := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		b := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		if a != b {
			t.Fatal("identical ScopeRefs not equal")
		}
		if err := scope.Validate(a); err != nil {
			t.Fatalf("Validate(valid tenant scope): %v", err)
		}
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"}
		if err := scope.Validate(org); err != nil {
			t.Fatalf("Validate(valid org scope): %v", err)
		}
	})

	t.Run("negative-tenant-kind-with-id-not-equal-tenant-rejected", func(t *testing.T) {
		bad := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-beta"}
		if err := scope.Validate(bad); !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("Validate(tenant id!=tenant) = %v, want ErrInvalid", err)
		}
		caseMismatch := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "T-ALPHA"}
		if err := scope.Validate(caseMismatch); !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("Validate(case mismatch) = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-wildcard-and-empty-fields-rejected", func(t *testing.T) {
		for _, bad := range []scope.ScopeRef{
			{},
			{TenantID: "*", Kind: "tenant", ID: "*"},
			{TenantID: "t-alpha", Kind: "org.organization", ID: "*"},
			{TenantID: "t-alpha", Kind: "", ID: "t-alpha"},
		} {
			if err := scope.Validate(bad); !errors.Is(err, scope.ErrInvalid) {
				t.Fatalf("Validate(%+v) = %v, want ErrInvalid", bad, err)
			}
		}
	})
}

func TestUC_SCP_02_SelectRouteVsHeaderConflict(t *testing.T) {
	t.Run("negative-conflicting-route-and-header-returns-ErrHintConflict", func(t *testing.T) {
		route := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"}
		header := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-2"}
		if _, err := scope.Select("t-alpha", route, header, true); !errors.Is(err, scope.ErrHintConflict) {
			t.Fatalf("conflicting IDs err = %v, want ErrHintConflict", err)
		}
	})

	t.Run("happy-matching-route-and-header-succeeds", func(t *testing.T) {
		ref := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"}
		got, err := scope.Select("t-alpha", ref, ref, true)
		if err != nil || got != ref {
			t.Fatalf("Select = (%+v, %v), want %+v", got, err, ref)
		}
	})

	t.Run("boundary-empty-selectors-allowed-only-when-explicit-false", func(t *testing.T) {
		if _, err := scope.Select("t-alpha", scope.ScopeRef{}, scope.ScopeRef{}, true); !errors.Is(err, scope.ErrRequired) {
			t.Fatalf("explicit=true with empty selectors err = %v, want ErrRequired", err)
		}
		got, err := scope.Select("t-alpha", scope.ScopeRef{}, scope.ScopeRef{}, false)
		if err != nil || got != (scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}) {
			t.Fatalf("tenant-only fallback Select = (%+v, %v)", got, err)
		}
	})
}

type dummyScopeProvider struct {
	kinds []string
	fn    func(context.Context, scope.PrincipalRef, scope.ScopeRef) (scope.ScopeBinding, error)
}

func (p dummyScopeProvider) Kinds() []string { return p.kinds }
func (p dummyScopeProvider) Resolve(ctx context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if p.fn != nil {
		return p.fn(ctx, pr, ref)
	}
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (p dummyScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestUC_SCP_03_DuplicateKindAndUnsupportedKind(t *testing.T) {
	idReader := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "t-alpha", true
	}

	t.Run("negative-duplicate-provider-kind-rejected", func(t *testing.T) {
		_, err := scope.NewRegistry(
			idReader,
			dummyScopeProvider{kinds: []string{"org.organization"}},
			dummyScopeProvider{kinds: []string{"org.organization"}},
		)
		if err == nil {
			t.Fatal("expected duplicate ScopeProvider kind to fail NewRegistry")
		}
	})

	t.Run("negative-missing-kind-returns-ErrKindUnsupported", func(t *testing.T) {
		reg, err := scope.NewRegistry(idReader, dummyScopeProvider{kinds: []string{"tenant"}})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		_, err = reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"})
		if !errors.Is(err, scope.ErrKindUnsupported) {
			t.Fatalf("unsupported kind Bind err = %v, want ErrKindUnsupported", err)
		}
		if err := reg.Require("org.organization"); !errors.Is(err, scope.ErrKindUnsupported) {
			t.Fatalf("Require(missing) err = %v, want ErrKindUnsupported", err)
		}
	})

	t.Run("happy-supported-kind-binds-cleanly", func(t *testing.T) {
		reg, _ := scope.NewRegistry(idReader, dummyScopeProvider{kinds: []string{"tenant"}})
		ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		if b, ok := scope.Current(ctx); !ok || b.Ref.TenantID != "t-alpha" {
			t.Fatalf("Current = (%+v, %v)", b, ok)
		}
	})
}

type toggleAuthority struct {
	down atomic.Bool
	rev  atomic.Int64
}

func (a *toggleAuthority) Check(_ context.Context, _ scope.PrincipalRef, _ string) (string, error) {
	if a.down.Load() {
		return "", scope.ErrAuthorityUnavailable
	}
	return "rev-" + string(rune('0'+a.rev.Load())), nil
}

func TestUC_SCP_04_AdmitChecksRevisionAndFailsClosedOnAuthorityOutage(t *testing.T) {
	auth := &toggleAuthority{}
	auth.rev.Store(1)
	actors := ucharness.NewActors(t, nil, ucharness.WithAuthority(auth))

	boundCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-admit-refreshes-revision", func(t *testing.T) {
		auth.rev.Store(2)
		admitted, err := scope.Admit(boundCtx)
		if err != nil {
			t.Fatalf("Admit: %v", err)
		}
		b, ok := scope.Current(admitted)
		if !ok || b.AuthorityRevision != "rev-2" {
			t.Fatalf("Admit revision = %q, want rev-2", b.AuthorityRevision)
		}
	})

	t.Run("negative-authority-outage-returns-ErrAuthorityUnavailable-fail-closed", func(t *testing.T) {
		auth.down.Store(true)
		defer auth.down.Store(false)
		if _, err := scope.Admit(boundCtx); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Fatalf("Admit during outage err = %v, want ErrAuthorityUnavailable", err)
		}
	})

	t.Run("boundary-admit-without-binding-returns-ErrDenied", func(t *testing.T) {
		if _, err := scope.Admit(context.Background()); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("Admit(empty) err = %v, want ErrDenied", err)
		}
	})
}

func TestUC_SCP_05_ProviderCrossTenantBindingRejected(t *testing.T) {
	idReader := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "t-alpha", true
	}

	reg, err := scope.NewRegistry(idReader, dummyScopeProvider{
		kinds: []string{"org.organization"},
		fn: func(_ context.Context, pr scope.PrincipalRef, _ scope.ScopeRef) (scope.ScopeBinding, error) {
			// Buggy/malicious provider tries to return a t-beta binding for a t-alpha request!
			return scope.ScopeBinding{
				Ref:               scope.ScopeRef{TenantID: "t-beta", Kind: "org.organization", ID: "org-beta"},
				Principal:         pr,
				AuthorityRevision: "1",
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	t.Run("negative-mismatched-provider-tenant-rejected", func(t *testing.T) {
		ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"})
		if err == nil {
			t.Fatal("expected Bind to reject provider returning foreign tenant")
		}
		if _, ok := scope.Current(ctx); ok {
			t.Fatal("rejected Bind must not install ScopeBinding")
		}
	})

	t.Run("negative-requesting-foreign-tenant-against-identity-rejected", func(t *testing.T) {
		_, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-beta", Kind: "org.organization", ID: "org-1"})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("cross-tenant Bind err = %v, want ErrDenied", err)
		}
	})

	t.Run("happy-tenant-provider-matching-tenant-succeeds", func(t *testing.T) {
		r2, _ := scope.NewRegistry(idReader, tenancy.Provider{
			Authority: ucharness.NewMemoryAuthority(),
		})
		_ = r2
		// Use TenantScopeProvider for direct tenant match.
		r3, _ := scope.NewRegistry(idReader, scope.TenantScopeProvider{Identity: idReader})
		ctx, err := r3.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatalf("matching tenant Bind: %v", err)
		}
		if b, ok := scope.Current(ctx); !ok || b.Ref.TenantID != "t-alpha" {
			t.Fatalf("Current = (%+v, %v)", b, ok)
		}
	})
}

func TestUC_SCP_06_MatchOwnerMismatchReturnsErrDenied(t *testing.T) {
	actors := ucharness.NewActors(t, nil)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-matching-owner-passes", func(t *testing.T) {
		if err := scope.MatchOwner(alphaCtx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}); err != nil {
			t.Fatalf("MatchOwner(matching): %v", err)
		}
	})

	t.Run("negative-tenant-kind-or-id-mismatch-returns-ErrDenied", func(t *testing.T) {
		mismatches := []scope.ScopeRef{
			{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"},
			{TenantID: "T-ALPHA", Kind: "tenant", ID: "T-ALPHA"},
			{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"},
			{TenantID: "t-alpha", Kind: "tenant", ID: "other"},
		}
		for _, ref := range mismatches {
			if err := scope.MatchOwner(alphaCtx, ref); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("MatchOwner(%+v) err = %v, want ErrDenied", ref, err)
			}
		}
	})

	t.Run("boundary-unbound-context-returns-ErrDenied", func(t *testing.T) {
		if err := scope.MatchOwner(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("MatchOwner(unbound) err = %v, want ErrDenied", err)
		}
	})
}
