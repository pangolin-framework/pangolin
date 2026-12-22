package oidcserver_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	rt "github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	store "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
	"golang.org/x/oauth2"
)

func must[T any](v T, e error) T {
	if e != nil {
		panic(e)
	}
	return v
}

type node struct {
	d        database.Dialect
	db       *sql.DB
	defaults uow.DefaultOptions
	mgr      uow.UnitOfWorkManager
	svc      *identity.Service
	identity op.Identity
	res      database.Resource
}

func ok(e error) {
	if e != nil {
		panic(e)
	}
}

func openNode(t *testing.T, engine, file string, kr *keyring.Manager) *node {
	ctx := t.Context()
	var r database.Resource
	var db *sql.DB
	switch engine {
	case "postgres":
		pool := must(pgxpool.New(ctx, os.Getenv("OIDC_TEST_PG")))
		t.Cleanup(pool.Close)
		db = stdlib.OpenDBFromPool(pool)
		app := must(pgxpool.New(ctx, os.Getenv("OIDC_TEST_APP")))
		t.Cleanup(app.Close)
		r = &postgres.Resource{Pool: app}
	case "mysql":
		res := must(mysql.Open(mysql.Config{DSN: os.Getenv("OIDC_TEST_MYSQL"), MaxOpen: 6}))
		db = res.Pool()
		r = res
	case "sqlite":
		res := must(sqlite.Open(sqlite.Config{Path: file + "?_pragma=journal_mode(WAL)", MaxOpen: 6}))
		db = res.Pool()
		r = res
	}
	t.Cleanup(func() { db.Close() })
	d := r.Dialect()
	iso := uow.ReadCommitted
	if !r.Capabilities().Supports(iso) {
		iso = uow.Serializable
	}
	defaults := uow.DefaultOptions{DefaultTimeout: 10 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: iso}
	m := must(uow.NewManager(r, defaults))
	{
		var version string
		q := "SELECT VERSION()"
		if engine == "sqlite" {
			q = "SELECT sqlite_version()"
		}
		ok(db.QueryRow(q).Scan(&version))
		t.Log(engine, version)
		runner := must(migration.New(db, d, migration.JoinFS(map[string]fs.FS{"upstream": upstream.MigrationsFor(d.Engine), "identity": iddb.MigrationsFor(d.Engine), "oidcserver": store.MigrationsFor(d.Engine), "events": ev.MigrationsFor(d.Engine), "audit": audit.MigrationsFor(d.Engine), "audit_chain": audit.ChainMigrationsFor(d.Engine)}), 4400002, 5000000))
		ok(runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}, {Module: "audit", Directory: "audit"}, {Module: "audit_chain", Directory: "audit_chain", DependsOn: []string{"audit"}}, {Module: "events", Directory: "events"}, {Module: "upstream", Directory: "upstream", DependsOn: []string{"identity"}}, {Module: "oidcserver", Directory: "oidcserver"}}))
	}
	cfg := identity.Config{Store: must(iddb.NewStore(db, d)), KeyRing: kr, Encryptor: must(keyring.NewAESGCMEncryptor(kr, true)), Issuer: "https://id.test", Audience: "api", PasswordParams: identity.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}}
	svc := must(identity.NewService(cfg))
	return &node{d, db, defaults, m, svc, identityadapter.NewWithChallenges(svc, cfg, identityadapter.ChallengeStore{Store: must(store.New(d, cfg.Encryptor))}), r}
}

type faultAudit struct {
	op.Auditor
	fail atomic.Bool
}

func (a *faultAudit) Record(c context.Context, r audit.Record) error {
	if a.fail.Load() {
		return fmt.Errorf("injected audit failure")
	}
	return a.Auditor.Record(c, r)
}

func TestUC_OP_01_ProviderLifecycle(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { exerciseProvider(t, "sqlite") })
}

func TestServerDatabases(t *testing.T) {
	if os.Getenv("OIDC_TEST_THREE") != "1" {
		t.Skip("set OIDC_TEST_THREE=1 with disposable PostgreSQL and MySQL databases")
	}
	for _, key := range []string{"OIDC_TEST_PG", "OIDC_TEST_APP", "OIDC_TEST_MYSQL"} {
		if os.Getenv(key) == "" {
			t.Fatal("missing " + key)
		}
	}
	for _, engine := range []string{"postgres", "mysql"} {
		t.Run(engine, func(t *testing.T) { exerciseProvider(t, engine) })
	}
}

