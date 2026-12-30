package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

type stubCreatorAuthority struct{}

func (stubCreatorAuthority) CheckCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) (string, error) {
	return "1", nil
}
func (stubCreatorAuthority) AuthorizeCreator(context.Context, scope.ScopeRef, scope.PrincipalRef, ...string) (string, error) {
	return "1", nil
}

func TestStoreRevokeCreatorBoundByUser(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))

	var revokedIDs []string
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		Clock:            clk,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: stubCreatorAuthority{},
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			revokedIDs = append(revokedIDs, keyID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t1 := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	bindUser := func(uid string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: uid}, "t-1", true
		}
		reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		out, err := reg.Bind(ctx, t1)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	aliceCtx := bindUser("alice")
	bobCtx := bindUser("bob")

	var _ policy.Authorizer = allowAllAuthz{}
	cbAlice, err := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "alice-delegated",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	indepAlice, err := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "alice-independent",
		Mode:        apikey.AuthorityModeIndependentService,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cbBob, err := svc.Create(bobCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name:        "bob-delegated",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}

	n, err := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "scim.deprovision")
	if err != nil {
		t.Fatalf("RevokeCreatorBoundByUser: %v", err)
	}
	if n != 1 || len(revokedIDs) != 1 || revokedIDs[0] != cbAlice.Key.ID {
		t.Fatalf("revoked = (%d, %v), want 1 (%s)", n, revokedIDs, cbAlice.Key.ID)
	}
	// Repeating is a no-op.
	if n2, err := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "again"); err != nil || n2 != 0 {
		t.Fatalf("repeat revoke = (%d, %v), want 0", n2, err)
	}
	// Alice's independent key and Bob's creator-bound key stay active.
	if k, err := store.Get(ctx, t1, indepAlice.Key.ID); err != nil || k.RevokedAt != nil {
		t.Fatalf("independent key affected: %+v %v", k, err)
	}
	if k, err := store.Get(ctx, t1, cbBob.Key.ID); err != nil || k.RevokedAt != nil {
		t.Fatalf("bob key affected: %+v %v", k, err)
	}
	if k, err := store.Get(ctx, t1, cbAlice.Key.ID); err != nil || k.RevokedAt == nil || k.RevokeReason != "scim.deprovision" {
		t.Fatalf("alice creator_bound key not revoked properly: %+v %v", k, err)
	}
}

func TestStoreRevokeCreatorBoundByUserReadOnlyUOWAndConcurrentRace(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "revoke_race.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	_ = Store{res.Pool(), res.Dialect()}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      30 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	cacheStore, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		hookedIDs  = map[string]int{}
		issuedByID = map[string]string{}
	)
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		Clock:            clk,
		Cache:            cacheStore,
		CacheTTL:         time.Minute,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound},
		CreatorAuthority: stubCreatorAuthority{},
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			mu.Lock()
			hookedIDs[keyID]++
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t1 := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx, err := reg.Bind(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}

	seed, err := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
		Name: "seed", Mode: apikey.AuthorityModeCreatorBound, Permissions: []string{"books.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	issuedByID[seed.Key.ID] = seed.Secret
	// Warm cache for seed key.
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: seed.Secret}); err != nil {
		t.Fatal(err)
	}

	// 1. Inside ReadOnly UOW, RevokeCreatorBoundByUser must fail closed without revoking.
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly}, func(roCtx context.Context) error {
		_, rerr := svc.RevokeCreatorBoundByUser(roCtx, "t-1", "alice", "readonly-attempt")
		return rerr
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("ReadOnly RevokeCreatorBoundByUser err = %v, want ErrReadOnly", err)
	}
	if k, gerr := store.Get(ctx, t1, seed.Key.ID); gerr != nil || k.RevokedAt != nil {
		t.Fatalf("ReadOnly UOW mutated key: %+v %v", k, gerr)
	}

	// 2. Concurrent creates + RevokeCreatorBoundByUser: every revoked row in DB must have fired OnRevoked and invalidated cache.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			var issued apikey.IssuedKey
			_ = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				k, cerr := svc.Create(txCtx, allowAllAuthz{}, apikey.CreateRequest{
					Name: fmt.Sprintf("race-%d", idx), Mode: apikey.AuthorityModeCreatorBound, Permissions: []string{"books.read"},
				})
				if cerr == nil {
					issued = k
				}
				return cerr
			})
			if issued.Key.ID != "" {
				mu.Lock()
				issuedByID[issued.Key.ID] = issued.Secret
				mu.Unlock()
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
			_, rerr := svc.RevokeCreatorBoundByUser(txCtx, "t-1", "alice", "concurrent-offboard")
			return rerr
		}); err != nil {
			t.Errorf("concurrent RevokeCreatorBoundByUser: %v (cause: %v)", err, errors.Unwrap(err))
		}
	}()
	close(start)
	wg.Wait()

	keys, err := store.List(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.RevokedAt == nil {
			continue
		}
		mu.Lock()
		hooks := hookedIDs[k.ID]
		secret := issuedByID[k.ID]
		mu.Unlock()
		if hooks != 1 {
			t.Errorf("revoked key %s had OnRevoked count=%d, want 1", k.ID, hooks)
		}
		if secret != "" {
			if _, verr := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: secret}); !errors.Is(verr, secid.ErrUnauthenticated) {
				t.Errorf("revoked key %s still verified: %v", k.ID, verr)
			}
		}
	}

	// 3. Error branches: canceled context, unsupported dialect, and closed DB.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.RevokeCreatorBoundByUser(canceled, "t-1", "alice", "canceled", clk.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RevokeCreatorBoundByUser = %v, want context.Canceled", err)
	}
	badDialect := &Store{DB: res.Pool(), Dialect: dbport.Dialect{Engine: "unknown", Placeholder: func(int) string { return "?" }, Identifier: func(p ...string) string { return p[0] }}}
	if _, err := badDialect.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "bad-dialect", clk.Now()); err == nil {
		t.Fatal("expected error for unsupported dialect")
	}
	closedRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "closed.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	closedStore, err := NewStore(closedRes.Pool(), closedRes.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	_ = closedRes.Pool().Close()
	if _, err := closedStore.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "closed", clk.Now()); err == nil {
		t.Fatal("expected error on closed DB")
	}
}

