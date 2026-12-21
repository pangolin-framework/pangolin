package oidcserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"golang.org/x/oauth2"
)

func checkCompatibility(t *testing.T, a, b op.Config, rejoin func()) {
	ctx := t.Context()
	origin := strings.Split(a.Issuer, "/t/")[0]
	const cb = "https://client.example.org/cb"
	first, second := must(op.New(ctx, a)), must(op.New(ctx, b))
	admin := must(first.Admin(origin, func(r *http.Request) (context.Context, error) { return boundUser(r.Context(), a.Tenant, "admin"), nil }))
	manage := func(path, body string, status int) []byte {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, a.Issuer+"/api/v1/oidc-admin/"+path, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("admin %s got %d want %d", path, w.Code, status)
		}
		return w.Body.Bytes()
	}
	metadata := `{"id":"remember","name":"RP","kind":"confidential","redirectUris":["https://client.example.org/cb"],"scopes":["openid","api.read"],"reuseConsent":true}`
	manage("clients", strings.Replace(metadata, `"reuseConsent":true`, `"tokenEndpointAuthMethod":"unknown"`, 1), 422)
	var result struct {
		Secret string `json:"clientSecret"`
	}
	ok(json.Unmarshal(manage("clients", metadata, 201), &result))
	secret := result.Secret
	ok(json.Unmarshal(manage("clients", strings.Replace(strings.Replace(metadata, "remember", "postonly", 1), `"reuseConsent":true`, `"tokenEndpointAuthMethod":"client_secret_post"`, 1), 201), &result))
	postSecret := result.Secret
	server := first
	jar := map[string]*http.Cookie{}
	var view ui.View
	visit := func(target string, f url.Values, auth string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if f != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, target, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Origin", origin)
		if auth != "" {
			r.SetBasicAuth(auth, map[string]string{"remember": secret, "postonly": postSecret}[auth])
		}
		for _, c := range jar {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("path %s got %d want %d", r.URL.Path, w.Code, status)
		}
		for _, c := range w.Result().Cookies() {
			jar[c.Name] = c
		}
		if status == 200 {
			view = ui.View{}
			ok(json.Unmarshal(w.Body.Bytes(), &view))
		}
		return w
	}
	location := func(w *httptest.ResponseRecorder) url.Values {
		t.Helper()
		loc := must(url.Parse(w.Header().Get("Location")))
		if loc.Host != "client.example.org" || loc.Path != "/cb" {
			t.Fatal("foreign redirect")
		}
		return loc.Query()
	}
	verifier := oauth2.GenerateVerifier()
	rp := oauth2.Config{ClientID: "remember", RedirectURL: cb, Scopes: []string{"openid"}, Endpoint: oauth2.Endpoint{AuthURL: a.Issuer + "/authorize"}}
	start := func() string { return rp.AuthCodeURL("round", oauth2.S256ChallengeOption(verifier)) }
	silent := func(extra string) url.Values { return location(visit(start()+"&prompt=none"+extra, nil, "", 303)) }
	assertError := func(q url.Values, code string) {
		t.Helper()
		if q.Get("error") != code || q.Get("code") != "" {
			t.Fatalf("got %s want %s", q.Get("error"), code)
		}
	}
	assertError(silent(""), "login_required")
	for _, target := range []string{rp.AuthCodeURL("round"), strings.Replace(start(), "S256", "plain", 1)} {
		assertError(location(visit(target, nil, "", 303)), "invalid_request")
	}
	visit(strings.Replace(start(), "remember", "unknown", 1)+"&request=invalid", nil, "", 400)
	assertError(location(visit(start()+"&request=unsupported", nil, "", 303)), "request_not_supported")
	assertError(location(visit(start()+"&request_uri=unsupported", nil, "", 303)), "request_uri_not_supported")
	visit(start()+"&request_uri=unsupported&request=unsupported", nil, "", 400)
	if visit(strings.Replace(start(), url.QueryEscape(cb), url.QueryEscape("https://bad.example.org"), 1)+"&request=bad", nil, "", 400).Header().Get("Location") != "" {
		t.Fatal("untrusted redirect")
	}
	for _, path := range []string{"token", "introspect", "revoke"} {
		for _, key := range []string{"client_secret", "client_assertion"} {
			w := visit(a.Issuer+"/"+path, url.Values{key: {secret}}, "remember", 400)
			if !strings.Contains(w.Body.String(), "invalid_request") {
				t.Fatal("mixed credentials not rejected")
			}
		}
	}
	visit(start()+"&display=popup&acr_values=1+2", nil, "", 200)
	visit(origin+view.Action, url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {view.CSRF}}, "", 200)
	if view.Step != "consent" {
		t.Fatal("explicit consent required")
	}
	assertError(silent(""), "consent_required")
	grant := func() url.Values {
		t.Helper()
		if view.Step != "consent" {
			t.Fatalf("step %q", view.Step)
		}
		return location(visit(origin+view.Action, url.Values{"csrf": {view.CSRF}, "decision": {"allow"}}, "", 303))
	}
	redeem := func(q url.Values, client string) map[string]string {
		t.Helper()
		if q.Get("code") == "" || q.Get("state") != "round" {
			t.Fatalf("no code %q", q.Get("error"))
		}
		f := url.Values{"code": {q.Get("code")}, "grant_type": {"authorization_code"}, "code_verifier": {verifier}, "redirect_uri": {cb}}
		f.Set("client_secret", secret)
		visit(a.Issuer+"/token", f, client, 400)
		f.Del("client_secret")
		if client == "postonly" {
			visit(a.Issuer+"/token", f, client, 401)
			f.Set("client_id", client)
			f.Set("client_secret", postSecret)
			client = ""
		}
		w := visit(a.Issuer+"/token", f, client, 200)
		var out map[string]any
		ok(json.Unmarshal(w.Body.Bytes(), &out))
		return map[string]string{"access": out["access_token"].(string), "id": out["id_token"].(string)}
	}
	initial := redeem(grant(), "remember")
	server = second
	assertError(silent("&max_age=0"), "login_required")
	assertError(silent("&authorization_details=%5B%5D"), "consent_required")
	rp.Scopes = append(rp.Scopes, "api.read")
	assertError(silent(""), "consent_required")
	rp.Scopes = rp.Scopes[:1]
	reused := redeem(silent("&id_token_hint="+url.QueryEscape(initial["id"])), "remember")
	visit(start()+"&prompt=consent", nil, "", 200)
	if view.Step != "consent" {
		t.Fatal("forced consent bypassed")
	}
	active := func(token string) bool {
		w := visit(a.Issuer+"/introspect", url.Values{"token": {token}}, "remember", 200)
		var x struct{ Active bool }
		ok(json.Unmarshal(w.Body.Bytes(), &x))
		return x.Active
	}
	if !active(reused["access"]) {
		t.Fatal("reused grant inactive")
	}
	var list struct {
		Items []struct {
			ID, ClientID string
			Revision     int64
		}
	}
	ok(json.Unmarshal(manage("consents", "", 200), &list))
	matched := 0
	for _, it := range list.Items {
		if it.ClientID == "remember" {
			matched++
			manage("consents/"+it.ID+"/revoke", fmt.Sprintf(`{"revision":%d}`, it.Revision), 200)
		}
	}
	if matched != 1 || active(initial["access"]) || active(reused["access"]) {
		t.Fatal("consent revocation did not cascade")
	}
	assertError(silent(""), "consent_required")
	visit(start(), nil, "", 200)
	renewed := redeem(grant(), "remember")
	rejoin()
	if active(renewed["access"]) {
		t.Fatal("membership revision was ignored")
	}
	assertError(silent(""), "consent_required")
	rp.ClientID = "postonly"
	visit(start()+"&display=page", nil, "", 200)
	redeem(grant(), "postonly")
	assertError(silent(""), "consent_required")
	visit(a.Issuer+"/logout?client_id=postonly&post_logout_redirect_uri="+url.QueryEscape(cb), nil, "", 400)
	visit(a.Issuer+"/logout?id_token_hint=bad", nil, "", 400)
	visit(a.Issuer+"/logout", nil, "", 200)
	original := jar["__Secure-op-sid"].Value
	other := must(b.Identity.(*identity.Service).Login(ctx, identity.LoginRequest{TenantID: a.Tenant, Identifier: "demo", Password: "Test-only-3xy!"}))
	jar["__Secure-op-sid"].Value = other.SessionToken
	visit(origin+view.Action, url.Values{"csrf": {view.CSRF}, "decision": {"logout"}}, "", 403)
	jar["__Secure-op-sid"].Value = original
	visit(a.Issuer+"/logout", nil, "", 200)
	visit(origin+view.Action, url.Values{"csrf": {"wrong"}, "decision": {"logout"}}, "", 403)
	visit(a.Issuer+"/logout?state=opaque", nil, "", 200)
	if view.Step != "logout" {
		t.Fatal("logout confirmation missing")
	}
	action := origin + view.Action
	proof := url.Values{"csrf": {view.CSRF}, "decision": {"logout"}}
	visit(action, proof, "", 204)
	visit(action, proof, "", 403)
	assertError(silent(""), "login_required")
}
