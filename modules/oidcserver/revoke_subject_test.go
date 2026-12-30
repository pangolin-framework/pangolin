package oidcserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failedSession struct {
	op.Identity
	cause error
}

func (f failedSession) RevokeSession(context.Context, string, string, string) error { return f.cause }

func TestRevokeSubjectGrants(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "trev"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
	aud := audit.NewRecorder(n.d)
	cfg := op.Config{
		Tenant:          tenant,
		Issuer:          "https://id.test/t/" + tenant,
		Product:         "TestOP",
		UserAudience:    "https://api.test/user",
		ServiceAudience: "https://api.test/svc",
		Scopes:          []string{"profile"},
		Clock:           clk,
		Keys:            kr,
		Identity:        n.identity,
		UOW:             n.mgr,
		Store:           dbStore,
		Audit:           aud,
		Authorize:       func(context.Context, op.Access) error { return nil },
	}
	srv := must(op.New(ctx, cfg))
	challenges := identityadapter.ChallengeStore{Store: dbStore}
	if _, e := challenges.FindChallenge(ctx, "missing"); e == nil {
		t.Fatal("unbound challenge lookup")
	}
	if e := challenges.ConsumeChallenge(ctx, "missing"); e == nil {
		t.Fatal("unbound challenge consumption")
	}
	// An unbound operation must fail before reading or changing any link.
	if _, e := dbStore.IDs(ctx, "session", "", 100); e == nil {
		t.Fatal("unbound scan")
	}
	if _, _, e := dbStore.Read(ctx, "session", "s-alice"); e == nil {
		t.Fatal("unbound read")
	}
	if e := dbStore.Write(ctx, "session", "s-alice", 0, nil); e == nil {
		t.Fatal("unbound write")
	}
	if _, e := dbStore.Delete(ctx, "session", "s-alice", 1); e == nil {
		t.Fatal("unbound delete")
	}
	if e := dbStore.Lock(ctx, "session", "s-alice"); e == nil {
		t.Fatal("unbound lock")
	}

	bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
	}).Bind(ctx, scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}

	writeRec := func(c context.Context, kind, id string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := dbStore.Write(c, kind, id, 0, raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if _, e := challenges.FindChallenge(c, "missing"); !errors.Is(e, identity.ErrInvalidCredentials) {
			t.Fatal("missing challenge", e)
		}
		if e := challenges.ConsumeChallenge(c, "missing"); !errors.Is(e, identity.ErrInvalidCredentials) {
			t.Fatal("consumed missing challenge", e)
		}
		writeRec(c, "session", "s-alice", map[string]any{"Subject": "alice", "Session": "missing"})
		writeRec(c, "grant", "g-alice", g.Grant{ID: "g-alice", Subject: "alice", ClientID: "app1", Scopes: "openid"})
		writeRec(c, "grant", "g-bob", g.Grant{ID: "g-bob", Subject: "bob", ClientID: "app1", Scopes: "openid"})
		writeRec(c, "consent", "c-alice", map[string]any{"Client": "app1", "Subject": "alice", "Scopes": "openid", "Revoked": false})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	failure := errors.New("session store unavailable")
	cfg.Identity = failedSession{n.identity, failure}
	broken := must(op.New(ctx, cfg))
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if count, e := broken.RevokeSubjectGrants(c, "alice", "fail"); count != 0 || !errors.Is(e, failure) {
			t.Fatalf("partial result: %d %v", count, e)
		}
		return nil
	}); !errors.Is(err, failure) {
		t.Fatalf("expected rollback: %v", err)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		raw, v, e := dbStore.Read(c, "session", "s-alice")
		if e != nil || v != 1 {
			t.Fatalf("rollback left session at revision %d: %v", v, e)
		}
		if e := dbStore.Write(c, "session", "s-alice", v+1, raw); e == nil {
			t.Fatal("accepted stale session revision")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var revoked int
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		r, err := srv.RevokeSubjectGrants(c, "alice", "scim.deprovision")
		revoked = r
		return err
	}); err != nil {
		t.Fatalf("RevokeSubjectGrants: %v", err)
	}
	if revoked != 3 {
		t.Fatalf("revoked = %d, want 3 (grant + consent + missing session)", revoked)
	}
	retries := make(chan error, 6)
	for range cap(retries) {
		go func() {
			n, err := srv.RevokeSubjectGrants(ctx, "alice", "repeat")
			if n != 0 {
				err = errors.New("double revocation")
			}
			retries <- err
		}()
	}
	for range cap(retries) {
		if err := <-retries; err != nil {
			t.Fatal(err)
		}
	}
	n2, err := srv.RevokeSubjectGrants(ctx, "alice", "repeat")
	if err != nil || n2 != 0 {
		t.Fatalf("repeat = (%d, %v), want 0", n2, err)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		raw, rev, err := dbStore.Read(c, "grant", "g-bob")
		if err != nil || rev == 0 {
			t.Fatalf("bob grant missing: %d %v", rev, err)
		}
		var gr g.Grant
		if err := json.Unmarshal(raw, &gr); err != nil {
			t.Fatal(err)
		}
		if gr.RevokedAt != 0 {
			t.Fatalf("bob grant unexpectedly revoked: %+v", gr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeSubjectGrantsRejectsForeignScopeInRWUOW(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "trev-a"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
	srv := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: dbStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))

	// Cross-tenant RW UOW rejected.
	otherBound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "trev-b", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "trev-b", Kind: "tenant", ID: "trev-b"})
	if err != nil {
		t.Fatal(err)
	}
	err = n.mgr.Within(otherBound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		_, rerr := srv.RevokeSubjectGrants(c, "alice", "cross-tenant")
		return rerr
	})
	if err == nil {
		t.Fatal("expected error for cross-tenant RW UOW")
	}

	// Non-tenant scope kind (e.g. org) in same tenant rejected.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn}, orgScopeStub{})
	if err != nil {
		t.Fatal(err)
	}
	orgBound, err := reg.Bind(ctx, scope.ScopeRef{TenantID: tenant, Kind: "org", ID: "org-1"})
	if err != nil {
		t.Fatal(err)
	}
	err = n.mgr.Within(orgBound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		_, rerr := srv.RevokeSubjectGrants(c, "alice", "org-scope")
		return rerr
	})
	if err == nil {
		t.Fatal("expected error for non-tenant scope RW UOW")
	}
}

