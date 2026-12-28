package oidcserver_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	opdb "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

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
		writeRec(c, "grant", "g-alice", g.Grant{ID: "g-alice", Subject: "alice", ClientID: "app1", Scopes: "openid"})
		writeRec(c, "grant", "g-bob", g.Grant{ID: "g-bob", Subject: "bob", ClientID: "app1", Scopes: "openid"})
		writeRec(c, "consent", "c-alice", map[string]any{"Client": "app1", "Subject": "alice", "Scopes": "openid", "Revoked": false})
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
	if revoked != 2 {
		t.Fatalf("revoked = %d, want 2 (grant + consent)", revoked)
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