type noProgressExec struct {
	queryExec
	row     apikey.APIKey
	queries int
}

func (n *noProgressExec) queryWrite(context.Context, string, ...any) (sqlRows, error) {
	n.queries++
	return &oneKeyRows{k: n.row}, nil
}

func (n *noProgressExec) exec(context.Context, string, ...any) (int64, error) {
	return 0, nil
}

type oneKeyRows struct {
	k    apikey.APIKey
	done bool
}

func (r *oneKeyRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *oneKeyRows) Scan(dest ...any) error {
	*(dest[0].(*string)) = r.k.ID
	*(dest[1].(*string)) = r.k.Scope.TenantID
	*(dest[2].(*string)) = r.k.Scope.Kind
	*(dest[3].(*string)) = r.k.Scope.ID
	*(dest[4].(*string)) = r.k.Name
	*(dest[5].(*string)) = r.k.Prefix
	*(dest[6].(*string)) = r.k.SecretHash
	dest[7].(*sql.NullString).Valid = false
	*(dest[8].(*any)) = nil
	*(dest[9].(*string)) = r.k.Creator.Kind
	*(dest[10].(*string)) = r.k.Creator.ID
	*(dest[11].(*string)) = string(r.k.AuthorityMode)
	*(dest[12].(*string)) = `["books.read"]`
	*(dest[13].(*any)) = nil
	*(dest[14].(*any)) = nil
	*(dest[15].(*any)) = nil
	*(dest[16].(*string)) = ""
	*(dest[17].(*any)) = nil
	*(dest[18].(*any)) = r.k.CreatedAt
	*(dest[19].(*any)) = r.k.UpdatedAt
	return nil
}

func (r *oneKeyRows) Close()     {}
func (r *oneKeyRows) Err() error { return nil }

