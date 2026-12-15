package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// Embedding promotes EffectivePermissions. Calling that method directly
// would silently bypass this decorator's Authorize.
type decoratedGrants struct {
	*GrantAuthorizer
	check authFunc
}

func (d decoratedGrants) Authorize(ctx context.Context, code string) error {
	return d.check(ctx, code)
}

func TestManagerEffectivePermissions(t *testing.T) {
	reg, err := NewDefinitionBuilder().
		Add(PermissionDefinition{Code: "books.write", Group: "books"}).
		Add(PermissionDefinition{Code: "books.org", Group: "books", AllowedScopeKinds: []string{"org.organization"}}).
		Add(PermissionDefinition{Code: "books.read", Group: "books"}).
		Add(PermissionDefinition{Code: "books.edit", Group: "books"}).Build()
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindScopeCtx(t, "t1", "tenant", "t1", "alice")
	b, _ := scope.Current(ctx)
	store := NewMemoryGrantStore()
	if err := store.SetGrant(ctx, Grant{Scope: b.Ref, Provider: ProviderUser, ProviderKey: PrincipalKey(b.Principal), Permission: "books.write", Decision: Allow}); err != nil {
		t.Fatal(err)
	}
	ga := &GrantAuthorizer{Store: store, Registry: reg}
	var checked []string
	auth := decoratedGrants{ga, func(_ context.Context, code string) error {
		checked = append(checked, code)
		if code == "books.write" {
			return fmt.Errorf("restricted: %w", scope.ErrDenied)
		}
		return nil
	}}
	m, err := NewManager(store, reg, auth)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []context.Context{nil, context.Background()} {
		if got, err := m.EffectivePermissions(c); got != nil || err == nil {
			t.Fatalf("unbound: %v %v", got, err)
		}
	}
	got, err := m.EffectivePermissions(ctx)
	if err != nil || !slices.Equal(got, []string{"books.edit", "books.read"}) || !slices.Equal(checked, []string{"books.edit", "books.read", "books.write"}) {
		t.Fatalf("effective=%v err=%v checked=%v", got, err, checked)
	}
	if err := Require(ctx, m.Authorizer(), "books.read", func(context.Context) error { return scope.ErrDenied }); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("resource policy bypassed", err)
	}
	if err := Require(ctx, m.Authorizer(), "books.write", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("decorator bypassed", err)
	}
	for _, failure := range []error{
		scope.ErrAuthorityUnavailable, errors.New("store offline"), context.DeadlineExceeded,
		errors.Join(scope.ErrDenied, scope.ErrAuthorityUnavailable),
		errors.Join(scope.ErrDenied, errors.New("db failure")),
	} {
		m, err := NewManager(store, reg, authFunc(func(_ context.Context, code string) error {
			if code == "books.read" {
				return fmt.Errorf("check: %w", failure)
			}
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := m.EffectivePermissions(ctx); got != nil || !errors.Is(err, failure) {
			t.Fatalf("want no partial list on %v, got %v %v", failure, got, err)
		}
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	m, err = NewManager(store, reg, authFunc(func(_ context.Context, code string) error {
		if code == "books.write" {
			cancel()
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.EffectivePermissions(c); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel at last result: %v %v", got, err)
	}
}

type countingGrants struct {
	GrantStore
	roles, rules int
}

func (s *countingGrants) PrincipalRoleIDs(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
	s.roles++
	return nil, nil
}
func (s *countingGrants) SnapshotRules(context.Context, scope.ScopeRef, scope.PrincipalRef, []string, string) (Rules, error) {
	s.rules++
	return Rules{User: Allow}, nil
}

func TestManagerEffectiveGrantReads(t *testing.T) {
	b := NewDefinitionBuilder()
	const n = 256
	for i := range n {
		b.Add(PermissionDefinition{Code: fmt.Sprintf("books.read%d", i), Group: "books"})
	}
	reg, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindScopeCtx(t, "t1", "tenant", "t1", "alice")
	for _, explicit := range []bool{false, true} {
		store := &countingGrants{}
		var a Authorizer
		if explicit {
			a = &GrantAuthorizer{Store: store, Registry: reg}
		}
		managerStore := store
		if explicit {
			managerStore = &countingGrants{}
		}
		m, err := NewManager(managerStore, reg, a)
		if err != nil {
			t.Fatal(err)
		}
		got, err := m.EffectivePermissions(ctx)
		if err != nil || len(got) != n || store.roles != 1 || store.rules != n {
			t.Fatalf("explicit=%t: len=%d roles=%d rules=%d err=%v", explicit, len(got), store.roles, store.rules, err)
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if got, err := m.EffectivePermissions(c); got != nil || !errors.Is(err, context.Canceled) || store.roles != 1 {
			t.Fatalf("canceled: %v %v roles=%d", len(got), err, store.roles)
		}
	}
	calls := 0
	m, err := NewManager(NewMemoryGrantStore(), reg, authFunc(func(context.Context, string) error {
		calls++
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.EffectivePermissions(ctx); err != nil || len(got) != n || calls != n {
		t.Fatalf("custom: len=%d calls=%d err=%v", len(got), calls, err)
	}
}
