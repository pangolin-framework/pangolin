package oidcserver_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"golang.org/x/oauth2"
)

type assurance struct{ unavailable bool }

const testACR = "urn:example:verified-session"

func (*assurance) SupportedACRs(string) []string { return []string{testACR} }
func (p *assurance) ResolveACR(_ context.Context, r op.ACRRequest) (string, error) {
	if p.unavailable || r.Subject == "" || r.SessionID == "" || r.AuthTime.IsZero() || r.Tenant == "" || r.ClientID == "" {
		return "", errors.New("no evidence")
	}
	return testACR, nil
}

type directory struct {
	fail  bool
	calls atomic.Int64
}

func (*directory) SupportedUserInfoClaims(string) []string { return []string{"name"} }
func (d *directory) UserInfoClaims(_ context.Context, r op.UserInfoRequest) (op.UserInfoClaims, error) {
	d.calls.Add(1)
	if d.fail || r.Tenant == "" || r.Subject == "" || r.ClientID == "" {
		return op.UserInfoClaims{}, errors.New("no directory")
	}
	return op.UserInfoClaims{Name: "Demo Person"}, nil
}

func checkCompatibility(t *testing.T, a, b op.Config, rejoin func()) {
	ctx := t.Context()
	origin := strings.Split(a.Issuer, "/t/")[0]
	const cb = "https://client.example.org/cb"
	acr, dir := &assurance{}, &directory{}
	a.ACR, b.ACR = acr, acr
	a.UserInfo, b.UserInfo = dir, dir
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
	ok(json.Unmarshal(manage("clients", strings.Replace(strings.Replace(metadata, "remember", "postonly", 1), `"reuseConsent":true`, `"tokenEndpointAuthMethod":"client_secret_post","includeTenantID":true,"userInfoClaims":["name"]`, 1), 201), &result))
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
	manage("clients", strings.Replace(metadata, `"reuseConsent":true`, `"userInfoClaims":["sub"]`, 1), 422)
	visit(start()+"&claims=broken", nil, "", 400)
	manage("clients", `{"id":"browser","name":"Web","kind":"public","redirectUris":["https://client.example.org/cb"],"scopes":["openid"]}`, 201)
	public := rp
	public.ClientID = "browser"
	for _, target := range []string{public.AuthCodeURL("round"), strings.Replace(start(), "S256", "plain", 1)} {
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
		return map[string]string{"access": out["access_token"].(string), "id": out["id_token"].(string), "refresh": out["refresh_token"].(string)}
	}
	decodeToken := func(token string) map[string]any {
		t.Helper()
		var decoded map[string]any
		ok(json.Unmarshal(must(base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])), &decoded))
		return decoded
	}
	initialCode := grant()
	unbound := location(visit(rp.AuthCodeURL("round")+"&prompt=none", nil, "", 303))
	exchange := url.Values{"code": {unbound.Get("code")}, "grant_type": {"authorization_code"}, "redirect_uri": {cb}, "code_verifier": {verifier}}
	visit(a.Issuer+"/token", exchange, "remember", 400)
	exchange.Del("code_verifier")
	visit(a.Issuer+"/token", exchange, "remember", 200)
	visit(a.Issuer+"/token", exchange, "remember", 400)
	otherNode := b
	otherNode.ACR = nil
	server = must(op.New(ctx, otherNode))
	visit(a.Issuer+"/token", url.Values{"code": {initialCode.Get("code")}, "grant_type": {"authorization_code"}, "code_verifier": {verifier}, "redirect_uri": {cb}}, "remember", 503)
	server = first
	initial := redeem(initialCode, "remember")
	if decodeToken(initial["id"])["tenant_id"] != nil || decodeToken(initial["access"])["tenant_id"] != a.Tenant {
		t.Fatal("tenant claim locations")
	}
	server = second
	refreshResponse := visit(a.Issuer+"/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {initial["refresh"]}}, "remember", 200)
	var refreshed struct {
		ID string `json:"id_token"`
	}
	ok(json.Unmarshal(refreshResponse.Body.Bytes(), &refreshed))
	if refreshed.ID == "" || decodeToken(refreshed.ID)["acr"] != testACR || decodeToken(refreshed.ID)["tenant_id"] != nil {
		t.Fatal("incorrect refresh assertion")
	}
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
	userinfo := func(token string, f url.Values, code int) map[string]any {
		t.Helper()
		method := "GET"
		if f != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, a.Issuer+"/userinfo", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("userinfo %d want %d", w.Code, code)
		}
		var out map[string]any
		if code == 200 {
			ok(json.Unmarshal(w.Body.Bytes(), &out))
		} else if strings.Contains(w.Body.String(), "Demo Person") {
			t.Fatal("leak")
		}
		return out
	}
	nameRequest := "&claims=" + url.QueryEscape(`{"userinfo":{"name":{"essential":true}}}`)
	visit(start()+nameRequest, nil, "", 200)
	if len(view.UserInfoClaims) != 0 {
		t.Fatal("unregistered name offered")
	}
	unlisted := redeem(grant(), "remember")
	if userinfo(unlisted["access"], nil, 200)["name"] != nil || dir.calls.Load() != 0 {
		t.Fatal("unregistered claim")
	}
	rp.ClientID = "postonly"
	visit(start()+"&display=page", nil, "", 200)
	if !view.IncludeTenantID || len(view.UserInfoClaims) > 0 {
		t.Fatal("unexpected disclosure")
	}
	plain := redeem(grant(), "postonly")
	if decodeToken(plain["id"])["tenant_id"] != a.Tenant || userinfo(plain["access"], nil, 200)["name"] != nil || dir.calls.Load() != 0 {
		t.Fatal("client opt-in or unsolicited name")
	}
	visit(start()+nameRequest+"&acr_values=not-asserted", nil, "", 200)
	if len(view.UserInfoClaims) != 1 || view.UserInfoClaims[0] != "name" {
		t.Fatal("consent missing")
	}
	profile := redeem(grant(), "postonly")
	claims := decodeToken(profile["id"])
	if claims["acr"] != testACR || claims["name"] != nil {
		t.Fatal("assurance or ID claim")
	}
	consents := string(manage("consents", "", 200))
	if !strings.Contains(consents, `"userInfoClaims":["name"]`) || !strings.Contains(consents, `"includeTenantID":true`) || strings.Contains(consents, "Demo Person") {
		t.Fatal("consent disclosure summary")
	}
	access := profile["access"]
	for _, f := range []url.Values{nil, {}} {
		info := userinfo(access, f, 200)
		if info["name"] != "Demo Person" || info["sub"] != claims["sub"] || len(info) != 2 {
			t.Fatal("profile disclosure")
		}
	}
	form := url.Values{"access_token": {access}}
	if info := userinfo("", form, 200); info["sub"] != claims["sub"] || info["name"] != "Demo Person" {
		t.Fatal("form token returned a different profile")
	}
	userinfo(access, form, 400)
	userinfo("", url.Values{"access_token": {"bad"}}, 401)
	for _, header := range []string{"", "Basic " + access, "Other " + access} {
		req := httptest.NewRequest("GET", a.Issuer+"/userinfo", nil)
		req.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal("unexpected authentication scheme")
		}
	}
	visit(a.Issuer+"/userinfo?access_token=untrusted", nil, "", 400)
	dir.fail = true
	userinfo(access, nil, 503)
	dir.fail = false
	requireACR := func(value string) string {
		return "&claims=" + url.QueryEscape(fmt.Sprintf(`{"id_token":{"acr":{"essential":true,"values":[%q]}}}`, value))
	}
	assertError(location(visit(start()+requireACR("unknown"), nil, "", 303)), "access_denied")
	visit(start()+requireACR(testACR), nil, "", 200)
	redeem(grant(), "postonly")
	visit(start()+"&claims="+url.QueryEscape(`{"userinfo":{"name":{"value":"Other"}}}`), nil, "", 200)
	constrained := redeem(grant(), "postonly")
	if userinfo(constrained["access"], nil, 200)["name"] != nil {
		t.Fatal("mismatched name")
	}
	acr.unavailable = true
	visit(start(), nil, "", 503)
	acr.unavailable = false
	assertError(silent(""), "consent_required")
	visit(a.Issuer+"/logout?client_id=postonly&post_logout_redirect_uri="+url.QueryEscape(cb), nil, "", 400)
	visit(a.Issuer+"/logout?id_token_hint=bad", nil, "", 400)
	visit(a.Issuer+"/logout", nil, "", 200)
	original := jar["__Secure-op-sid"].Value
	other := must(b.Identity.(op.PasswordAuthenticator).Login(ctx, op.LoginRequest{TenantID: a.Tenant, Identifier: "demo", Password: "Test-only-3xy!"}))
	jar["__Secure-op-sid"].Value = other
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
	before := dir.calls.Load()
	userinfo(access, nil, 401)
	if dir.calls.Load() != before {
		t.Fatal("provider after revocation")
	}
	visit(action, proof, "", 403)
	assertError(silent(""), "login_required")
}
