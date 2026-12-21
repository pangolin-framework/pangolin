package oidcserver_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	store "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/upstreamoidc"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"golang.org/x/oauth2"
)

// Import testdata/keycloak-realm.json into an isolated Keycloak and set
// OIDC_TEST_KEYCLOAK_CA to its PEM. Only the loopback IdP receives credentials.
func TestKeycloakAcrossNodes(t *testing.T) {
	path := os.Getenv("OIDC_TEST_KEYCLOAK_CA")
	if path == "" {
		t.Skip("requires the local TLS Keycloak fixture")
	}
	pem := must(os.ReadFile(path))
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("fixture CA")
	}
	const tenant = "gate"
	const origin = "https://127.0.0.1:28446"
	const issuer = origin + "/t/" + tenant
	const idp = "https://127.0.0.1:28447"
	ctx := t.Context()
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM})))
	must(kr.Rotate(ctx, "oidc."+tenant, keyring.AlgRS256))
	file := t.TempDir() + "/op.db"
	nodeFor := func(seed bool) *op.Server {
		n := openNode(t, "sqlite", file, kr)
		enc := must(keyring.NewAESGCMEncryptor(kr, true))
		db := must(upstream.NewDBStore(n.db, n.d))
		records := must(store.New(n.d, enc))
		states := must(upstreamoidc.NewStateStore(tenant, n.mgr, records))
		svc := must(upstream.NewService(upstream.Config{Store: db, Identity: n.svc, Encryptor: enc, AllowLoopback: true, StateStore: states, LinkTx: func(c context.Context, _ string, fn func(context.Context) error) error {
			return n.mgr.Within(c, uow.Options{Mode: uow.ReadWrite}, fn)
		}}))
		if seed {
			user := must(n.svc.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
			p := must(svc.UpsertProvider(ctx, upstream.ProviderConfig{ID: "corp", TenantID: tenant, Name: "Corp", ClientID: "upstream", ClientSecret: "fixture-only", IssuerURL: idp + "/realms/oidc-gate", RedirectURL: issuer + "/external/callback", Enabled: true, CAPEM: string(pem)}))
			ok(db.CreateLink(ctx, upstream.ExternalLink{TenantID: tenant, ProviderID: p.ID, ProviderGeneration: p.Generation, IssuerURL: p.IssuerURL, ExternalSubject: "bc0ed39b-25fe-42cf-a9b6-e918da438e47", AccountID: user.ID, LinkedAt: time.Now()}))
		}
		return must(op.New(ctx, op.Config{Tenant: tenant, Issuer: issuer, Identity: n.identity, Keys: kr, Store: records, UOW: n.mgr, Audit: audit.NewRecorder(n.d), Authentication: &mixed{&bridge{client: svc}}, Product: "Gate", Clock: clock.System(), UserAudience: "reports", ServiceAudience: "worker", Scopes: []string{"api.read"}, Authorize: func(context.Context, op.Access) error { return nil }}))
	}
	server := nodeFor(true)
	secret := createRP(t, server, issuer, tenant, "demo", "https://rp.test/cb")
	cookies := map[string]*http.Cookie{}
	var v ui.View
	visit := func(target string, form url.Values, want int) string {
		t.Helper()
		method := "GET"
		if form != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		out := httptest.NewRecorder()
		server.ServeHTTP(out, r)
		if out.Code != want {
			t.Fatalf("local %s status %d want %d", r.URL.Path, out.Code, want)
		}
		for _, cookie := range out.Result().Cookies() {
			cookies[cookie.Name] = cookie
		}
		if want == 200 {
			ok(json.Unmarshal(out.Body.Bytes(), &v))
		}
		return out.Header().Get("Location")
	}
	verifier := oauth2.GenerateVerifier()
	rp := oauth2.Config{ClientID: "demo", Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize"}, RedirectURL: "https://rp.test/cb", Scopes: []string{"openid", "api.read"}}
	visit(rp.AuthCodeURL("outer", oauth2.S256ChallengeOption(verifier)), nil, 200)
	dest := visit(origin+v.Action, url.Values{"provider": {"corp"}, "csrf": {v.CSRF}}, 303)
	hc := &http.Client{Jar: must(cookiejar.New(nil)), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	defer hc.CloseIdleConnections()
	if !strings.HasPrefix(dest, idp+"/realms/oidc-gate/") {
		t.Fatal("wrong issuer")
	}
	form := must(hc.Get(dest))
	raw := must(io.ReadAll(io.LimitReader(form.Body, 1<<20)))
	form.Body.Close()
	action := regexp.MustCompile(`action="([^"]+)"`).FindSubmatch(raw)
	if len(action) != 2 {
		t.Fatal("missing Keycloak form", form.StatusCode)
	}
	post := html.UnescapeString(string(action[1]))
	if !strings.HasPrefix(post, idp+"/realms/oidc-gate/login-actions/") {
		t.Fatal("wrong form origin")
	}
	result := must(hc.PostForm(post, url.Values{"username": {"fixture"}, "password": {"Local-Only-42!"}}))
	result.Body.Close()
	callback := result.Header.Get("Location")
	if !strings.HasPrefix(callback, issuer+"/external/callback?") || must(url.Parse(callback)).Query().Get("code") == "" {
		t.Fatal("upstream login", result.StatusCode)
	}
	server = nodeFor(false)
	visit(callback, nil, 200)
	if v.Step != "consent" {
		t.Fatal("consent missing")
	}
	visit(callback, nil, 403)
	cb := must(url.Parse(visit(origin+v.Action, url.Values{"decision": {"allow"}, "csrf": {v.CSRF}}, 303)))
	code := cb.Query().Get("code")
	if code == "" || cb.Query().Get("state") != "outer" || code == must(url.Parse(callback)).Query().Get("code") {
		t.Fatal("wrong downstream code")
	}
	pair := exchange(t, server, issuer, secret, url.Values{"grant_type": {"authorization_code"}, "redirect_uri": {rp.RedirectURL}, "code": {code}, "code_verifier": {verifier}}.Encode(), 200)
	if pair["id_token"] == nil || pair["access_token"] == nil {
		t.Fatal("missing local tokens")
	}
}
