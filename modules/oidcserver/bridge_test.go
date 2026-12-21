package oidcserver_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/modules/identity"
	upstream "github.com/pangolin-framework/pangolin/modules/identity/oidc"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/upstreamoidc"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"golang.org/x/oauth2"
)

type bridge struct {
	client           *upstream.Service
	nonce, challenge atomic.Value
	exchanges        atomic.Int32
	down             atomic.Bool
}

type hostResolver struct{ owner *bridge }

func (h *hostResolver) Resolve(ctx context.Context, in op.SessionRequest) (string, error) {
	if h.owner.down.Load() {
		return "", errors.New("authority offline")
	}
	if c, err := in.Request.Cookie("host"); err == nil {
		return c.Value, nil
	}
	return op.OPSession{}.Resolve(ctx, in)
}

type mixed struct{ owner *bridge }

func (m *mixed) Methods(ctx context.Context, in op.LoginContext) (op.LoginMethods, error) {
	methods, err := (op.LocalAuthentication{}).Methods(ctx, in)
	methods.External = map[string]op.ExternalMethod{"corp": upstreamoidc.Method(m.owner.client, in.Tenant, "corp", "Corporate SSO")}
	return methods, err
}
func (*bridge) DependsOn() []module.Ref { return []module.Ref{module.Of[op.Module]()} }
func (b *bridge) PostConfigure(r module.RootBuilder) error {
	if err := r.Services().ReplaceContract(module.Contract[op.SessionResolver](), func() *hostResolver { return &hostResolver{b} }, "host session", module.Singleton()); err != nil {
		return err
	}
	if e := r.Services().ReplaceContract(module.Contract[op.ACRProvider](), func() *assurance { return &assurance{} }, "trusted session", module.Singleton()); e != nil {
		return e
	}
	if e := r.Services().ReplaceContract(module.Contract[op.UserInfoClaimsProvider](), func() *directory { return &directory{} }, "test directory", module.Singleton()); e != nil {
		return e
	}
	return r.Services().ReplaceContract(module.Contract[op.AuthenticationProvider](), func() *mixed { return &mixed{b} }, "mixed login", module.Singleton())
}

func newBridge(t *testing.T, ctx context.Context, n *node, kr *keyring.Manager, tenant, account, issuer string) *bridge {
	b := &bridge{}
	if upstreamoidc.Method(nil, tenant, "corp", "Corp").Begin != nil {
		t.Fatal("unconfigured upstream")
	}
	key := must(rsa.GenerateKey(rand.Reader, 2048))
	signer := must(jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "corp")))
	mux := http.NewServeMux()
	idp := httptest.NewTLSServer(mux)
	t.Cleanup(idp.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": idp.URL, "authorization_endpoint": idp.URL + "/login", "token_endpoint": idp.URL + "/token", "jwks_uri": idp.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "corp", Use: "sig", Algorithm: "RS256"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		b.exchanges.Add(1)
		if b.challenge.Load() != oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) {
			w.WriteHeader(400)
			return
		}
		sub := "linked"
		if r.FormValue("code") == "unbound" {
			sub = "other"
		}
		raw := must(jwt.Signed(signer).Claims(map[string]any{"iss": idp.URL, "aud": "upstream", "sub": sub, "nonce": b.nonce.Load(), "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix()}).Serialize())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "private-upstream", "id_token": raw, "token_type": "Bearer"})
	})
	db := must(upstream.NewDBStore(n.db, n.d))
	b.client = must(upstream.NewService(upstream.Config{Store: db, Identity: n.svc, Encryptor: must(keyring.NewAESGCMEncryptor(kr, true)), HTTPClient: idp.Client(), AllowLoopback: true, LinkTx: func(c context.Context, tenantID string, fn func(context.Context) error) error {
		if _, attached := uow.Current(c); attached || tenantID != tenant {
			return errors.New("exchange inside OP transaction")
		}
		return n.mgr.Within(c, uow.Options{Mode: uow.ReadWrite}, fn)
	}}))
	p := must(b.client.UpsertProvider(ctx, upstream.ProviderConfig{ID: "corp", TenantID: tenant, Name: "Corp", ClientID: "upstream", ClientSecret: "test-only", IssuerURL: idp.URL, RedirectURL: issuer + "/external/callback", Enabled: true}))
	ok(db.CreateLink(ctx, upstream.ExternalLink{TenantID: tenant, ProviderID: p.ID, ProviderGeneration: p.Generation, IssuerURL: p.IssuerURL, ExternalSubject: "linked", AccountID: account, LinkedAt: time.Now()}))
	if _, err := upstreamoidc.Method(b.client, tenant, "corp", "Corp").Complete(ctx, "missing", "invalid"); err == nil {
		t.Fatal("unknown upstream state")
	}
	return b
}