type orgScopeStub struct{}

func (orgScopeStub) Kinds() []string { return []string{"org"} }
func (orgScopeStub) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Principal: p, Ref: ref, AuthorityRevision: "v1"}, nil
}
func (orgScopeStub) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type readCountingStore struct {
	op.Store
	mu    sync.Mutex
	reads map[string]int
}

func (s *readCountingStore) Read(ctx context.Context, kind, id string) ([]byte, int64, error) {
	s.mu.Lock()
	if s.reads == nil {
		s.reads = map[string]int{}
	}
	s.reads[kind]++
	s.mu.Unlock()
	return s.Store.Read(ctx, kind, id)
}

func (s *readCountingStore) reset() {
	s.mu.Lock()
	s.reads = map[string]int{}
	s.mu.Unlock()
}

func (s *readCountingStore) total(kinds ...string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := 0
	for _, k := range kinds {
		sum += s.reads[k]
	}
	return sum
}

func TestRevokeSubjectGrantsIndexedAvoidsFullTenantScan(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "tidx"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op-idx.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
	spy := &readCountingStore{Store: dbStore}
	srv := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: spy, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
	}).Bind(ctx, scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}

	writeRec := func(c context.Context, kind, id string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := dbStore.Write(c, kind, id, 0, raw); err != nil {
			t.Fatal(err)
		}
	}
	nowUnix := clk.Now().Unix()
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		for i := range 150 {
			sub := fmt.Sprintf("other-user-%03d", i)
			gid := fmt.Sprintf("g-%03d", i)
			writeRec(c, "grant", gid, g.Grant{ID: gid, Subject: sub, ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
			writeRec(c, "consent", gid, map[string]any{"Client": "app1", "Subject": sub, "Scopes": "openid", "Revoked": false})
			writeRec(c, "session", fmt.Sprintf("s-%03d", i), map[string]any{"Subject": sub, "Session": fmt.Sprintf("ms-%03d", i), "expires_at": nowUnix + 3600})
		}
		writeRec(c, "grant", "g-target", g.Grant{ID: "g-target", Subject: "target-user", ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
		writeRec(c, "consent", "g-target", map[string]any{"Client": "app1", "Subject": "target-user", "Scopes": "openid", "Revoked": false})
		writeRec(c, "session", "s-target", map[string]any{"Subject": "target-user", "Session": "missing-target", "expires_at": nowUnix + 3600})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Trigger legacy backfill and index sealing via one RevokeSubjectGrants call.
	if n0, err := srv.RevokeSubjectGrants(ctx, "legacy-probe", "backfill"); err != nil || n0 != 0 {
		t.Fatalf("backfill probe = (%d, %v), want (0, nil)", n0, err)
	}
	// Fresh Cleanup sweep must retain all active sub_* index entries without deleting them.
	var cursor op.Cursor
	for range 200 {
		batch, err := srv.Cleanup(ctx, cursor, 100)
		if err != nil {
			t.Fatalf("Cleanup fresh: %v", err)
		}
		if batch.Next.Kind == "" {
			break
		}
		cursor = batch.Next
	}

	// Now RevokeSubjectGrants MUST use the index instead of scanning 150+ records.
	spy.reset()
	var revoked int
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		r, err := srv.RevokeSubjectGrants(c, "target-user", "scim.deprovision")
		revoked = r
		return err
	}); err != nil {
		t.Fatalf("RevokeSubjectGrants: %v", err)
	}
	if revoked != 3 {
		t.Fatalf("revoked = %d, want 3", revoked)
	}
	if got := spy.total("grant", "consent", "session"); got > 6 {
		t.Fatalf("RevokeSubjectGrants scanned %d records across grant/consent/session, want <= 6 (indexed O(K))", got)
	}

	// Advance clock past family + retention and verify Cleanup purges stale sub_* index entries.
	clk.Advance(10 * 24 * time.Hour)
	cursor = op.Cursor{}
	for range 400 {
		batch, err := srv.Cleanup(ctx, cursor, 100)
		if err != nil {
			t.Fatalf("Cleanup purge: %v", err)
		}
		if batch.Next.Kind == "" {
			break
		}
		cursor = batch.Next
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		for _, subKind := range []string{"sub_grant", "sub_consent", "sub_session"} {
			ids, err := dbStore.IDs(c, subKind, "", 10)
			if err != nil {
				return err
			}
			if len(ids) != 0 {
				t.Errorf("expected %s index entries purged by Cleanup, found %d", subKind, len(ids))
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
