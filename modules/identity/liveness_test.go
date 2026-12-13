package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failingGetAccountStore struct {
	modid.Store
	err      error
	tampered *modid.Account
}

func (f failingGetAccountStore) GetAccount(context.Context, string, string) (modid.Account, error) {
	if f.tampered != nil {
		return *f.tampered, nil
	}
	return modid.Account{}, f.err
}

func TestCheckAccountActiveStatesAndFaultIsolation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}))
	if err != nil {
		t.Fatal(err)
	}
	memStore := modid.NewMemoryStore()
	svc, err := modid.NewService(modid.Config{
		Store:           memStore,
		KeyRing:         krMgr,
		Issuer:          "https://id.pangolin.local",
		Audience:        "pangolin-api",
		RequireApproval: true,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindAdmin(t, "t1", "admin")
	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Pending account is denied with both scope.ErrDenied and ErrAccountPending.
	if err := svc.CheckAccountActive(ctx, "t1", acc.ID); !errors.Is(err, modid.ErrAccountPending) || !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("pending CheckAccountActive = %v, want ErrAccountPending+ErrDenied", err)
	}
	// Approve -> active succeeds.
	if _, err := svc.ApproveAccount(adminCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", acc.ID); err != nil {
		t.Fatalf("active CheckAccountActive = %v, want nil", err)
	}
	// Suspend -> denied with both scope.ErrDenied and ErrAccountSuspended.
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "policy breach"); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", acc.ID); !errors.Is(err, modid.ErrAccountSuspended) || !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("suspended CheckAccountActive = %v, want ErrAccountSuspended+ErrDenied", err)
	}
	// Missing account -> denied with both scope.ErrDenied and ErrNotFound.
	if err := svc.CheckAccountActive(ctx, "t1", "no-such-user"); !errors.Is(err, modid.ErrNotFound) || !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("missing CheckAccountActive = %v, want ErrNotFound+ErrDenied", err)
	}
	// Invalid inputs fail closed.
	var nilSvc *modid.Service
	if err := nilSvc.CheckAccountActive(ctx, "t1", acc.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil svc CheckAccountActive = %v", err)
	}
	if err := svc.CheckAccountActive(ctx, "", acc.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("empty tenant CheckAccountActive = %v", err)
	}
	// P2 #5: Untrimmed tenantID or accountID fail closed with ErrDenied+ErrInvalid.
	if err := svc.CheckAccountActive(ctx, " t1 ", acc.ID); !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("untrimmed tenant CheckAccountActive = %v, want ErrDenied+ErrInvalid", err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", " "+acc.ID); !errors.Is(err, scope.ErrDenied) || !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("untrimmed account CheckAccountActive = %v, want ErrDenied+ErrInvalid", err)
	}

	// P2 #5: Store returning an Account with mismatched TenantID or ID fails closed with ErrDenied.
	wrongTenantAcc := acc
	wrongTenantAcc.TenantID = "t2"
	wrongTenantAcc.State = modid.StateActive
	tamperedSvc, err := modid.NewService(modid.Config{
		Store:          failingGetAccountStore{Store: memStore, tampered: &wrongTenantAcc},
		KeyRing:        krMgr,
		Issuer:         "https://id.pangolin.local",
		Audience:       "pangolin-api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tamperedSvc.CheckAccountActive(ctx, "t1", acc.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("mismatched tenant CheckAccountActive = %v, want ErrDenied", err)
	}

	// Backend outage propagates raw error WITHOUT scope.ErrDenied so callers distinguish unavailable vs denied.
	outage := errors.New("db connection refused")
	outageSvc, err := modid.NewService(modid.Config{
		Store:          failingGetAccountStore{Store: memStore, err: outage},
		KeyRing:        krMgr,
		Issuer:         "https://id.pangolin.local",
		Audience:       "pangolin-api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = outageSvc.CheckAccountActive(ctx, "t1", acc.ID)
	if !errors.Is(err, outage) || errors.Is(err, scope.ErrDenied) {
		t.Fatalf("outage CheckAccountActive = %v, want raw outage without ErrDenied", err)
	}
}