func (b *bridge) exercise(t *testing.T, hc *http.Client, start string, ctx context.Context, tenant string, n *node, iss string) string {
	t.Helper()
	client := &http.Client{Transport: hc.Transport, Jar: must(cookiejar.New(nil)), CheckRedirect: hc.CheckRedirect}
	origin := strings.Split(iss, "/t/")[0]
	visit := func(target string, form url.Values, want int) (ui.View, string) {
		t.Helper()
		method := "GET"
		if form != nil {
			method = "POST"
		}
		r := must(http.NewRequestWithContext(ctx, method, target, strings.NewReader(form.Encode())))
		r.Header.Set("Accept", "application/json")
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", origin)
		}
		res := must(client.Do(r))
		defer res.Body.Close()
		raw := must(io.ReadAll(res.Body))
		if res.StatusCode != want || strings.Contains(string(raw), "private-upstream") || strings.Contains(string(raw), "link_ticket") {
			t.Fatalf("bridge %s status %d want %d", r.URL.Path, res.StatusCode, want)
		}
		var v ui.View
		if want == 200 {
			ok(json.Unmarshal(raw, &v))
		}
		return v, res.Header.Get("Location")
	}
	login := must(n.svc.Login(ctx, identity.LoginRequest{TenantID: tenant, Identifier: "demo", Password: "Test-only-3xy!"}))
	client.Jar.SetCookies(must(url.Parse(iss)), []*http.Cookie{{Name: "host", Path: "/", Value: login.SessionToken, Secure: true}})
	v, _ := visit(start, nil, 200)
	if v.Step != "consent" {
		t.Fatal("host session ignored")
	}
	_, loc := visit(start+"&prompt=none", nil, 303)
	if !strings.Contains(loc, "consent_required") {
		t.Fatal("silent consent")
	}
	for _, flags := range []string{"&prompt=login", "&max_age=0"} {
		v, _ = visit(start+flags, nil, 200)
		if v.Step != "login" || len(v.Providers) != 0 {
			t.Fatal("fresh login required")
		}
	}
	b.down.Store(true)
	visit(start, nil, 503)
	b.down.Store(false)
	ok(n.svc.RevokeSession(ctx, tenant, login.Account.ID, login.SessionID))
	v, _ = visit(start, nil, 200)
	if v.Step != "login" {
		t.Fatal("revoked host session reused")
	}
	client.Jar = must(cookiejar.New(nil))
	_, loc = visit(start+"&prompt=none", nil, 303)
	if !strings.Contains(loc, "login_required") {
		t.Fatal("no silent login without session")
	}
	visit(iss+"/external/callback?state=fake", nil, 403)
	visit(iss+"/authorize/missing", url.Values{"provider": {"corp"}, "csrf": {"bogus"}}, 403)
	invalid, _ := visit(start, nil, 200)
	visit(origin+invalid.Action, url.Values{"provider": {"other"}, "csrf": {invalid.CSRF}}, 403)
	visit(origin+invalid.Action, url.Values{"provider": {"corp"}, "csrf": {"bogus"}}, 403)
	_, refused := visit(origin+invalid.Action, url.Values{"csrf": {"bogus"}}, 303)
	if !strings.Contains(refused, "access_denied") {
		t.Fatal("invalid proof accepted")
	}
	begin := func() string {
		page, _ := visit(start, nil, 200)
		if page.Step != "login" || !page.ShowPassword || len(page.Providers) != 1 {
			t.Fatal("missing mixed methods")
		}
		_, location := visit(origin+page.Action, url.Values{"provider": {"corp"}, "csrf": {page.CSRF}}, 303)
		q := must(url.Parse(location)).Query()
		if q.Get("state") == "" || q.Get("state") == "state" || q.Get("redirect_uri") != iss+"/external/callback" {
			t.Fatal("invalid upstream binding")
		}
		b.challenge.Store(q.Get("code_challenge"))
		b.nonce.Store(q.Get("nonce"))
		return iss + "/external/callback?state=" + url.QueryEscape(q.Get("state")) + "&code="
	}
	callback := begin()
	browser := client.Jar
	client.Jar = must(cookiejar.New(nil))
	visit(callback+"foreign", nil, 403)
	if b.exchanges.Load() != 0 {
		t.Fatal("foreign browser caused token exchange")
	}
	client.Jar = browser
	visit(callback+"unbound", nil, 403)
	visit(callback+"replay", nil, 403)
	callback = begin()
	v, _ = visit(callback+"ok", nil, 200)
	if v.Step != "consent" {
		t.Fatal("callback did not resume consent")
	}
	visit(callback+"replay", nil, 403)
	if b.exchanges.Load() != 2 {
		t.Fatal("callback replayed")
	}
	_, loc = visit(origin+v.Action, url.Values{"decision": {"allow"}, "csrf": {v.CSRF}}, 303)
	if q := must(url.Parse(loc)).Query(); q.Get("code") == "" || q.Get("state") != "state" || q.Get("code") == "ok" {
		t.Fatal("missing local code")
	}
	return must(url.Parse(loc)).Query().Get("code")
}