func exerciseProvider(t *testing.T, engine string) {
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM})))
	file := t.TempDir() + "/op.db"
	n := openNode(t, engine, file, kr)
	tenant := "t" + strings.ToLower(oauth2.GenerateVerifier()[:10])
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	hc := srv.Client()
	hc.Jar = must(cookiejar.New(nil))
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx := oidc.ClientContext(t.Context(), hc)
	path := "/t/" + tenant
	iss := srv.URL + path
	// Issue an existing Identity JWT before provisioning any OP key.
	must(n.svc.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "legacy", Email: "legacy@example.org", Password: "Test-only-3xy!"}))
	existing := must(n.svc.Login(ctx, identity.LoginRequest{TenantID: tenant, Identifier: "legacy", Password: "Test-only-3xy!"}))
	legacy := must(secid.NewPipeline(n.svc.AccessTokenVerifier()))
	must(legacy.Authenticate(ctx, existing.AccessToken))
	original := must(kr.Active(ctx, keyring.PurposeJWTSigning))
	must(kr.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	account := must(n.svc.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
	cfg := op.Config{Tenant: tenant, Issuer: iss, Product: "Example", UserAudience: "reports", ServiceAudience: "worker", Scopes: []string{"api.read"}, Keys: kr, Clock: clock.System(), Identity: n.identity, UOW: n.mgr, Store: must(store.New(n.d, must(keyring.NewAESGCMEncryptor(kr, true)))), Audit: audit.NewRecorder(n.d)}
	log := &faultAudit{Auditor: cfg.Audit}
	var incidents bytes.Buffer
	cfg.SecurityLog = must(audit.NewSecurityLog(&incidents))
	auditDB := n.db
	if pg, ok := n.res.(*postgres.Resource); ok {
		auditDB = stdlib.OpenDBFromPool(pg.Pool)
		t.Cleanup(func() { auditDB.Close() })
	}
	cfg.AuditReader = checkedAudit{must(audit.NewManager(auditDB, n.d)), t}
	cfg.Audit = log
	var deny atomic.Bool
	var denyPolicy atomic.Bool
	cfg.Authorize = func(_ context.Context, access op.Access) error {
		if deny.Load() || denyPolicy.Load() && access.Action == "client.policy" {
			return fmt.Errorf("revoked")
		}
		return nil
	}
	var projectionFail atomic.Bool
	cfg.Mappings = map[string]op.Mapping{"pg_roles": {Scope: "api.read", Resolve: func(c context.Context, x op.Access) ([]string, error) {
		b, ok := scope.Current(c)
		if !ok || b.Ref.ID != tenant || x.ClientID != "demo" || x.Subject == "" || projectionFail.Load() {
			return nil, fmt.Errorf("no membership")
		}
		return []string{"reader"}, nil
	}}}
	members, roleStore := ownerFixture(ctx, &cfg, account.ID)
	host := must(rt.New(rt.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, []config.Source{{Name: "defaults", Values: map[string]string{"uow.default_timeout": "5s", "uow.cleanup_timeout": "2s", "uow.hook_timeout": "1s", "uow.max_requires_new_depth": "4"}}}))
	bridge := newBridge(t, ctx, n, kr, tenant, account.ID, iss)
	root := &op.Module{Tenants: []op.Config{cfg}}
	ok(rt.StartRoot(ctx, host, root, bridge))
	defer func() { ok(host.Stop(ctx)) }()
	server, found := root.Server(tenant)
	if !found {
		t.Fatal("server not registered")
	}
	adminAuth := func(r *http.Request) (context.Context, error) {
		if r.Header.Get("X-Test") != "admin" {
			return nil, fmt.Errorf("no session")
		}
		return scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "admin", Kind: "user"}, tenant, true
		}).Bind(r.Context(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	}
	admin := must(server.Admin(srv.URL, adminAuth))
	mux.Handle(path+"/api/v1/oidc-admin/", admin)
	mux.Handle("/", server)
	rp := must(oidc.NewProvider(ctx, iss))
	req := func(method, target, body, kind, auth string, want int) []byte {
		t.Helper()
		r := must(http.NewRequestWithContext(ctx, method, target, strings.NewReader(body)))
		r.Header.Set("Origin", srv.URL)
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", kind)
		if auth == "admin" {
			r.Header.Set("X-Test", "admin")
		} else if auth != "" {
			r.SetBasicAuth("demo", auth)
		}
		res := must(hc.Do(r))
		defer res.Body.Close()
		data := must(io.ReadAll(res.Body))
		if res.StatusCode != want {
			t.Fatalf("%s %s status %d want %d", method, r.URL.Path, res.StatusCode, want)
		}
		if res.Header.Get("Location") != "" {
			return []byte(res.Header.Get("Location"))
		}
		return data
	}
	const j = "application/json"
	const form = "application/x-www-form-urlencoded"
	base := iss + "/api/v1/oidc-admin/"
	metadata := string(req("GET", iss+"/.well-known/openid-configuration", "", "", "", 200))
	var discovery struct {
		Claims    []string `json:"claims_supported"`
		ACRs      []string `json:"acr_values_supported"`
		Parameter bool     `json:"claims_parameter_supported"`
		PKCE      []string `json:"code_challenge_methods_supported"`
		Token     []string `json:"token_endpoint_auth_methods_supported"`
		Inspect   []string `json:"introspection_endpoint_auth_methods_supported"`
		Revoke    []string `json:"revocation_endpoint_auth_methods_supported"`
	}
	ok(json.Unmarshal([]byte(metadata), &discovery))
	if !discovery.Parameter || !slices.Equal(discovery.ACRs, []string{testACR}) || !slices.Contains(discovery.Claims, "name") || !slices.Contains(discovery.Claims, "acr") {
		t.Fatal("DI claims providers not active")
	}
	slices.Sort(discovery.Token)
	basicOnly := []string{"client_secret_basic"}
	if !slices.Equal(discovery.PKCE, []string{"S256"}) || !slices.Equal(discovery.Token, []string{"client_secret_basic", "client_secret_post", "none"}) ||
		!slices.Equal(discovery.Inspect, basicOnly) || !slices.Equal(discovery.Revoke, basicOnly) {
		t.Fatalf("inaccurate endpoint metadata %+v", discovery)
	}
	if !strings.Contains(metadata, "claims_supported") || !strings.Contains(metadata, "pg_roles") {
		t.Fatal("missing claims metadata")
	}
	req("GET", iss+"/token", "", "", "", 405)
	req("GET", iss+"/unknown", "", "", "", 404)
	req("POST", iss+"/token", "a=1&a=2", form, "", 400)
	req("POST", iss+"/token?bad=1", "a=1", form, "", 400)
	req("POST", iss+"/token", "a=%xx", form, "", 400)
	req("POST", iss+"/token", "{}", j, "", 415)
	req("DELETE", base+"clients", "", j, "admin", 405)
	req("POST", base+"clients", "", form, "admin", 415)
	req("GET", base+"clients?after=bad%2Fcursor", "", j, "admin", 422)
	for _, badPath := range []string{"invalid", "clients/bad!", "clients/notfound", "clients/demo/bad", "operations/missing", "other/demo"} {
		req("GET", base+badPath, "", j, "admin", 404)
	}
	for _, badPath := range []string{"invalid", "clients/demo/unknown", "sessions/missing/revoke", "consents/missing/revoke", "grants/missing/revoke"} {
		req("POST", base+badPath, `{"revision":1}`, j, "admin", 404)
	}
	req("GET", base+"clients", "", j, "", 401)
	req("GET", iss+"/admin/oidc/", "", j, "", 404)
	const meta = `{"id":"demo","name":"Example","kind":"confidential","claims":["pg_roles"],"redirectUris":["https://rp.test/cb"],"scopes":["openid","api.read"]}`
	req("POST", base+"clients", strings.Replace(meta, "pg_roles", "iss", 1), j, "admin", 422)
	req("POST", base+"clients", strings.Replace(meta, "/cb", "/cb#part", 1), j, "admin", 422)
	denyPolicy.Store(true)
	req("POST", base+"clients", meta, j, "admin", 403)
	denyPolicy.Store(false)
	created := req("POST", base+"clients", meta, j, "admin", 201)
	var result struct {
		Secret string `json:"clientSecret"`
		ID     string `json:"operationId"`
	}
	ok(json.Unmarshal(created, &result))
	if result.Secret == "" || result.ID == "" {
		t.Fatal("missing creation result")
	}
	for _, endpoint := range []string{"clients", "clients/demo", "operations/" + result.ID, "issuer", "keys", "claim-mappings", "audiences", "scopes", "audit", "capabilities"} {
		if strings.Contains(string(req("GET", base+endpoint, "", j, "admin", 200)), result.Secret) {
			t.Fatal("secret disclosure")
		}
	}
	oa := oauth2.Config{ClientID: "demo", ClientSecret: result.Secret, Endpoint: rp.Endpoint(), RedirectURL: "https://rp.test/cb", Scopes: []string{"openid", "api.read"}}
	authorize := func() url.Values {
		v := oauth2.GenerateVerifier()
		var step op.Interaction
		ok(json.Unmarshal(req("GET", oa.AuthCodeURL("state", oauth2.S256ChallengeOption(v), oidc.Nonce("nonce")), "", form, "", 200), &step))
		if step.Step == "login" {
			login := url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {step.CSRF}}
			ok(json.Unmarshal(req("POST", srv.URL+step.Action, login.Encode(), form, "", 200), &step))
		}
		if step.Step != "consent" {
			t.Fatal(step.Step)
		}
		answer := url.Values{"csrf": {step.CSRF}, "decision": {"allow"}}
		u := must(url.Parse(string(req("POST", srv.URL+step.Action, answer.Encode(), form, "", 303))))
		if u.Query().Get("state") != "state" || u.Query().Get("code") == "" {
			t.Fatal("no code", u.Query().Get("error"))
		}
		return url.Values{"code": {u.Query().Get("code")}, "grant_type": {"authorization_code"}, "redirect_uri": {oa.RedirectURL}, "code_verifier": {v}}
	}
	token := func(values url.Values, want int) map[string]any {
		var data map[string]any
		ok(json.Unmarshal(req("POST", oa.Endpoint.TokenURL, values.Encode(), form, result.Secret, want), &data))
		return data
	}
	deny.Store(true)
	req("GET", base+"clients", "", j, "admin", 403)
	deny.Store(false)
	start := oa.AuthCodeURL("state", oauth2.S256ChallengeOption(oauth2.GenerateVerifier()))
	loginRequest := must(http.NewRequest("GET", start, nil))
	loginRequest.Header.Set("Accept", "text/html")
	page := must(hc.Do(loginRequest))
	var loginView op.Interaction
	ok(json.NewDecoder(page.Body).Decode(&loginView))
	page.Body.Close()
	if page.Header.Get("Content-Type") != "application/json" || loginView.Step != "login" || loginView.CSRF == "" || !loginView.ShowPassword || len(loginView.Providers) != 1 || loginView.Providers[0].Label != "Corporate SSO" {
		t.Fatal("missing headless login")
	}
	req("GET", iss+"/login.css", "", "", "", 404)
	badOrigin := must(http.NewRequest("POST", iss+"/authorize/probe", strings.NewReader("csrf=fake")))
	badOrigin.Header.Set("Content-Type", form)
	badOrigin.Header.Set("Origin", "https://other.test")
	rejected := must(hc.Do(badOrigin))
	rejected.Body.Close()
	if rejected.StatusCode != 403 {
		t.Fatal("foreign origin accepted")
	}
	verifier := oauth2.GenerateVerifier()
	extCode := bridge.exercise(t, hc, oa.AuthCodeURL("state", oauth2.S256ChallengeOption(verifier)), ctx, tenant, n, iss)
	extPair := token(url.Values{"code": {extCode}, "grant_type": {"authorization_code"}, "redirect_uri": {oa.RedirectURL}, "code_verifier": {verifier}}, 200)
	local := must(rp.Verifier(&oidc.Config{ClientID: "demo"}).Verify(ctx, extPair["id_token"].(string)))
	if local.Subject != account.ID || local.Issuer != iss {
		t.Fatal("wrong issuer after external authentication")
	}
	exerciseOwner(t, ctx, members, roleStore, oa, iss, req)
	invalidCode := authorize()
	goodVerifier := invalidCode.Get("code_verifier")
	invalidCode.Set("code_verifier", oauth2.GenerateVerifier())
	token(invalidCode, 400)
	invalidCode.Set("code_verifier", goodVerifier)
	revoked := token(invalidCode, 200)
	req("POST", iss+"/revoke", url.Values{"token": {revoked["access_token"].(string)}}.Encode(), form, result.Secret, 200)
	code := authorize()
	projectionFail.Store(true)
	token(code, 503)
	projectionFail.Store(false)
	log.fail.Store(true)
	if token(code, 503)["access_token"] != nil {
		t.Fatal("token after failed audit")
	}
	log.fail.Store(false)
	pair := token(code, 200)
	oldID := pair["id_token"].(string)
	warm := rp.Verifier(&oidc.Config{ClientID: "demo"})
	id := must(warm.Verify(ctx, oldID))
	if id.Nonce != "nonce" {
		t.Fatal("nonce")
	}
	var claims struct {
		Roles    []string `json:"pg_roles"`
		AuthTime int64    `json:"auth_time"`
	}
	ok(id.Claims(&claims))
	if len(claims.Roles) != 1 || claims.Roles[0] != "reader" || claims.AuthTime <= 0 {
		t.Fatal("projected claims")
	}
	active := func(pair map[string]any) bool {
		raw := req("POST", iss+"/introspect", url.Values{"token": {pair["access_token"].(string)}}.Encode(), form, result.Secret, 200)
		var info struct{ Active bool }
		ok(json.Unmarshal(raw, &info))
		return info.Active
	}
	user := must(rp.UserInfo(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: pair["access_token"].(string)})))
	if user.Subject != id.Subject {
		t.Fatal("userinfo subject")
	}
	must(legacy.Authenticate(ctx, existing.AccessToken))
	for _, token := range []string{pair["access_token"].(string), pair["id_token"].(string)} {
		if _, err := legacy.Authenticate(ctx, token); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatal("OIDC token accepted by local JWT validator")
		}
	}
	if _, err := rp.UserInfo(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: existing.AccessToken})); err == nil {
		t.Fatal("local JWT accepted by OP")
	}
	if active(map[string]any{"access_token": existing.AccessToken}) {
		t.Fatal("local JWT introspected as OIDC")
	}
	if active(revoked) || !active(pair) || token(code, 400)["error"] != "invalid_grant" || active(pair) {
		t.Fatal("code reuse")
	}
	pair = token(authorize(), 200)
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {pair["refresh_token"].(string)}}
	next := token(refresh, 200)
	log.fail.Store(true)
	token(refresh, 503)
	log.fail.Store(false)
	if !active(next) || token(refresh, 400)["error"] != "invalid_grant" || active(next) {
		t.Fatal("refresh reuse")
	}
	// Two server instances, separate connection pools and UOW managers.
	peerNode := openNode(t, engine, file, kr)
	peerConfig := cfg
	peerConfig.ACR, peerConfig.UserInfo = &assurance{}, &directory{}
	peerConfig.UOW, peerConfig.Identity = peerNode.mgr, peerNode.identity
	peerConfig.Store = must(store.New(peerNode.d, must(keyring.NewAESGCMEncryptor(kr, true))))
	peer := must(op.New(ctx, peerConfig))
	race := func(v url.Values, separate bool) {
		type reply struct {
			status  int
			payload map[string]any
		}
		replies := make(chan reply, 2)
		start := make(chan struct{})
		for i, handler := range []*op.Server{server, peer} {
			if separate && i == 1 {
				invoke := processPeer(t, kr, peerInput{Engine: engine, File: file, Issuer: iss, Tenant: tenant, Body: v.Encode(), Secret: result.Secret})
				go func() { <-start; v := invoke(); replies <- reply{v.Status, v.Payload} }()
				continue
			}
			r := httptest.NewRequestWithContext(ctx, "POST", oa.Endpoint.TokenURL, strings.NewReader(v.Encode()))
			r.SetBasicAuth("demo", result.Secret)
			r.Header.Set("Content-Type", form)
			go func() {
				<-start
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, r)
				var data map[string]any
				_ = json.Unmarshal(rec.Body.Bytes(), &data)
				replies <- reply{rec.Code, data}
			}()
		}
		close(start)
		win, lose := <-replies, <-replies
		if win.status != 200 {
			win, lose = lose, win
		}
		if win.status != 200 || lose.status != 400 || lose.payload["error"] != "invalid_grant" || active(win.payload) {
			t.Fatalf("contenders: %d %d", win.status, lose.status)
		}
	}
	race(authorize(), false)
	race(authorize(), true)
	if os.Getenv("OIDC_PREVIOUS_TEST_BINARY") != "" {
		previous := processPeer(t, kr, peerInput{Engine: engine, File: file, Issuer: iss, Tenant: tenant, Secret: result.Secret})()
		if previous.Status != 200 || !active(previous.Payload) {
			t.Fatal("previous grant unreadable")
		}
		request := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {previous.Payload["refresh_token"].(string)}}
		rotated := token(request, 200)
		if !active(rotated) || token(request, 400)["error"] != "invalid_grant" || active(rotated) {
			t.Fatal("previous family replay")
		}
		t.Log("previous grant rotation and replay passed", engine)
	}
	narrow := token(authorize(), 200)
	projectionFail.Store(true)
	narrowed := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {narrow["refresh_token"].(string)}, "scope": {"openid"}}, 200)
	projectionFail.Store(false)
	restricted := must(rp.Verifier(&oidc.Config{ClientID: "demo"}).Verify(ctx, narrowed["id_token"].(string)))
	var profile map[string]any
	ok(restricted.Claims(&profile))
	if _, found := profile["pg_roles"]; found {
		t.Fatal("lost scope still present in ID token")
	}
	issued := token(authorize(), 200)
	race(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {issued["refresh_token"].(string)}}, false)
	issued = token(authorize(), 200)
	race(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {issued["refresh_token"].(string)}}, true)
	issued = token(authorize(), 200)
	type listing struct {
		Items []struct {
			ID       string
			Revision int64
			Active   bool
		}
	}
	list := func(endpoint string) listing {
		var l listing
		ok(json.Unmarshal(req("GET", base+endpoint, "", j, "admin", 200), &l))
		return l
	}
	if len(list("sessions").Items) < 3 {
		t.Fatal("missing linked session")
	}
	for _, item := range list("grants").Items {
		target := base + "grants/" + item.ID + "/revoke"
		req("POST", target, `{"revision":0}`, j, "admin", 409)
		req("POST", target, fmt.Sprintf(`{"revision":%d}`, item.Revision), j, "admin", 200)
	}
	if active(issued) {
		t.Fatal("grant not revoked")
	}
	issued = token(authorize(), 200)
	for _, item := range list("consents").Items {
		req("POST", base+"consents/"+item.ID+"/revoke", fmt.Sprintf(`{"revision":%d}`, item.Revision), j, "admin", 200)
		req("POST", base+"consents/"+item.ID+"/revoke", fmt.Sprintf(`{"revision":%d}`, item.Revision), j, "admin", 409)
	}
	if active(issued) {
		t.Fatal("consent withdrawal")
	}
	issued = token(authorize(), 200)
	var logout op.Interaction
	foreignLogout := must(hc.Get(iss + "/logout?id_token_hint=" + url.QueryEscape(extPair["id_token"].(string))))
	foreignPage := string(must(io.ReadAll(foreignLogout.Body)))
	foreignLogout.Body.Close()
	if strings.Contains(foreignPage, `name="csrf"`) || foreignLogout.StatusCode == 204 {
		t.Fatal("logout accepted ID token for a different login")
	}
	ok(json.Unmarshal(req("GET", iss+"/logout?id_token_hint="+url.QueryEscape(issued["id_token"].(string)), "", form, "", 200), &logout))
	req("POST", srv.URL+logout.Action, url.Values{"decision": {"logout"}, "csrf": {logout.CSRF}}.Encode(), form, "", 204)
	if active(issued) {
		t.Fatal("logout did not revoke")
	}
	issued = token(authorize(), 200)
	for _, item := range list("sessions").Items {
		if item.Active {
			req("POST", base+"sessions/"+item.ID+"/revoke", fmt.Sprintf(`{"revision":%d}`, item.Revision), j, "admin", 200)
		}
	}
	if active(issued) {
		t.Fatal("session revoke")
	}
	var machine struct {
		Secret string `json:"clientSecret"`
	}
	ok(json.Unmarshal(req("POST", base+"clients", `{"id":"machine","kind":"service","name":"machine","scopes":["api.read"]}`, j, "admin", 201), &machine))
	mreq := must(http.NewRequest("POST", oa.Endpoint.TokenURL, strings.NewReader("grant_type=client_credentials&scope=api.read")))
	mreq.Header.Set("Content-Type", form)
	mreq.SetBasicAuth("machine", machine.Secret)
	mres := must(hc.Do(mreq))
	defer mres.Body.Close()
	var mtoken map[string]any
	ok(json.NewDecoder(mres.Body).Decode(&mtoken))
	if mres.StatusCode != 200 || mtoken["id_token"] != nil || mtoken["refresh_token"] != nil || mtoken["access_token"] == nil {
		t.Fatalf("machine grant status %d", mres.StatusCode)
	}
	req("POST", base+"clients", `{"id":"browser","kind":"public","name":"Web","redirectUris":["https://rp.test/cb"],"scopes":["openid","api.read"]}`, j, "admin", 201)
	oa.ClientID = "browser"
	publicCode := authorize()
	publicCode.Set("client_id", "browser")
	req("POST", oa.Endpoint.TokenURL, publicCode.Encode(), form, "", 200)
	oa.ClientID = "demo"
	const edit = `{"id":"browser","kind":"public","revision":1,"name":"Web","redirectUris":["https://rp.test/new"],"scopes":["openid"]}`
	req("PUT", base+"clients/other", edit, j, "admin", 422)
	req("PUT", base+"clients/browser", strings.Replace(edit, "public", "confidential", 1), j, "admin", 422)
	denyPolicy.Store(true)
	req("PUT", base+"clients/browser", edit, j, "admin", 403)
	denyPolicy.Store(false)
	req("PUT", base+"clients/browser", edit, j, "admin", 200)
	req("POST", base+"clients/browser/rotate-secret", `{"revision":2}`, j, "admin", 422)
	req("POST", base+"clients/browser/disable", `{"revision":2}`, j, "admin", 200)
	req("POST", base+"clients/browser/enable", `{"revision":3}`, j, "admin", 200)
	req("POST", base+"clients/browser/disable", `{"unknown":true}`, j, "admin", 422)
	log.fail.Store(true)
	if strings.Contains(string(req("POST", base+"clients/demo/rotate-secret", `{"revision":1}`, j, "admin", 500)), "clientSecret") {
		t.Fatal("leaked secret")
	}
	log.fail.Store(false)
	exerciseMCP(t, ctx, cfg)
	old := authorize()
	enrolled := must(n.svc.EnrollTOTP(ctx, tenant, account.ID, "Example"))
	otp, _, err := identity.GenerateTOTPCode(enrolled.Secret, cfg.Clock.Now())
	ok(err)
	codes := must(n.svc.ConfirmTOTP(ctx, tenant, account.ID, otp))
	var step op.Interaction
	ok(json.Unmarshal(req("GET", start+"&prompt=login", "", form, "", 200), &step))
	login := url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {step.CSRF}}
	ok(json.Unmarshal(req("POST", srv.URL+step.Action, login.Encode(), form, "", 200), &step))
	if step.Step != "mfa" || !strings.HasSuffix(step.Action, "/mfa") {
		t.Fatal("missing second factor")
	}
	// A wrong code retains the challenge and rotates the browser proof.
	firstProof := step.CSRF
	bad := url.Values{"csrf": {firstProof}, "code": {"wrong"}}
	ok(json.Unmarshal(req("POST", srv.URL+step.Action, bad.Encode(), form, "", 200), &step))
	if step.Step != "mfa" || !step.InvalidFactor || step.CSRF == firstProof {
		t.Fatal("cannot retry MFA")
	}
	// Resume on a second OP instance with only the browser proof and factor.
	factor := url.Values{"csrf": {step.CSRF}, "code": {codes[0]}}
	second := httptest.NewRequestWithContext(ctx, "POST", srv.URL+step.Action, strings.NewReader(factor.Encode()))
	second.Header.Set("Content-Type", form)
	second.Header.Set("Origin", srv.URL)
	second.Header.Set("Accept", "application/json")
	for _, cookie := range hc.Jar.Cookies(second.URL) {
		second.AddCookie(cookie)
	}
	out := httptest.NewRecorder()
	peer.ServeHTTP(out, second)
	if out.Code != 200 {
		t.Fatalf("second factor on peer returned %d", out.Code)
	}
	hc.Jar.SetCookies(second.URL, out.Result().Cookies())
	ok(json.Unmarshal(out.Body.Bytes(), &step))
	if step.Step != "consent" {
		t.Fatal("recovery code did not complete MFA")
	}
	refusal := req("POST", srv.URL+step.Action, url.Values{"decision": {"deny"}, "csrf": {step.CSRF}}.Encode(), form, "", 303)
	if !strings.Contains(string(refusal), "error=access_denied") {
		t.Fatal("consent refusal ignored")
	}
	// The old recovery code cannot be used in a new interaction.
	ok(json.Unmarshal(req("GET", start+"&prompt=login", "", form, "", 200), &step))
	login.Set("csrf", step.CSRF)
	login.Set("recovery", codes[0])
	replayed := req("POST", srv.URL+step.Action, login.Encode(), form, "", 303)
	if !strings.Contains(string(replayed), "error=access_denied") {
		t.Fatal("recovery replay")
	}
	for _, action := range []string{"oidc.login.failed", "oidc.consent.denied", "oidc.refresh.replay"} {
		if !strings.Contains(incidents.String(), action) {
			t.Fatal("missing event", action)
		}
	}
	for _, sensitive := range []string{codes[0], login.Get("password"), result.Secret, refresh.Get("refresh_token")} {
		if sensitive == "" || strings.Contains(incidents.String(), sensitive) {
			t.Fatal("security log contained credential")
		}
	}
	req("POST", base+"clients/demo/rotate-secret", `{"revision":1}`, j, "admin", 200)
	token(old, 401)
	req("POST", base+"clients/demo/disable", `{"revision":1}`, j, "admin", 409)

	// A different admitted tenant cannot read the original tenant's clients.
	other := tenant + "2"
	if store.MigrationsFor("unknown") != nil {
		t.Fatal("unknown engine")
	}
	if _, e := store.New(n.d, nil); e == nil {
		t.Fatal("missing encryptor")
	}
	if _, _, e := cfg.Store.Read(ctx, "client", "demo"); e == nil {
		t.Fatal("unbound read")
	}
	if cfg.Store.Write(ctx, "client", "demo", 0, nil) == nil || cfg.Store.Lock(ctx, "client", "demo") == nil {
		t.Fatal("unbound write")
	}
	for _, limit := range []int{0, 1} {
		if _, e := cfg.Store.IDs(ctx, "client", "", limit); e == nil {
			t.Fatal("unbound list")
		}
	}
	foreign := must(scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "admin", Kind: "user"}, other, true
	}).Bind(ctx, scope.ScopeRef{TenantID: other, Kind: "tenant", ID: other}))
	ok(n.mgr.Within(foreign, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error {
		ids, err := cfg.Store.IDs(c, "client", "", 10)
		if err != nil {
			return err
		}
		if len(ids) != 0 {
			return errors.New("cross-tenant list")
		}
		_, rev, err := cfg.Store.Read(c, "client", "demo")
		if rev != 0 {
			return errors.New("cross-tenant read")
		}
		return err
	}))
	wrong := must(server.Admin(srv.URL, func(*http.Request) (context.Context, error) { return foreign, nil }))
	ok(n.mgr.Within(foreign, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if cfg.Store.Write(c, "client", "demo", 1, []byte("{}")) == nil {
			return errors.New("stale write updated another tenant")
		}
		for _, handler := range []http.Handler{server, admin} {
			out := httptest.NewRecorder()
			target := iss + "/jwks"
			if handler != server {
				target = base + "clients"
			}
			handler.ServeHTTP(out, httptest.NewRequestWithContext(c, "GET", target, nil))
			if out.Code != 503 {
				return errors.New("handler joined caller transaction")
			}
		}
		return nil
	}))
	for _, test := range []struct {
		handler        http.Handler
		method, target string
		want           int
	}{
		{server, "GET", srv.URL + "/t/other/jwks", 404},
		{server, "GET", iss + "/authorize?x=" + strings.Repeat("x", 16385), 414},
		{admin, "GET", srv.URL + "/t/other/api/v1/oidc-admin/clients", 404},
		{admin, "POST", base + "clients", 403},
		{server, "GET", base + "clients", 404},
	} {
		out := httptest.NewRecorder()
		test.handler.ServeHTTP(out, httptest.NewRequest(test.method, test.target, nil))
		if out.Code != test.want {
			t.Fatalf("boundary got %d want %d", out.Code, test.want)
		}
	}
	for _, mutate := range []func(*op.Config){
		func(c *op.Config) { c.Lifetimes.Code = 3600 },
		func(c *op.Config) {
			c.Owners = map[string]op.OwnerPolicy{"demo": {Ref: scope.ScopeRef{TenantID: other, Kind: "org.organization", ID: "x"}}}
		},
		func(c *op.Config) { c.Issuer += "/" },
		func(c *op.Config) { c.Scopes = []string{"openid"} },
		func(c *op.Config) { c.Mappings = nil; c.Scopes = []string{"openid"} },
		func(c *op.Config) { c.Tenant = other; c.Issuer = srv.URL + "/t/" + other },
		func(c *op.Config) { c.ServiceAudience = c.UserAudience },
	} {
		bad := cfg
		mutate(&bad)
		if _, err := op.New(ctx, bad); err == nil {
			t.Fatal("unsafe server configuration")
		}
	}
	if _, err := server.Admin("http://example.org", adminAuth); err == nil {
		t.Fatal("insecure admin origin")
	}
	must(kr.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	if must(kr.Active(ctx, keyring.PurposeJWTSigning)).ID != original.ID {
		t.Fatal("OP key rotation changed the local signing key")
	}
	must(legacy.Authenticate(ctx, existing.AccessToken))
	refreshed := must(n.svc.Refresh(ctx, existing.RefreshToken, ""))
	must(legacy.Authenticate(ctx, refreshed.AccessToken))
	ok(n.svc.RevokeSession(ctx, tenant, existing.Account.ID, existing.SessionID))
	if _, err := legacy.Authenticate(ctx, refreshed.AccessToken); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatal("local JWT revocation ignored")
	}
	var set struct{ Keys []map[string]any }
	ok(json.Unmarshal(req("GET", iss+"/jwks", "", "", "", 200), &set))
	if len(set.Keys) != 2 || set.Keys[0]["kid"] == set.Keys[1]["kid"] {
		t.Fatal("key rotation broke public key overlap")
	}
	for _, key := range set.Keys {
		if key["d"] != nil {
			t.Fatal("private key exported")
		}
	}
	refused := httptest.NewRecorder()
	wrong.ServeHTTP(refused, httptest.NewRequest("GET", base+"clients/demo", nil))
	if refused.Code != 403 {
		t.Fatal("foreign administrator accepted")
	}

	// The database commits, but the transport loses confirmation. The
	// original result and secret must never escape the response buffer.
	cfg.UOW = must(uow.NewManager(lostResource{n.res}, n.defaults))
	uncertain := must(must(op.New(ctx, cfg)).Admin(srv.URL, adminAuth))
	rotate := httptest.NewRequest("POST", base+"clients/demo/rotate-secret", strings.NewReader(`{"revision":2}`))
	rotate.Header.Set("X-Test", "admin")
	rotate.Header.Set("Origin", srv.URL)
	rotate.Header.Set("Content-Type", j)
	rr := httptest.NewRecorder()
	uncertain.ServeHTTP(rr, rotate)
	var problem web.Problem
	ok(json.Unmarshal(rr.Body.Bytes(), &problem))
	if rr.Code != 503 || problem.Outcome != "unknown" || problem.TransactionCode != "UOW_COMMIT_UNKNOWN" || problem.OperationID == "" || strings.Contains(rr.Body.String(), "clientSecret") || strings.Contains(rr.Body.String(), "private_marker") {
		t.Fatalf("unsafe unknown outcome status %d", rr.Code)
	}
	var receipt struct {
		Revision         int64
		Action, Resource string
	}
	raw := req("GET", base+"operations/"+problem.OperationID, "", j, "admin", 200)
	ok(json.Unmarshal(raw, &receipt))
	if receipt.Revision != 3 || receipt.Action != "client.rotate-secret" || receipt.Resource != "demo" || strings.Contains(string(raw), "clientSecret") {
		t.Fatal("invalid operation receipt")
	}
	deny.Store(true)
	req("GET", base+"operations/"+problem.OperationID, "", j, "admin", 403)
	deny.Store(false)
	// An injected downstream error carries a distinct RequiresNew operation.
	// Use a read transaction so SQLite never needs a second concurrent writer.
	fault := cfg
	var childID string
	fault.Append = func(c context.Context, _ audit.Record) error {
		return fault.UOW.Within(c, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional, Propagation: uow.RequiresNew}, func(child context.Context) error {
			sc, _ := uow.Current(child)
			childID = sc.ID()
			_, rev, e := fault.Store.Read(child, "client", "demo")
			if rev != 3 {
				return errors.New("unexpected independent snapshot")
			}
			return e
		})
	}
	mixed := must(must(op.New(ctx, fault)).Admin(srv.URL, adminAuth))
	request := httptest.NewRequest("POST", base+"clients/demo/rotate-secret", strings.NewReader(`{"revision":3}`))
	request.Header = rotate.Header.Clone()
	answer := httptest.NewRecorder()
	mixed.ServeHTTP(answer, request)
	var detail web.Problem
	ok(json.Unmarshal(answer.Body.Bytes(), &detail))
	if answer.Code != 503 || detail.Outcome != "rolled_back" || detail.OperationID == "" || detail.OperationID == childID || len(detail.RelatedTransactions) != 1 || detail.RelatedTransactions[0].OperationID != childID || detail.RelatedTransactions[0].Code != "UOW_COMMIT_UNKNOWN" || strings.Contains(answer.Body.String(), "clientSecret") || strings.Contains(answer.Body.String(), "private_marker") {
		t.Fatalf("nested outcome %d %s %s related=%d", answer.Code, detail.Outcome, detail.Code, len(detail.RelatedTransactions))
	}
	req("GET", base+"operations/"+detail.OperationID, "", j, "admin", 404)
	req("GET", base+"operations/"+childID, "", j, "admin", 404)
	var unchanged op.Client
	ok(json.Unmarshal(req("GET", base+"clients/demo", "", j, "admin", 200), &unchanged))
	if unchanged.Revision != 3 {
		t.Fatal("nested failure changed client")
	}
	events := string(req("GET", base+"audit?action=oidc.login", "", j, "admin", 200))
	if !strings.Contains(events, "oidc.login") || strings.Contains(events, "clientSecret") || strings.Contains(events, "oidc.client.") {
		t.Fatal("audit query did not isolate actions")
	}
	req("GET", base+"audit?action=other", "", j, "admin", 422)
	req("GET", base+"audit?after=bad", "", j, "admin", 422)
	for _, query := range []string{"actor=a&actor=b", "before=yesterday", "from=bad", "from=2025-03-02T00:00:00Z&to=2024-03-02T00:00:00Z", "resourceHash=abc", "result=%20", "unsupported=x"} {
		req("GET", base+"audit?"+query, "", j, "admin", 422)
	}
	var records struct {
		Items []struct{ Actor, ResourceHash, Result string }
	}
	ok(json.Unmarshal([]byte(events), &records))
	event := records.Items[0]
	filter := url.Values{"actor": {event.Actor}, "resourceHash": {event.ResourceHash}, "result": {event.Result}, "from": {"2020-01-01T00:00:00Z"}, "to": {"2100-01-01T00:00:00Z"}}
	if !strings.Contains(string(req("GET", base+"audit?"+filter.Encode(), "", j, "admin", 200)), event.ResourceHash) {
		t.Fatal("audit filter lost event")
	}
	filter.Set("actor", "nobody")
	if strings.Contains(string(req("GET", base+"audit?"+filter.Encode(), "", j, "admin", 200)), event.ResourceHash) {
		t.Fatal("ignored actor filter")
	}
	bound := must(adminAuth(func() *http.Request {
		r := httptest.NewRequest("GET", base, nil)
		r.Header.Set("X-Test", "admin")
		return r
	}()))
	cfg.UOW = n.mgr
	checkCleanup(t, cfg, bound)
	activeKey := must(kr.Active(ctx, "oidc."+tenant))
	for _, k := range must(kr.List(ctx, "oidc."+tenant)) {
		if k.State == keyring.StateRetiring {
			ok(kr.Revoke(ctx, k.Purpose, k.ID))
		}
	}
	response := httptest.NewRecorder()
	server.ServeHTTP(response, httptest.NewRequest("GET", iss+"/jwks", nil))
	ok(json.Unmarshal(response.Body.Bytes(), &set))
	if response.Code != 200 || len(set.Keys) != 1 || set.Keys[0]["kid"] != activeKey.ID || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("revoked key or stale JWKS")
	}
	ok(kr.Revoke(ctx, activeKey.Purpose, activeKey.ID))
	// The reference RP retains a fetched key. The strict no-cache RP
	// constructs a fresh key set for each decision and rejects outages.
	fresh := func(raw string) error {
		verifier := oidc.NewVerifier(iss, oidc.NewRemoteKeySet(ctx, iss+"/jwks"), &oidc.Config{ClientID: "demo"})
		_, err := verifier.Verify(ctx, raw)
		return err
	}
	must(warm.Verify(ctx, oldID))
	if fresh(oldID) == nil {
		t.Fatal("cold RP accepted revoked key during outage")
	}
	if data := req("GET", iss+"/jwks", "", "", "", 503); strings.Contains(string(data), "keys") {
		t.Fatal("stale key fallback")
	}
	must(kr.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	req("GET", iss+"/jwks", "", "", "", 200)
	if fresh(oldID) == nil {
		t.Fatal("revoked ID token accepted after recovery")
	}
}

type lostResource struct{ database.Resource }

func (r lostResource) Begin(c context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	c, tx, e := r.Resource.Begin(c, o)
	if e != nil {
		return c, tx, e
	}
	return c, lostTx{tx}, nil
}

type lostTx struct{ uow.Transaction }

func (t lostTx) Commit(c context.Context) error {
	if e := t.Transaction.Commit(c); e != nil {
		return e
	}
	return errors.New("private_marker")
}

func (t lostTx) Release(c context.Context) error {
	if x, ok := t.Transaction.(interface{ Release(context.Context) error }); ok {
		return x.Release(c)
	}
	return nil
}
