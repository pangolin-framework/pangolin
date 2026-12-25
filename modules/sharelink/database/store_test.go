package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	shdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type uowScopeProv struct{}

func (uowScopeProv) Kinds() []string { return []string{"tenant"} }
func (uowScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (uowScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteShareLinkStore(t *testing.T) {
	if _, err := shdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sh.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"sh": shdb.MigrationsFor(d.Engine)}), 4700007, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "sh", Directory: "sh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := shdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Hour)
	link := sharelink.Link{
		ID: "l1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", CreatedBy: "u1",
		ResourceType: "doc", ResourceID: "d1", AllowedActions: []string{"read"},
		TokenHash: sharelink.HashToken("tok1"), AllowAnonymous: true, MaxUses: 1,
		ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.Insert(ctx, link); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetByTokenHash(ctx, link.TokenHash)
	if err != nil || !ok || got.ID != "l1" {
		t.Fatalf("GetByTokenHash: %+v %v %v", got, ok, err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); !errors.Is(err, sharelink.ErrUsageExhausted) {
		t.Fatalf("expected ErrUsageExhausted, got %v", err)
	}
	if list, err := st.ListByOwner(ctx, "t1", "tenant", "t1", "doc", "d1"); err != nil || len(list) != 1 {
		t.Fatalf("ListByOwner: %+v %v", list, err)
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "l1", now); err != nil {
		t.Fatal(err)
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "missing", now); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(shdb.MigrationsFor(eng), "."); err != nil || len(entries) != 3 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
	// Barrier concurrency: 6 goroutines race to ConsumeUse on MaxUses=2 link -> exactly 2 succeed!
	concLink := link
	concLink.ID = "l-conc"
	concLink.TokenHash = sharelink.HashToken("tok-conc")
	concLink.MaxUses = 2
	if err := st.Insert(ctx, concLink); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCnt, exhCnt atomic.Int32
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := st.ConsumeUse(ctx, "l-conc", now)
			if err == nil {
				okCnt.Add(1)
			} else if errors.Is(err, sharelink.ErrUsageExhausted) {
				exhCnt.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if okCnt.Load() != 2 || exhCnt.Load() != 4 {
		t.Fatalf("concurrent ConsumeUse: ok=%d exhausted=%d want 2/4", okCnt.Load(), exhCnt.Load())
	}

	// Exercise UOW transaction routing + closed-UOW fail-closed on ALL methods!
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	sr, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, uowScopeProv{})
	scopedCtx, _ := sr.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	var closedCtx context.Context
	if err := mgr.Within(scopedCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		closedCtx = txCtx
		uLink := link
		uLink.ID = "l-uow"
		uLink.TokenHash = sharelink.HashToken("tok-uow")
		if err := st.Insert(txCtx, uLink); err != nil {
			return err
		}
		if _, err := st.ListByOwner(txCtx, "t1", "tenant", "t1", "doc", "d1"); err != nil {
			return err
		}
		if _, ok, err := st.GetByTokenHash(txCtx, uLink.TokenHash); err != nil || !ok {
			return errors.New("uow get failed")
		}
		if err := st.SetShortCodeHash(txCtx, "t1", "tenant", "t1", "l-uow", "sc-hash-uow"); err != nil {
			return err
		}
		if got, ok, err := st.GetByShortCodeHash(txCtx, "sc-hash-uow"); err != nil || !ok || got.ID != "l-uow" {
			return errors.New("uow GetByShortCodeHash failed")
		}
		if _, err := st.ConsumeUse(txCtx, "l-uow", now); err != nil {
			return err
		}
		if err := st.Revoke(txCtx, "t1", "tenant", "t1", "l-uow", now); err != nil {
			return err
		}
		// Idempotent second revoke returns nil.
		return st.Revoke(txCtx, "t1", "tenant", "t1", "l-uow", now)
	}); err != nil {
		t.Fatalf("UOW sharelink ops failed: %v", err)
	}
	// ShortCode operations outside UOW: set, get, missing, duplicate hash unique conflict.
	if err := st.SetShortCodeHash(ctx, "t1", "tenant", "t1", "missing", "sc-miss"); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("missing SetShortCodeHash = %v", err)
	}
	if err := st.SetShortCodeHash(ctx, "t1", "tenant", "t1", "l1", "sc-hash-uow"); !errors.Is(err, sharelink.ErrInvalid) {
		t.Fatalf("duplicate SetShortCodeHash = %v", err)
	}
	if got, ok, err := st.GetByShortCodeHash(ctx, "sc-hash-uow"); err != nil || !ok || got.ID != "l-uow" {
		t.Fatalf("GetByShortCodeHash = (%+v, %v, %v)", got, ok, err)
	}
	if _, ok, err := st.GetByShortCodeHash(ctx, "no-such-sc"); err != nil || ok {
		t.Fatalf("missing GetByShortCodeHash = (%v, %v)", ok, err)
	}
	// Insert with non-nil RevokedAt & nil ExpiresAt, ListByOwner with empty filters.
	revAt := now
	revLink := sharelink.Link{
		ID: "l-rev-init", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", CreatedBy: "u1",
		ResourceType: "doc", ResourceID: "d2", AllowedActions: []string{"read"},
		TokenHash: sharelink.HashToken("tok-rev-init"), RevokedAt: &revAt, CreatedAt: now,
	}
	if err := st.Insert(ctx, revLink); err != nil {
		t.Fatal(err)
	}
	if list, err := st.ListByOwner(ctx, "t1", "tenant", "t1", "", ""); err != nil || len(list) < 3 {
		t.Fatalf("ListByOwner all = (%d, %v)", len(list), err)
	}
	if err := st.Insert(closedCtx, link); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW Insert: %v", err)
	}
	if _, _, err := st.GetByTokenHash(closedCtx, "x"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW GetByTokenHash: %v", err)
	}
	if _, err := st.ConsumeUse(closedCtx, "l1", now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ConsumeUse: %v", err)
	}
	if err := st.Revoke(closedCtx, "t1", "tenant", "t1", "l1", now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW Revoke: %v", err)
	}
	if _, err := st.ListByOwner(closedCtx, "t1", "tenant", "t1", "", ""); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW ListByOwner: %v", err)
	}
	if err := st.SetShortCodeHash(closedCtx, "t1", "tenant", "t1", "l1", "h"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW SetShortCodeHash: %v", err)
	}
	if _, _, err := st.GetByShortCodeHash(closedCtx, "h"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW GetByShortCodeHash: %v", err)
	}
	// Exercise PostgreSQL SECURITY DEFINER function SQL branch cleanly.
	pgSt, _ := shdb.NewStore(res.Pool(), dbport.Dialect{Engine: dbport.EnginePostgres})
	_, _, _ = pgSt.GetByTokenHash(ctx, "h")
	_, _ = pgSt.ConsumeUse(ctx, "l1", now)
	_, _, _ = pgSt.GetByShortCodeHash(ctx, "h")
	// ConsumeUse on missing, revoked, and expired links.
	if _, err := st.ConsumeUse(ctx, "missing", now); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); !errors.Is(err, sharelink.ErrRevoked) {
		t.Fatal(err)
	}
	expLink := link
	expLink.ID = "l-exp"
	expLink.TokenHash = sharelink.HashToken("tok-exp")
	past := now.Add(-time.Minute)
	expLink.ExpiresAt = &past
	_ = st.Insert(ctx, expLink)
	if _, err := st.ConsumeUse(ctx, "l-exp", now); !errors.Is(err, sharelink.ErrExpired) {
		t.Fatal(err)
	}
	if _, ok, err := st.GetByTokenHash(ctx, "no-such-hash"); err != nil || ok {
		t.Fatal(ok, err)
	}
	// Closed DB errors.
	_ = res.Pool().Close()
	if _, _, err := st.GetByTokenHash(ctx, "x"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ConsumeUse(ctx, "l1", now); err == nil {
		t.Fatal("expected error")
	}
	if err := st.Revoke(ctx, "t1", "tenant", "t1", "l1", now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.ListByOwner(ctx, "t1", "tenant", "t1", "", ""); err == nil {
		t.Fatal("expected error")
	}
	if err := st.SetShortCodeHash(ctx, "t1", "tenant", "t1", "l1", "h"); err == nil {
		t.Fatal("expected error")
	}
	if _, _, err := st.GetByShortCodeHash(ctx, "h"); err == nil {
		t.Fatal("expected error")
	}
}