func TestStoreRevokeCreatorBoundByUserStandaloneSQLiteConcurrencyAndNoProgress(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "standalone_race.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"apikey": MigrationsFor(dbport.EngineSQLite),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	_ = Store{res.Pool(), res.Dialect()}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      30 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	cacheStore, err := kcache.NewMemory(256, clk)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		hookedIDs  = map[string]int{}
		issuedKeys = map[string]string{}
	)
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		Clock:            clk,
		Cache:            cacheStore,
		CacheTTL:         time.Minute,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound},
		CreatorAuthority: stubCreatorAuthority{},
		OnRevoked: func(_ context.Context, _ scope.ScopeRef, keyID string) {
			mu.Lock()
			hookedIDs[keyID]++
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t1 := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx, err := reg.Bind(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}

	// Standalone (!inUOW) writers (Create, Rotate, Verify/TouchLastUsed) + UOW writer racing standalone RevokeCreatorBoundByUser.
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	recordErr := func(err error) {
		if err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
	}

	for w := range 3 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			for i := range 6 {
				issued, cerr := svc.Create(aliceCtx, allowAllAuthz{}, apikey.CreateRequest{
					Name: fmt.Sprintf("st-%d-%d", idx, i), Mode: apikey.AuthorityModeCreatorBound, Permissions: []string{"books.read"},
				})
				if cerr != nil {
					recordErr(fmt.Errorf("standalone Create: %w", cerr))
					continue
				}
				mu.Lock()
				issuedKeys[issued.Key.ID] = issued.Secret
				mu.Unlock()
				if i%3 == 0 {
					if rot, rerr := svc.Rotate(aliceCtx, allowAllAuthz{}, issued.Key.ID, time.Minute); rerr == nil {
						mu.Lock()
						issuedKeys[rot.Key.ID] = rot.Secret
						mu.Unlock()
					} else if !errors.Is(rerr, apikey.ErrRevoked) && !errors.Is(rerr, apikey.ErrConflict) {
						recordErr(fmt.Errorf("standalone Rotate: %w", rerr))
					}
				}
				_, _ = svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret})
			}
		}(w)
	}
	for w := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			for i := range 5 {
				var issued apikey.IssuedKey
				uerr := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
					k, cerr := svc.Create(txCtx, allowAllAuthz{}, apikey.CreateRequest{
						Name: fmt.Sprintf("uow-%d-%d", idx, i), Mode: apikey.AuthorityModeCreatorBound, Permissions: []string{"books.read"},
					})
					if cerr == nil {
						issued = k
					}
					return cerr
				})
				if uerr != nil {
					recordErr(fmt.Errorf("uow Create: %w (cause: %v)", uerr, errors.Unwrap(uerr)))
					continue
				}
				mu.Lock()
				issuedKeys[issued.Key.ID] = issued.Secret
				mu.Unlock()
			}
		}(w)
	}
	for r := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			for i := range 5 {
				if _, rerr := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", fmt.Sprintf("offboard-%d-%d", idx, i)); rerr != nil {
					recordErr(fmt.Errorf("standalone RevokeCreatorBoundByUser: %w", rerr))
				}
			}
		}(r)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Errorf("concurrent error: %v", e)
	}

	if _, err := svc.RevokeCreatorBoundByUser(ctx, "t-1", "alice", "final-sweep"); err != nil {
		t.Fatalf("final RevokeCreatorBoundByUser: %v", err)
	}
	keys, err := store.List(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.RevokedAt == nil {
			t.Errorf("key %s remained active after final sweep", k.ID)
			continue
		}
		mu.Lock()
		hooks := hookedIDs[k.ID]
		secret := issuedKeys[k.ID]
		mu.Unlock()
		if hooks != 1 {
			t.Errorf("revoked key %s OnRevoked count=%d, want 1", k.ID, hooks)
		}
		if secret != "" {
			if _, verr := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: secret}); !errors.Is(verr, secid.ErrUnauthenticated) {
				t.Errorf("revoked key %s still verified: %v", k.ID, verr)
			}
		}
	}

	// Part B: No-progress guard stops infinite loop promptly.
	now := clk.Now().UTC()
	fakeExec := &noProgressExec{row: apikey.APIKey{
		ID: "k-stuck", Scope: t1, Name: "stuck", Prefix: "pk", SecretHash: "h1",
		Creator: scope.PrincipalRef{Kind: "user", ID: "alice"}, AuthorityMode: apikey.AuthorityModeCreatorBound,
		CreatedAt: now, UpdatedAt: now,
	}}
	if _, err := store.revokeCreatorBoundWith(ctx, fakeExec, "sel", "upd", "t-1", "alice", "reason", dbport.TimestampParam(res.Dialect(), now)); !errors.Is(err, apikey.ErrConflict) {
		t.Fatalf("no-progress revoke err = %v, want ErrConflict", err)
	}
	if fakeExec.queries < 2 || fakeExec.queries > 5 {
		t.Fatalf("no-progress queries = %d, want bounded retry in [2,5]", fakeExec.queries)
	}
}
