package webauthn_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	wadb "github.com/pangolin-framework/pangolin/modules/identity/webauthn/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func bound(t *testing.T) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "t-1", true
	}
	reg, e := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	must(t, e)
	c, e := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	must(t, e)
	return c
}

func TestCloneRollback(t *testing.T) {
	c := bound(t)
	res, e := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	must(t, e)
	defer res.Pool().Close()
	runner, e := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"wa": wadb.MigrationsFor(dbport.EngineSQLite), "audit": audit.MigrationsFor(dbport.EngineSQLite)}), 4970004, 5000000)
	must(t, e)
	must(t, runner.Apply(c, []migration.ModuleMigrations{{Module: "audit", Directory: "audit"}, {Module: "wa", Directory: "wa"}}))
	st, e := wadb.NewStore(res.Pool(), res.Dialect())
	must(t, e)
	mgr, e := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable})
	must(t, e)
	eph, e := cache.NewMemoryEphemeral(64)
	must(t, e)
	const rp = "app.example.com"
	const origin = "https://app.example.com"
	rec := audit.NewRecorder(res.Dialect())
	svc, e := webauthn.NewService(webauthn.Config{Audit: &rec, RPID: rp, AllowedOrigins: []string{origin}, Store: st, Challenges: eph})
	must(t, e)
	a := newTestAuth(t, webauthn.AlgES256)
	opt, e := svc.BeginRegistration(c, "t-1", "alice", "alice", "Alice")
	must(t, e)
	var cr webauthn.Credential
	rw := uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}
	must(t, mgr.Within(c, rw, func(tx context.Context) error {
		var err error
		cr, err = svc.FinishRegistration(tx, "t-1", "alice", a.regResponse(t, rp, origin, opt.Challenge, webauthn.FlagUP|webauthn.FlagUV, 5))
		return err
	}))
	acr, e := webauthn.NewACRProvider(svc).ResolveACR(c, "t-1", "alice", "unrelated-session", true)
	must(t, e)
	if acr != "" {
		t.Errorf("no WebAuthn session created, got %s", acr)
	}
	challenge, e := svc.BeginMFA(c, "t-1", "alice")
	must(t, e)
	e = mgr.Within(c, rw, func(tx context.Context) error {
		_, err := svc.FinishMFA(tx, "t-1", "alice", a.assertResponse(t, rp, origin, challenge.Challenge, webauthn.FlagUP|webauthn.FlagUV, 5))
		return err
	})
	if !errors.Is(e, webauthn.ErrCloneDetected) {
		t.Fatal(e)
	}
	got, found, e := st.GetCredentialByID(c, "t-1", cr.ID)
	must(t, e)
	var count int
	must(t, res.Pool().QueryRow("SELECT COUNT(*) FROM pangolin_audit_records WHERE action='webauthn.clone_detected' AND resource=?", cr.ID).Scan(&count))
	if count != 1 {
		t.Errorf("clone audit records=%d", count)
	}
	if !found || !got.Frozen {
		t.Errorf("clone detected but persisted frozen=%v", got.Frozen)
	}
}
