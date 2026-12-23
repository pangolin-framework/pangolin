package portability_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type loginSigningFailure struct {
	keyring.KeyRing
	cause error
}

func (f loginSigningFailure) Active(context.Context, string) (keyring.Key, error) {
	return keyring.Key{}, f.cause
}

// An extra unique index on this disposable fixture makes all but one
// refresh INSERT fail, while every session INSERT has distinct values.
// No mocked store and no change to the production schema are needed.
func checkLoginRollback(t *testing.T, h engineHarness, cfg modid.Config, mgr uow.UnitOfWorkManager, bound context.Context, tenant string) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	svc, err := modid.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := modid.LoginRequest{TenantID: tenant, Identifier: "login-probe@example.com", Password: "Password123!"}
	acc, err := svc.Register(ctx, modid.RegisterRequest{TenantID: tenant, Email: req.Identifier, Password: req.Password})
	if err != nil {
		t.Fatal(err)
	}
	d := h.Resource.Dialect()
	refresh := d.Table("pangolin_identity", "refresh_tokens")
	sessions := d.Table("pangolin_identity", "sessions")
	const idx = "login_probe_one_refresh"
	drop := "DROP INDEX " + idx
	switch d.Engine {
	case db.EnginePostgres:
		drop = "DROP INDEX pangolin_identity." + idx
	case db.EngineMySQL:
		drop += " ON " + refresh
	}
	if _, err = h.AdminDB.ExecContext(ctx, "CREATE UNIQUE INDEX "+idx+" ON "+refresh+"(tenant_id, account_id)"); err != nil {
		t.Fatal(err)
	}
	remove := func() {
		if drop == "" {
			return
		}
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := h.AdminDB.ExecContext(cleanup, drop); err != nil {
			t.Error(err)
			return
		}
		drop = ""
	}
	defer remove()
	check := func(want int) {
		t.Helper()
		// Read committed state outside any login UOW. Count revoked rows too.
		conn, e := h.AdminDB.Conn(ctx)
		if e != nil {
			t.Fatal(e)
		}
		defer conn.Close()
		for _, table := range []string{sessions, refresh} {
			var count int
			q := "SELECT COUNT(*) FROM " + table + " WHERE tenant_id=" + d.Placeholder(1) + " AND account_id=" + d.Placeholder(2)
			if e := conn.QueryRowContext(ctx, q, tenant, acc.ID).Scan(&count); e != nil {
				t.Fatal(e)
			}
			if count != want {
				t.Errorf("%s committed %d, want %d", table, count, want)
			}
		}
		events, e := cfg.Store.ListSecurityEvents(ctx, tenant, acc.ID, 100)
		if e != nil {
			t.Fatal(e)
		}
		successes := 0
		for _, event := range events {
			if event.Kind == "login.succeeded" {
				successes++
			}
		}
		if successes != want {
			t.Errorf("login.succeeded=%d, want %d", successes, want)
		}
	}
	failed := func(tokens modid.AuthTokens, err error) {
		t.Helper()
		if !db.IsUniqueViolation(err) {
			t.Errorf("wanted refresh unique violation, got %v", err)
		}
		if tokens.SessionID != "" || tokens.SessionToken != "" || tokens.AccessToken != "" || tokens.RefreshToken != "" {
			t.Error("failed login returned credentials")
		}
	}
	// Two store instances ensure that a single process-local mutex cannot
	// make the losing logins appear atomic.
	other := cfg
	other.Store, err = iddb.NewStore(h.AuthorityDB, d)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := modid.NewService(other)
	if err != nil {
		t.Fatal(err)
	}
	clients := [2]*modid.Service{svc, peer}
	const workers = 12
	gate := make(chan struct{})
	type result struct {
		tokens modid.AuthTokens
		err    error
	}
	results := make(chan result, workers)
	var ready sync.WaitGroup
	ready.Add(workers)
	for i := range workers {
		go func() {
			ready.Done()
			<-gate
			tok, e := clients[i%len(clients)].Login(ctx, req)
			results <- result{tok, e}
		}()
	}
	ready.Wait()
	close(gate)
	var winner modid.AuthTokens
	winners := 0
	for range workers {
		res := <-results
		if res.err != nil {
			failed(res.tokens, res.err)
			continue
		}
		winner = res.tokens
		winners++
	}
	if winners != 1 || winner.RefreshToken == "" {
		t.Fatalf("successful logins=%d", winners)
	}
	t.Logf("%d concurrent logins, %d committed, %d rejected", workers, winners, workers-winners)
	check(1)
	failed(svc.Login(ctx, req))
	failed(svc.IssueTokensForExternalLogin(ctx, tenant, acc.ID, "oidc", "", ""))
	check(1)
	rw := uow.Options{Mode: uow.ReadWrite}
	for _, swallow := range []bool{false, true} {
		err = mgr.Within(bound, rw, func(c context.Context) error {
			tok, e := svc.Login(c, req)
			failed(tok, e)
			if swallow {
				return nil
			}
			return e
		})
		if err == nil || !db.IsUniqueViolation(err) {
			t.Errorf("refresh failure escaped rollback swallow=%v: %v", swallow, err)
		}
		check(1)
	}
	remove()
	// A signing failure must happen before either credential becomes durable.
	sentinel := errors.New("signing key unavailable")
	noKey := cfg
	noKey.KeyRing = loginSigningFailure{cfg.KeyRing, sentinel}
	broken, e := modid.NewService(noKey)
	if e != nil {
		t.Fatal(e)
	}
	if tok, e := broken.Login(ctx, req); !errors.Is(e, sentinel) || tok.SessionID != "" || tok.AccessToken != "" || tok.RefreshToken != "" || tok.SessionToken != "" {
		t.Fatalf("signing failure: %v", e)
	}
	check(1)
	err = mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		_, e := svc.Login(c, req)
		return e
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("read-only login: %v", err)
	}
	check(1)
	// Successful issuance must still belong to the caller's UOW.
	abort := errors.New("abort outer login")
	err = mgr.Within(bound, rw, func(c context.Context) error {
		tokens, e := svc.Login(c, req)
		if e != nil {
			return e
		}
		if _, e = cfg.Store.GetSession(c, tenant, tokens.SessionID); e != nil {
			return e
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(1)
	if err = mgr.Within(bound, rw, func(c context.Context) error {
		_, e := svc.Login(c, req)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	check(2)
	if _, err = peer.Login(ctx, req); err != nil {
		t.Fatal(err)
	}
	check(3)
	// The winning session and its refresh token were not revoked as compensation.
	rotated, err := svc.Refresh(ctx, winner.RefreshToken, "")
	if err != nil || rotated.SessionID != winner.SessionID {
		t.Fatalf("winner refresh failed: %v", err)
	}
}
