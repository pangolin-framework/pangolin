package identity_test

import (
	"errors"
	"strings"
	"testing"

	id "github.com/pangolin-framework/pangolin/modules/identity"
)

func TestUsernameCaseMemory(t *testing.T) {
	ctx := t.Context()
	keys, _ := newKeyRing(t)
	var missing *id.MemoryStore
	if _, err := id.NewService(id.Config{Store: missing, KeyRing: keys, Issuer: "test", Audience: "api"}); !errors.Is(err, id.ErrInvalid) {
		t.Fatal(err)
	}
	for _, exact := range []bool{false, true} {
		for _, optional := range []bool{false, true} {
			for _, scope := range []id.UniquenessMode{id.UniquenessPerTenant, id.UniquenessGlobal} {
				store := id.NewMemoryStoreWithUsernameCase(exact)
				cfg := id.Config{Store: store, KeyRing: keys, Issuer: "test", Audience: "api", AllowOptionalEmail: optional, CaseSensitiveUsername: exact, Uniqueness: scope, PasswordParams: id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}}
				svc, err := id.NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				email := "a@example.com"
				if optional {
					email = ""
				}
				a, err := svc.CreateExternalAccount(ctx, "t", email, " ÉLODIE ", "")
				if err != nil || a.Username != "ÉLODIE" {
					t.Fatal(err)
				}
				b, err := svc.CreateExternalAccount(ctx, "t", "b@example.com", "élodie", "")
				if exact && err != nil || !exact && !errors.Is(err, id.ErrConflict) {
					t.Fatalf("exact %v: %v", exact, err)
				}
				if _, err = svc.CreateExternalAccount(ctx, "u", "c@example.com", "ÉLODIE", ""); (scope == id.UniquenessGlobal && !errors.Is(err, id.ErrConflict)) || (scope == id.UniquenessPerTenant && err != nil) {
					t.Fatal(err)
				}
				if err = store.DeleteAccount(ctx, "t", a.ID); err != nil {
					t.Fatal(err)
				}
				if exact {
					got, e := store.FindAccountByIdentifier(ctx, "t", "élodie")
					if e != nil || got.ID != b.ID {
						t.Fatal("deleted wrong variant", e)
					}
				}
				if _, err = svc.CreateExternalAccount(ctx, "t", email, "ÉLODIE", ""); err != nil {
					t.Fatal(err)
				}
				cfg.CaseSensitiveUsername = !exact
				if _, err = id.NewService(cfg); !errors.Is(err, id.ErrUsernamePolicyMismatch) {
					t.Fatal(err)
				}
				cfg.Store = struct{ id.Store }{store}
				_, err = id.NewService(cfg)
				if cfg.CaseSensitiveUsername && !errors.Is(err, id.ErrUsernamePolicyMismatch) || !cfg.CaseSensitiveUsername && err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	s := id.NewMemoryStoreWithUsernameCase(true)
	for _, name := range []string{"   ", strings.Repeat("a", 256), "x\ny"} {
		if err := s.CreateAccount(ctx, id.Account{Username: name}, "t"); !errors.Is(err, id.ErrInvalid) {
			t.Fatal(err)
		}
	}
	if err := s.CreateAccount(ctx, id.Account{ID: "a", TenantID: "t", Username: " Alice "}, "t"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.FindAccountByIdentifier(ctx, "t", "Alice"); err != nil || got.Username != "Alice" {
		t.Fatal(err)
	}
}
