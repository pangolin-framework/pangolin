package oidcserver_test

import (
	"context"
	"crypto/sha256"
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
	"github.com/pangolin-framework/pangolin/persistence/database"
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

func shaPrefix32(v string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(v)))[:32] + ":"
}

func TestRevokeSubjectGrantsMultiCallBackfillOverBudget(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "tbf500"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op-bf500.db"), kr)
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
		for i := range 220 {
			sub := fmt.Sprintf("other-%03d", i)
			gid := fmt.Sprintf("g-%03d", i)
			writeRec(c, "grant", gid, g.Grant{ID: gid, Subject: sub, ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
			writeRec(c, "consent", gid, map[string]any{"Client": "app1", "Subject": sub, "Scopes": "openid", "Revoked": false})
			writeRec(c, "session", fmt.Sprintf("s-%03d", i), map[string]any{"Subject": sub, "Session": fmt.Sprintf("ms-%03d", i), "expires_at": nowUnix + 3600})
		}
		for _, tgt := range []string{"target-1", "target-2", "target-3"} {
			gid := "g-" + tgt
			writeRec(c, "grant", gid, g.Grant{ID: gid, Subject: tgt, ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
			writeRec(c, "consent", gid, map[string]any{"Client": "app1", "Subject": tgt, "Scopes": "openid", "Revoked": false})
			writeRec(c, "session", "s-"+tgt, map[string]any{"Subject": tgt, "Session": "missing-" + tgt, "expires_at": nowUnix + 3600})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	inspectIndex := func() (total int, stateRev int64, ready bool) {
		t.Helper()
		if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
			for _, subKind := range []string{"sub_grant", "sub_consent", "sub_session"} {
				ids, err := dbStore.IDs(c, subKind, "", 1000)
				if err != nil {
					return err
				}
				total += len(ids)
			}
			raw, rev, err := dbStore.Read(c, "index_state", "subject_index_v1")
			if err != nil {
				return err
			}
			stateRev = rev
			if rev > 0 {
				var st struct {
					Ready bool `json:"ready"`
				}
				if err := json.Unmarshal(raw, &st); err != nil {
					return err
				}
				ready = st.Ready
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return total, stateRev, ready
	}

	// Call 1: revokes target-1 (3), backfills 500 entries, does NOT seal yet.
	if n1, err := srv.RevokeSubjectGrants(ctx, "target-1", "r1"); err != nil || n1 != 3 {
		t.Fatalf("call 1 = (%d, %v), want (3, nil)", n1, err)
	}
	total1, rev1, ready1 := inspectIndex()
	if total1 != 500 || rev1 != 0 || ready1 {
		t.Fatalf("after call 1: total=%d rev=%d ready=%v, want total=500 rev=0 ready=false", total1, rev1, ready1)
	}

	// Call 2: revokes target-2 (3), advances past 500 and seals index Ready=true.
	if n2, err := srv.RevokeSubjectGrants(ctx, "target-2", "r2"); err != nil || n2 != 3 {
		t.Fatalf("call 2 = (%d, %v), want (3, nil)", n2, err)
	}
	total2, rev2, ready2 := inspectIndex()
	if total2 != 663 || rev2 == 0 || !ready2 {
		t.Fatalf("after call 2: total=%d rev=%d ready=%v, want total=663 rev>0 ready=true", total2, rev2, ready2)
	}

	// Call 3: uses sealed index O(K) for target-3.
	spy.reset()
	var n3 int
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		var rerr error
		n3, rerr = srv.RevokeSubjectGrants(c, "target-3", "r3")
		return rerr
	}); err != nil {
		t.Fatalf("call 3 err: %v", err)
	}
	if n3 != 3 {
		t.Fatalf("call 3 revoked=%d, want 3", n3)
	}
	if got := spy.total("grant", "consent", "session"); got > 6 {
		t.Fatalf("call 3 scanned %d records across grant/consent/session, want <= 6", got)
	}
}

func TestRevokeSubjectGrantsScanIndexPreservesCollidingPrefixOtherSubject(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "tcoll"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op-coll.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
	srv := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: dbStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
	}).Bind(ctx, scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}

	bobKey := shaPrefix32("alice") + "ffffffffffffffffffffffffffffffff"
	aliceOrphanKey := shaPrefix32("alice") + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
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
		writeRec(c, "index_state", "subject_index_v1", map[string]any{"ready": true})
		writeRec(c, "grant", "g-bob", g.Grant{ID: "g-bob", Subject: "bob", ClientID: "app1", Scopes: "openid"})
		writeRec(c, "sub_grant", bobKey, map[string]any{"id": "g-bob", "sub": "bob"})
		writeRec(c, "sub_grant", aliceOrphanKey, map[string]any{"id": "g-missing", "sub": "alice"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if r, err := srv.RevokeSubjectGrants(ctx, "alice", "collision"); err != nil || r != 0 {
		t.Fatalf("RevokeSubjectGrants(alice) = (%d, %v), want (0, nil)", r, err)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		raw, rev, err := dbStore.Read(c, "grant", "g-bob")
		if err != nil || rev == 0 {
			t.Fatalf("bob grant missing: rev=%d err=%v", rev, err)
		}
		var gr g.Grant
		if err := json.Unmarshal(raw, &gr); err != nil {
			return err
		}
		if gr.RevokedAt != 0 {
			t.Fatalf("bob grant unexpectedly revoked: %+v", gr)
		}
		if _, rev, err := dbStore.Read(c, "sub_grant", bobKey); err != nil || rev == 0 {
			t.Fatalf("bob colliding-prefix sub_grant index deleted: rev=%d err=%v", rev, err)
		}
		if _, rev, err := dbStore.Read(c, "sub_grant", aliceOrphanKey); err != nil || rev != 0 {
			t.Fatalf("alice orphan sub_grant index retained: rev=%d err=%v", rev, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type faultInjectStore struct {
	op.Store
	mu          sync.Mutex
	onWriteHook func(kind, id string, rev int64) error
}

func (s *faultInjectStore) Write(ctx context.Context, kind, id string, rev int64, data []byte) error {
	s.mu.Lock()
	hook := s.onWriteHook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(kind, id, rev); err != nil {
			return err
		}
	}
	return s.Store.Write(ctx, kind, id, rev, data)
}

func TestRevokeSubjectGrantsConcurrentInitialBackfillAndSaveError(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "trace"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op-race.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
	bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, tenant, true
	}).Bind(ctx, scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		raw, _ := json.Marshal(g.Grant{ID: "g-legacy", Subject: "bob", ClientID: "app1", Scopes: "openid"})
		return dbStore.Write(c, "grant", "g-legacy", 0, raw)
	}); err != nil {
		t.Fatal(err)
	}

	// Part B first (before sealing): non-conflict Write error on index_state must propagate, not be swallowed.
	errKeyringOffline := errors.New("keyring offline")
	errStore := &faultInjectStore{
		Store: dbStore,
		onWriteHook: func(kind, _ string, _ int64) error {
			if kind == "index_state" {
				return errKeyringOffline
			}
			return nil
		},
	}
	srvErr := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: errStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	if _, err := srvErr.RevokeSubjectGrants(ctx, "nobody", "save-err"); !errors.Is(err, errKeyringOffline) {
		t.Fatalf("expected errKeyringOffline to propagate, got %v", err)
	}

	// Part A1: simulated unique violation on initial sub_grant and index_state inserts inside outer RW UOW must not poison root UOW.
	var (
		subOnce   bool
		stateOnce bool
		raceMu    sync.Mutex
	)
	raceStore := &faultInjectStore{
		Store: dbStore,
		onWriteHook: func(kind, _ string, rev int64) error {
			raceMu.Lock()
			defer raceMu.Unlock()
			if kind == "sub_grant" && rev == 0 && !subOnce {
				subOnce = true
				return database.ErrUniqueViolation
			}
			if kind == "index_state" && rev == 0 && !stateOnce {
				stateOnce = true
				return database.ErrUniqueViolation
			}
			return nil
		},
	}
	srvRace := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: raceStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		_, rerr := srvRace.RevokeSubjectGrants(c, "nobody", "unique-race")
		return rerr
	}); err != nil {
		t.Fatalf("outer RW UOW poisoned by simulated unique race: %v", err)
	}

	// Part A2: 6 goroutines concurrently enter initial backfill inside outer RW UOWs.
	srv := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: dbStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
				_, rerr := srv.RevokeSubjectGrants(c, "nobody", "concurrent-init")
				return rerr
			})
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Errorf("concurrent initial backfill err: %v", e)
		}
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		raw, rev, err := dbStore.Read(c, "index_state", "subject_index_v1")
		if err != nil || rev == 0 {
			t.Fatalf("index_state not sealed: rev=%d err=%v", rev, err)
		}
		var st struct {
			Ready bool `json:"ready"`
		}
		if err := json.Unmarshal(raw, &st); err != nil || !st.Ready {
			t.Fatalf("index_state=%s err=%v, want ready=true", raw, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeSubjectGrantsBackfillCollisionStormExceedingMaxNestedCount(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	tenant := "tstorm"
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgHS256,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		"oidc." + tenant:                  keyring.AlgRS256,
		"oidc.records." + tenant:          keyring.AlgAES256GCM,
	})))
	n := openNode(t, "sqlite", filepath.Join(t.TempDir(), "op-storm.db"), kr)
	enc := must(keyring.NewAESGCMEncryptor(kr, true))
	dbStore := must(opdb.New(n.d, enc))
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
		for i := range 200 {
			sub := fmt.Sprintf("other-%03d", i)
			gid := fmt.Sprintf("g-%03d", i)
			writeRec(c, "grant", gid, g.Grant{ID: gid, Subject: sub, ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
		}
		writeRec(c, "grant", "g-z-alice", g.Grant{ID: "g-z-alice", Subject: "alice", ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
		writeRec(c, "consent", "g-z-alice", map[string]any{"Client": "app1", "Subject": "alice", "Scopes": "openid", "Revoked": false})
		writeRec(c, "session", "s-z-alice", map[string]any{"Subject": "alice", "Session": "missing-alice", "expires_at": nowUnix + 3600})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Storm of >128 consecutive unique violations on sub_grant must NOT abort outer RW UOW or skip alice's revocation.
	stormStore := &faultInjectStore{
		Store: dbStore,
		onWriteHook: func(kind, _ string, rev int64) error {
			if kind == "sub_grant" && rev == 0 {
				return database.ErrUniqueViolation
			}
			return nil
		},
	}
	srvStorm := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: stormStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	var revoked int
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		var rerr error
		revoked, rerr = srvStorm.RevokeSubjectGrants(c, "alice", "scim.user.deleted")
		return rerr
	}); err != nil {
		t.Fatalf("collision storm aborted outer RW UOW: %v", err)
	}
	if revoked != 3 {
		t.Fatalf("revoked = %d, want 3", revoked)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		rawG, revG, err := dbStore.Read(c, "grant", "g-z-alice")
		if err != nil || revG == 0 {
			t.Fatalf("alice grant read: rev=%d err=%v", revG, err)
		}
		var gr g.Grant
		if err := json.Unmarshal(rawG, &gr); err != nil || gr.RevokedAt == 0 {
			t.Fatalf("alice grant not revoked: %+v err=%v", gr, err)
		}
		rawC, revC, err := dbStore.Read(c, "consent", "g-z-alice")
		if err != nil || revC == 0 {
			t.Fatalf("alice consent read: rev=%d err=%v", revC, err)
		}
		var con struct {
			Revoked bool `json:"Revoked"`
		}
		if err := json.Unmarshal(rawC, &con); err != nil || !con.Revoked {
			t.Fatalf("alice consent not revoked: %+v err=%v", con, err)
		}
		rawS, revS, err := dbStore.Read(c, "session", "s-z-alice")
		if err != nil || revS == 0 {
			t.Fatalf("alice session read: rev=%d err=%v", revS, err)
		}
		var sess struct {
			Revoked bool `json:"Revoked"`
		}
		if err := json.Unmarshal(rawS, &sess); err != nil || !sess.Revoked {
			t.Fatalf("alice session not revoked: %+v err=%v", sess, err)
		}
		if _, rev, err := dbStore.Read(c, "index_state", "subject_index_v1"); err != nil || rev != 0 {
			t.Fatalf("index_state prematurely sealed during deferred backfill: rev=%d err=%v", rev, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Non-conflict storage error during batch flush must still fail closed.
	errStorageOffline := errors.New("storage offline")
	failStore := &faultInjectStore{
		Store: dbStore,
		onWriteHook: func(kind, _ string, rev int64) error {
			if kind == "sub_grant" && rev == 0 {
				return errStorageOffline
			}
			return nil
		},
	}
	srvFail := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: n.mgr, Store: failStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	if _, err := srvFail.RevokeSubjectGrants(ctx, "nobody", "storage-err"); !errors.Is(err, errStorageOffline) {
		t.Fatalf("expected errStorageOffline to fail closed, got %v", err)
	}

	// 3. Pre-exhausted root MaxNestedCount (2) still revokes target bob without failing on ErrDepthExceeded.
	tightDefaults := n.defaults
	tightDefaults.MaxNestedCount = 2
	tightMgr := must(uow.NewManager(n.res, tightDefaults))
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		writeRec(c, "grant", "g-z-bob", g.Grant{ID: "g-z-bob", Subject: "bob", ClientID: "app1", Scopes: "openid", CreatedAt: int(nowUnix)})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srvTight := must(op.New(ctx, op.Config{
		Tenant: tenant, Issuer: "https://id.test/t/" + tenant, Product: "TestOP",
		UserAudience: "https://api.test/user", ServiceAudience: "https://api.test/svc",
		Scopes: []string{"profile"}, Clock: clk, Keys: kr, Identity: n.identity,
		UOW: tightMgr, Store: dbStore, Audit: audit.NewRecorder(n.d),
		Authorize: func(context.Context, op.Access) error { return nil },
	}))
	var bobRevoked int
	if err := tightMgr.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		for range 2 {
			if err := tightMgr.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested}, func(context.Context) error {
				return nil
			}); err != nil {
				return err
			}
		}
		var rerr error
		bobRevoked, rerr = srvTight.RevokeSubjectGrants(c, "bob", "tight-nested")
		return rerr
	}); err != nil {
		t.Fatalf("pre-exhausted MaxNestedCount aborted RevokeSubjectGrants: %v", err)
	}
	if bobRevoked != 1 {
		t.Fatalf("bobRevoked = %d, want 1", bobRevoked)
	}

	// 4. Once contention clears, a follow-up call finishes backfill and seals index_state Ready=true with all 200 sub_grant entries.
	stormStore.mu.Lock()
	stormStore.onWriteHook = nil
	stormStore.mu.Unlock()
	if r, err := srvStorm.RevokeSubjectGrants(ctx, "nobody", "finish-backfill"); err != nil || r != 0 {
		t.Fatalf("finish backfill = (%d, %v), want (0, nil)", r, err)
	}
	if err := n.mgr.Within(bound, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		raw, rev, err := dbStore.Read(c, "index_state", "subject_index_v1")
		if err != nil || rev == 0 {
			t.Fatalf("index_state not sealed after contention cleared: rev=%d err=%v", rev, err)
		}
		var st struct {
			Ready bool `json:"ready"`
		}
		if err := json.Unmarshal(raw, &st); err != nil || !st.Ready {
			t.Fatalf("index_state=%s err=%v, want ready=true", raw, err)
		}
		ids, err := dbStore.IDs(c, "sub_grant", "", 1000)
		if err != nil || len(ids) != 200 {
			t.Fatalf("sub_grant count=%d err=%v, want 200", len(ids), err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
