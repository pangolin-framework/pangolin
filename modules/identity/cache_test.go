package identity_test

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyIdentityStore struct {
	identity.Store
	accReads      atomic.Int32
	sessReads     atomic.Int32
	sessHashReads atomic.Int32
}

func (s *spyIdentityStore) GetAccount(ctx context.Context, tid, aid string) (identity.Account, error) {
	s.accReads.Add(1)
	return s.Store.GetAccount(ctx, tid, aid)
}
func (s *spyIdentityStore) GetSession(ctx context.Context, tid, sid string) (identity.Session, error) {
	s.sessReads.Add(1)
	return s.Store.GetSession(ctx, tid, sid)
}
func (s *spyIdentityStore) GetSessionByTokenHash(ctx context.Context, h string) (identity.Session, error) {
	s.sessHashReads.Add(1)
	return s.Store.GetSessionByTokenHash(ctx, h)
}

type capturingCache struct {
	inner  *kcache.Memory
	values [][]byte
}

func (c *capturingCache) Backend() string { return "redis" }
func (c *capturingCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *capturingCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.values = append(c.values, append([]byte(nil), v...))
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *capturingCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.inner.Delete(ctx, k)
}
func (c *capturingCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *capturingCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *capturingCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	for _, it := range items {
		c.values = append(c.values, append([]byte(nil), it.Value...))
	}
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *capturingCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, load)
}

func TestIdentityCacheRedactionHitsAndImmediateRevocation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	spy := &spyIdentityStore{Store: baseStore}
	memRing, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	rawCache, _ := kcache.NewMemory(64, clk)
	capCache := &capturingCache{inner: rawCache}

	svc, err := identity.NewService(identity.Config{
		Store:    spy,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Cache:    capCache,
		CacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t1",
		Email:    "alice@example.com",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "alice@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}

	// First VerifySession populates cache; second hits cache with 0 DB reads.
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err != nil {
		t.Fatal(err)
	}
	shBefore := spy.sessHashReads.Load()
	accBefore := spy.accReads.Load()
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err != nil {
		t.Fatal(err)
	}
	if spy.sessHashReads.Load() != shBefore || spy.accReads.Load() != accBefore {
		t.Fatalf("expected VerifySession cache hit: sessHash %d->%d acc %d->%d", shBefore, spy.sessHashReads.Load(), accBefore, spy.accReads.Load())
	}

	// SECURITY: Verify no password hash, TOTP secret, or plaintext token enters cache.
	storedAcc, _ := baseStore.GetAccount(ctx, "t1", acc.ID)
	for _, raw := range capCache.values {
		if bytes.Contains(raw, []byte(storedAcc.PasswordHash)) || bytes.Contains(raw, []byte(tokens.SessionToken)) {
			t.Fatal("SECURITY VIOLATION: secret password hash or plaintext session token stored in cache!")
		}
		if bytes.Contains(raw, []byte("password_hash")) || bytes.Contains(raw, []byte("token_hash")) {
			t.Fatal("SECURITY VIOLATION: sensitive field key present in identity cache snapshot!")
		}
	}

	// Suspend account immediately invalidates cached account snapshot.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	admCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if _, err := svc.SuspendAccount(admCtx, allowAll{}, acc.ID, "policy"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err == nil {
		t.Fatal("suspended account session must be rejected immediately")
	}
}
