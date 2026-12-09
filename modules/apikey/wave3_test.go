package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAPIKeyWave3RevokeReasonListByCreatorAllowEmptyNameAndCustomPerms(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey_w3.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(d.Engine),
	}), 4910004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := apikeydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	var revokedIDs []string
	svc, err := apikey.NewService(apikey.Config{
		Store:          store,
		DefaultMode:    apikey.AuthorityModeIndependentService,
		AllowEmptyName: true,
		Permissions: &apikey.PermissionCodes{
			Read:   "custom.ak.read",
			Manage: "custom.ak.manage",
		},
		Clock: clock.Func(func() time.Time { return now }),
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			revokedIDs = append(revokedIDs, keyID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	aliceCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	bobCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "bob"}, "t1")
	aliceAuthz := fixedAuthz{allowed: []string{"custom.ak.manage", "custom.ak.read", "books.read"}}
	bobAuthz := fixedAuthz{allowed: []string{"custom.ak.manage", "books.read"}}
	defaultOnlyAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, apikey.PermissionRead, "books.read"}}

	// Default PermissionManage is rejected when custom Permissions.Manage is set!
	if _, err := svc.Create(aliceCtx, defaultOnlyAuthz, apikey.CreateRequest{
		Name:        "blocked",
		Permissions: []string{"books.read"},
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Create with default perm when custom perm configured = %v, want ErrDenied", err)
	}

	// AllowEmptyName=true allows creating a key with empty Name!
	kAlice, err := svc.Create(aliceCtx, aliceAuthz, apikey.CreateRequest{
		Name:        "",
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatalf("Create empty name: %v", err)
	}
	kBob, err := svc.Create(bobCtx, bobAuthz, apikey.CreateRequest{
		Name:        "bob-ci",
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatalf("Create bob key: %v", err)
	}

	// ListByCreator:
	// - unbound ctx denied
	if _, err := svc.ListByCreator(ctx, aliceAuthz, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListByCreator unbound = %v, want ErrDenied", err)
	}
	// - invalid empty creator
	if _, err := svc.ListByCreator(aliceCtx, aliceAuthz, scope.PrincipalRef{}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("ListByCreator empty creator = %v, want ErrInvalid", err)
	}
	// - bob can list his own keys WITHOUT custom.ak.read
	bobOwn, err := svc.ListByCreator(bobCtx, fixedAuthz{}, scope.PrincipalRef{Kind: "user", ID: "bob"})
	if err != nil || len(bobOwn) != 1 || bobOwn[0].ID != kBob.Key.ID {
		t.Fatalf("ListByCreator self = (%+v, %v)", bobOwn, err)
	}
	// - bob CANNOT list alice's keys without custom.ak.read
	if _, err := svc.ListByCreator(bobCtx, bobAuthz, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListByCreator other without read perm = %v, want ErrDenied", err)
	}
	// - alice with custom.ak.read CAN list bob's keys
	adminBobList, err := svc.ListByCreator(aliceCtx, aliceAuthz, scope.PrincipalRef{Kind: "user", ID: "bob"})
	if err != nil || len(adminBobList) != 1 || adminBobList[0].ID != kBob.Key.ID {
		t.Fatalf("ListByCreator admin = (%+v, %v)", adminBobList, err)
	}

	// RevokeWithReason persists reason & invokes OnRevoked.
	if err := svc.RevokeWithReason(aliceCtx, aliceAuthz, kAlice.Key.ID, "  key leaked  "); err != nil {
		t.Fatalf("RevokeWithReason: %v", err)
	}
	if len(revokedIDs) != 1 || revokedIDs[0] != kAlice.Key.ID {
		t.Fatalf("OnRevoked IDs = %v", revokedIDs)
	}
	aliceList, err := svc.ListByCreator(aliceCtx, aliceAuthz, scope.PrincipalRef{Kind: "user", ID: "alice"})
	if err != nil || len(aliceList) != 1 || aliceList[0].RevokedAt == nil || aliceList[0].RevokeReason != "key leaked" {
		t.Fatalf("revoked key meta = (%+v, %v)", aliceList, err)
	}
}
