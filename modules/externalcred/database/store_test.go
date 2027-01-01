package database_test

import (
	"context"
	"errors"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	ecdb "github.com/pangolin-framework/pangolin/modules/externalcred/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteExternalCredStoreAndUOW(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "extcred.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	mrun, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"externalcred": ecdb.MigrationsFor(d.Engine),
	}), 4980003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	mods := []migration.ModuleMigrations{{Module: "externalcred", Directory: "externalcred"}}
	if err := mrun.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	if err := mrun.Apply(ctx, mods); err != nil {
		t.Fatalf("idempotent re-apply failed: %v", err)
	}

	if _, err := ecdb.NewStore(nil, d); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil db must fail")
	}
	store, err := ecdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clk

	conn := externalcred.Connection{
		TenantID: "t1", ConnectionID: "gitea", Name: "Gitea",
		AuthType: externalcred.AuthTypeOAuth2PKCE, AuthorizeURL: "https://git.example.com/a",
		TokenURL: "https://git.example.com/t", APIBaseURL: "https://git.example.com/api",
		ClientID: "cid", ClientSecretEnc: "pgk1:enc", Enabled: true,
	}
	created, err := store.CreateConnection(ctx, conn)
	if err != nil || created.Version != 1 {
		t.Fatalf("CreateConnection = (%+v, %v)", created, err)
	}
	if _, err := store.CreateConnection(ctx, conn); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("dup CreateConnection = %v, want ErrConflict", err)
	}
	created.Name = "Gitea Updated"
	upd, err := store.UpdateConnection(ctx, created, 1)
	if err != nil || upd.Version != 2 {
		t.Fatalf("UpdateConnection = (%+v, %v)", upd, err)
	}
	if _, err := store.UpdateConnection(ctx, created, 1); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("stale UpdateConnection = %v, want ErrConflict", err)
	}
	if got, err := store.GetConnection(ctx, "t1", "gitea"); err != nil || got.Name != "Gitea Updated" {
		t.Fatalf("GetConnection = (%+v, %v)", got, err)
	}
	if list, err := store.ListConnections(ctx, "t1"); err != nil || len(list) != 1 {
		t.Fatalf("ListConnections = (%+v, %v)", list, err)
	}

	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	exp := clk.Now().UTC().Add(time.Hour)
	tok, err := store.UpsertPrincipalToken(ctx, externalcred.PrincipalToken{
		TenantID: "t1", ConnectionID: "gitea", Principal: alice,
		AccessTokenEnc: "pgk1:a1", RefreshTokenEnc: "pgk1:r1", ExpiresAt: &exp,
	})
	if err != nil || tok.Version != 1 {
		t.Fatalf("UpsertPrincipalToken = (%+v, %v)", tok, err)
	}
	tok.AccessTokenEnc = "pgk1:a2"
	tok2, err := store.UpdatePrincipalTokenCAS(ctx, tok, 1)
	if err != nil || tok2.Version != 2 {
		t.Fatalf("UpdatePrincipalTokenCAS = (%+v, %v)", tok2, err)
	}
	if _, err := store.UpdatePrincipalTokenCAS(ctx, tok, 1); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("stale UpdatePrincipalTokenCAS = %v, want ErrConflict", err)
	}
	// Restrict FK prevents deleting connection with bound token.
	if err := store.DeleteConnection(ctx, "t1", "gitea"); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("FK delete conn = %v, want ErrConflict", err)
	}
	// UOW execution path for RevokeAllPrincipalTokens.
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	tctx, _ := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(c context.Context) error {
		return store.RevokeAllPrincipalTokens(c, "t1", alice)
	}); err != nil {
		t.Fatal(err)
	}
	revoked, err := store.GetPrincipalToken(ctx, "t1", "gitea", alice)
	if err != nil || revoked.State != externalcred.TokenStateRevoked {
		t.Fatalf("expected revoked token, got (%+v, %v)", revoked, err)
	}
	if err := store.RevokePrincipalToken(ctx, "t1", "gitea", scope.PrincipalRef{Kind: "user", ID: "missing"}); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatalf("revoke missing = %v, want ErrNotFound", err)
	}
	if err := store.RevokePrincipalToken(ctx, "t1", "gitea", alice); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetConnection(ctx, "t1", "missing"); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatalf("get missing conn = %v, want ErrNotFound", err)
	}
	if err := store.DeleteConnection(ctx, "t1", "missing"); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatalf("delete missing conn = %v, want ErrNotFound", err)
	}
	// Nil store and invalid arg branches.
	var nilStore *ecdb.Store
	if _, err := nilStore.CreateConnection(ctx, conn); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil CreateConnection")
	}
	if _, err := nilStore.UpdateConnection(ctx, conn, 1); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil UpdateConnection")
	}
	if _, err := nilStore.GetConnection(ctx, "t1", "g"); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil GetConnection")
	}
	if _, err := nilStore.ListConnections(ctx, "t1"); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil ListConnections")
	}
	if err := nilStore.DeleteConnection(ctx, "t1", "g"); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil DeleteConnection")
	}
	if _, err := nilStore.GetPrincipalToken(ctx, "t1", "g", alice); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil GetPrincipalToken")
	}
	if _, err := nilStore.UpsertPrincipalToken(ctx, tok); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil UpsertPrincipalToken")
	}
	if _, err := nilStore.UpdatePrincipalTokenCAS(ctx, tok, 1); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil UpdatePrincipalTokenCAS")
	}
	if err := nilStore.RevokePrincipalToken(ctx, "t1", "g", alice); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil RevokePrincipalToken")
	}
	if err := nilStore.RevokeAllPrincipalTokens(ctx, "t1", alice); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("nil RevokeAllPrincipalTokens")
	}
	// Exercise uowExec read/query/exec inside ReadWrite UOW (ListConnections, GetConnection, GetPrincipalToken, UpsertPrincipalToken).
	if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(c context.Context) error {
		if _, e := store.ListConnections(c, "t1"); e != nil {
			return e
		}
		if _, e := store.GetConnection(c, "t1", "gitea"); e != nil {
			return e
		}
		if _, e := store.GetPrincipalToken(c, "t1", "gitea", alice); e != nil {
			return e
		}
		_, e := store.UpsertPrincipalToken(c, tok)
		return e
	}); err != nil {
		t.Fatalf("UOW store ops failed: %v", err)
	}
	t.Run("UOWBoundaries", func(t *testing.T) {
		foreign := conn
		foreign.TenantID = "t2"
		if _, err := store.CreateConnection(ctx, foreign); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetConnection(tctx, "t2", "gitea"); !errors.Is(err, scope.ErrDenied) {
			t.Errorf("bound cross-tenant read: %v", err)
		}
		var ended context.Context
		if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
			ended = context.WithoutCancel(tx)
			if _, err := store.GetConnection(tx, "t2", "gitea"); !errors.Is(err, scope.ErrDenied) {
				t.Errorf("cross-tenant read: %v", err)
			}
			if err := store.DeleteConnection(tx, "t2", "gitea"); !errors.Is(err, scope.ErrDenied) {
				t.Errorf("cross-tenant delete: %v", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetConnection(ctx, "t2", "gitea"); err != nil {
			t.Fatal(err)
		}
		late := conn
		late.ConnectionID = "late"
		if _, err := store.CreateConnection(ended, late); !errors.Is(err, uow.ErrClosed) {
			t.Errorf("expired UOW write: %v", err)
		}
		if _, err := store.GetConnection(ctx, "t1", "late"); !errors.Is(err, externalcred.ErrNotFound) {
			t.Errorf("unexpected commit: %v", err)
		}
	})
	t.Run("ReadOnlyCannotRotate", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"new","refresh_token":"next","expires_in":3600}`))
		}))
		defer srv.Close()
		ks, err := keyring.NewMemoryStore()
		if err != nil {
			t.Fatal(err)
		}
		ring, err := keyring.NewManager(ks, keyring.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		enc, err := keyring.NewAESGCMEncryptor(ring, true)
		if err != nil {
			t.Fatal(err)
		}
		svc, err := externalcred.NewService(externalcred.Config{Store: store, Clock: clk, Encryptor: enc, HTTPClientFactory: func(bool, string) (*http.Client, error) { return srv.Client(), nil }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.CreateConnection(ctx, externalcred.ConnectionInput{TenantID: "t1", ConnectionID: "git", Name: "git", AuthType: externalcred.AuthTypeOAuth2PKCE, AuthorizeURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token", APIBaseURL: srv.URL, AllowPrivateNet: true, ClientID: "demo", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		start, err := svc.StartOAuth2(ctx, "t1", "git", alice, "")
		if err != nil {
			t.Fatal(err)
		}
		expiry := clk.Now().Add(time.Second)
		original, err := svc.BindToken(ctx, externalcred.BindTokenInput{TenantID: "t1", ConnectionID: "git", Principal: alice, AccessToken: keyring.NewSecretBytes([]byte("old")), RefreshToken: keyring.NewSecretBytes([]byte("prev")), ExpiresAt: &expiry})
		if err != nil {
			t.Fatal(err)
		}
		for _, fn := range []func(context.Context) error{
			func(tx context.Context) error { _, e := svc.AcquireAccessToken(tx, "t1", "git", alice); return e },
			func(tx context.Context) error { _, e := svc.CompleteOAuth2(tx, start.State, "code"); return e },
		} {
			if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadOnly}, fn); !errors.Is(err, externalcred.ErrRefreshFail) {
				t.Errorf("read-only exchange: %v", err)
			}
		}
		got, err := store.GetPrincipalToken(ctx, "t1", "git", alice)
		if err != nil || calls.Load() != 0 || got.Version != original.Version {
			t.Fatalf("calls=%d version=%d err=%v", calls.Load(), got.Version, err)
		}
		if _, err := svc.CompleteOAuth2(ctx, start.State, "code"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("OAuthRevisionBoundaries", func(t *testing.T) {
		if _, err := store.OAuthRevision(nil, "t1", "gitea", alice); !errors.Is(err, externalcred.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := store.OAuthRevision(tctx, "t2", "gitea", alice); !errors.Is(err, scope.ErrDenied) {
			t.Fatal(err)
		}
		if _, err := store.OAuthRevision(ctx, "t1", "missing", alice); !errors.Is(err, externalcred.ErrNotFound) {
			t.Fatal(err)
		}
		rev, err := store.OAuthRevision(ctx, "t1", "gitea", alice)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
			_, err := store.BindOAuthToken(tx, tok, rev)
			return err
		}); !errors.Is(err, externalcred.ErrInvalid) {
			t.Fatalf("exchange in UOW: %v", err)
		}
		if err := store.RevokeAllPrincipalTokens(ctx, "t1", scope.PrincipalRef{Kind: "connection", ID: "gitea"}); !errors.Is(err, externalcred.ErrInvalid) {
			t.Fatal(err)
		}
		if err := store.RevokeAllPrincipalTokens(ctx, "t1", alice); err != nil {
			t.Fatal(err)
		}
		if _, err := store.BindOAuthToken(ctx, tok, rev); !errors.Is(err, externalcred.ErrOAuthState) {
			t.Fatalf("stale bind: %v", err)
		}
		if got, err := store.GetPrincipalToken(ctx, "t1", "gitea", alice); err != nil || got.State != externalcred.TokenStateRevoked {
			t.Fatalf("stale write changed state: %v %v", got.State, err)
		}
	})
	// Delete a fresh connection with no tokens.
	conn2 := conn
	conn2.ConnectionID = "temp"
	if _, err := store.CreateConnection(ctx, conn2); err != nil {
		t.Fatal(err)
	}
	pending, err := store.OAuthRevision(ctx, "t1", "temp", alice)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteConnection(ctx, "t1", "temp"); err != nil {
		t.Fatal(err)
	}
	pendingToken := tok
	pendingToken.ConnectionID = "temp"
	if _, err := store.BindOAuthToken(ctx, pendingToken, pending); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatalf("deleted connection: %v", err)
	}
	// Missing token returns ErrNotFound.
	if _, err := store.GetPrincipalToken(ctx, "t1", "gitea", scope.PrincipalRef{Kind: "user", ID: "ghost"}); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatalf("missing token = %v, want ErrNotFound", err)
	}
	// Invalid validation inputs hit early returns cleanly.
	if _, err := store.CreateConnection(ctx, externalcred.Connection{}); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("invalid CreateConnection")
	}
	if _, err := store.UpdateConnection(ctx, externalcred.Connection{}, 1); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("invalid UpdateConnection")
	}
	if _, err := store.UpdateConnection(ctx, conn2, 1); !errors.Is(err, externalcred.ErrNotFound) {
		t.Fatal("update missing conn")
	}
	if _, err := store.UpsertPrincipalToken(ctx, externalcred.PrincipalToken{}); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("invalid UpsertPrincipalToken")
	}
	if _, err := store.UpdatePrincipalTokenCAS(ctx, externalcred.PrincipalToken{}, 1); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("invalid UpdatePrincipalTokenCAS")
	}
	// Upsert with nil ExpiresAt exercises nullableTS nil branch & scanToken empty expiry branch.
	tokNoExp := externalcred.PrincipalToken{
		TenantID: "t1", ConnectionID: "gitea", Principal: scope.PrincipalRef{Kind: "user", ID: "bob"},
		AccessTokenEnc: "pgk1:b1",
	}
	if _, err := store.UpsertPrincipalToken(ctx, tokNoExp); err != nil {
		t.Fatalf("UpsertPrincipalToken nil exp: %v", err)
	}
	if got, err := store.GetPrincipalToken(ctx, "t1", "gitea", scope.PrincipalRef{Kind: "user", ID: "bob"}); err != nil || got.ExpiresAt != nil {
		t.Fatalf("expected nil ExpiresAt, got (%+v, %v)", got, err)
	}
	// Exercise uowExec exec error (duplicate CreateConnection inside UOW) and DeleteConnection conflict.
	if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(c context.Context) error {
		_, e := store.CreateConnection(c, conn)
		return e
	}); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("expected ErrConflict on dup CreateConnection inside UOW, got %v", err)
	}
}

func TestExternalCredMigration4980002PostgresRLSFilterCompatible(t *testing.T) {
	pgFS := ecdb.MigrationsFor(dbport.EnginePostgres)
	raw, err := fs.ReadFile(pgFS, "4980002_externalcred.sql")
	if err != nil {
		t.Fatal(err)
	}
	filteredSQL, rlsStmts, rlsTables, err := migration.ExtractPostgresRLS(raw)
	if err != nil {
		t.Fatalf("ExtractPostgresRLS failed: %v", err)
	}
	if len(filteredSQL) == 0 || len(rlsStmts) == 0 || len(rlsTables) != 2 {
		t.Fatalf("expected filteredSQL, rlsStmts, and 2 rlsTables, got sql=%d stmts=%d tables=%v", len(filteredSQL), len(rlsStmts), rlsTables)
	}
	if got := ecdb.MigrationsFor(dbport.EngineMySQL); got == nil {
		t.Fatal("expected MySQL migrations FS")
	}
}
