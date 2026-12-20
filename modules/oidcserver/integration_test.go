package oidcserver_test

import (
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
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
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
		runner := must(migration.New(db, d, migration.JoinFS(map[string]fs.FS{"upstream": upstream.MigrationsFor(d.Engine), "identity": iddb.MigrationsFor(d.Engine), "oidcserver": store.MigrationsFor(d.Engine), "events": ev.MigrationsFor(d.Engine), "audit": audit.MigrationsFor(d.Engine)}), 4400002, 5000000))
		ok(runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}, {Module: "audit", Directory: "audit"}, {Module: "events", Directory: "events"}, {Module: "upstream", Directory: "upstream", DependsOn: []string{"identity"}}, {Module: "oidcserver", Directory: "oidcserver"}}))
	}
	svc := must(identity.NewService(identity.Config{Store: must(iddb.NewStore(db, d)), KeyRing: kr, Encryptor: must(keyring.NewAESGCMEncryptor(kr, true)), Issuer: "https://id.test", Audience: "api", PasswordParams: identity.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}}))
	return &node{d, db, defaults, m, svc, r}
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
	must(kr.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	account := must(n.svc.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
	cfg := op.Config{Tenant: tenant, Issuer: iss, Product: "Example", UserAudience: "reports", ServiceAudience: "worker", Scopes: []string{"api.read"}, Keys: kr, Clock: clock.System(), Identity: n.svc, UOW: n.mgr, Store: must(store.New(n.d, must(keyring.NewAESGCMEncryptor(kr, true)))), Audit: audit.NewRecorder(n.d)}
	log := &faultAudit{Auditor: cfg.Audit}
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
	host := must(rt.New(rt.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, []config.Source{{Name: "defaults", Values: map[string]string{"uow.default_timeout": "5s", "uow.cleanup_timeout": "2s", "uow.hook_timeout": "1s", "uow.max_requires_new_depth": "4"}}}))
	bridge := newBridge(t, ctx, n, kr, tenant, account.ID, iss)
	root := &op.Module{Tenants: []op.Config{cfg}}
	ok(rt.StartRoot(ctx, host, root, &ui.Module{}, bridge))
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
		var step ui.View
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
	page := must(hc.Get(start))
	html := string(must(io.ReadAll(page.Body)))
	page.Body.Close()
	if page.Header.Get("Referrer-Policy") != "strict-origin" || !strings.Contains(html, `name="csrf"`) || !strings.Contains(html, `type="password"`) || !strings.Contains(html, "Corporate SSO") {
		t.Fatal("missing HTML login")
	}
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
	id := must(rp.Verifier(&oidc.Config{ClientID: "demo"}).Verify(ctx, pair["id_token"].(string)))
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
	peerConfig.UOW, peerConfig.Identity = peerNode.mgr, peerNode.svc
	peerConfig.Store = must(store.New(peerNode.d, must(keyring.NewAESGCMEncryptor(kr, true))))
	peer := must(op.New(ctx, peerConfig))
	race := func(v url.Values) {
		type reply struct {
			status  int
			payload map[string]any
		}
		replies := make(chan reply, 2)
		start := make(chan struct{})
		for _, handler := range []*op.Server{server, peer} {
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
	race(authorize())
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
	race(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {issued["refresh_token"].(string)}})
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
	var logout ui.View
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
	var step ui.View
	ok(json.Unmarshal(req("GET", start+"&prompt=login", "", form, "", 200), &step))
	login := url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {step.CSRF}}
	ok(json.Unmarshal(req("POST", srv.URL+step.Action, login.Encode(), form, "", 200), &step))
	if step.Step != "mfa" {
		t.Fatal("missing second factor")
	}
	login.Set("csrf", step.CSRF)
	login.Set("recovery", codes[0])
	ok(json.Unmarshal(req("POST", srv.URL+step.Action, login.Encode(), form, "", 200), &step))
	if step.Step != "consent" {
		t.Fatal("recovery code did not complete MFA")
	}
	refusal := req("POST", srv.URL+step.Action, url.Values{"decision": {"deny"}, "csrf": {step.CSRF}}.Encode(), form, "", 303)
	if !strings.Contains(string(refusal), "error=access_denied") {
		t.Fatal("consent refusal ignored")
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
