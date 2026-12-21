package oidcserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	store "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"golang.org/x/oauth2"
)

// Test-only IPC over anonymous pipes. Never pass credentials, keys or token
// responses through command arguments, filesystem fixtures or test logs.
type fixtureKey struct {
	Meta keyring.KeyMetadata
	Data []byte
}
type peerInput struct {
	Engine, File, Issuer, Tenant, Body, Secret string
	Keys                                       []fixtureKey
}
type peerReply struct {
	Status  int
	Payload map[string]any
}

func TestTokenProcess(t *testing.T) {
	if os.Getenv("OIDC_PEER_PIPE") != "1" {
		return
	}
	var in peerInput
	dec := json.NewDecoder(os.Stdin)
	ok(dec.Decode(&in))
	var keys []keyring.Key
	for _, v := range in.Keys {
		k := v.Meta
		keys = append(keys, keyring.Key{ID: k.ID, Algorithm: k.Algorithm, State: k.State, CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, Purpose: k.Purpose, Material: keyring.NewSecretBytes(v.Data)})
	}
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore(keys...))))
	n := openNode(t, in.Engine, in.File, kr)
	cfg := op.Config{Tenant: in.Tenant, Issuer: in.Issuer, Product: "Example", UserAudience: "reports", ServiceAudience: "worker", Scopes: []string{"api.read"}, Keys: kr, Clock: clock.System(), Identity: n.identity, UOW: n.mgr, Store: must(store.New(n.d, must(keyring.NewAESGCMEncryptor(kr, true)))), Audit: audit.NewRecorder(n.d)}
	cfg.ACR, cfg.UserInfo = &assurance{}, &directory{}
	cfg.Authorize = func(context.Context, op.Access) error { return nil }
	cfg.Mappings = map[string]op.Mapping{"pg_roles": {Scope: "api.read", Resolve: func(context.Context, op.Access) ([]string, error) { return []string{"reader"}, nil }}}
	server := must(op.New(t.Context(), cfg))
	if in.Body == "" {
		in.Body = authorizeInPeer(t, server, in.Issuer)
	}
	r := httptest.NewRequest("POST", in.Issuer+"/token", strings.NewReader(in.Body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetBasicAuth("demo", in.Secret)
	fmt.Println("READY")
	var start bool
	ok(dec.Decode(&start))
	if !start {
		t.Fatal("missing barrier")
	}
	out := httptest.NewRecorder()
	server.ServeHTTP(out, r)
	result := peerReply{Status: out.Code}
	ok(json.Unmarshal(out.Body.Bytes(), &result.Payload))
	fmt.Println("RESULT " + string(must(json.Marshal(result))))
}

// Build this test file against a previous checkout to issue a genuine
// historical grant. Only public HTTP and the existing test fixtures are used.
func authorizeInPeer(t *testing.T, server http.Handler, issuer string) string {
	return peerConsent(t, server, issuer, nil)
}

// A mutation between authentication and consent must prevent issuance.
func peerConsent(t *testing.T, server http.Handler, issuer string, mutate func(map[string]*http.Cookie)) string {
	t.Helper()
	u := must(url.Parse(issuer))
	origin := "https://" + u.Host
	cookies := map[string]*http.Cookie{}
	var step struct{ Action, CSRF, Step string }
	visit := func(target string, form url.Values, want int) string {
		method := "GET"
		if form != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		server.ServeHTTP(out, r)
		if out.Code != want {
			t.Fatal("peer authorization", out.Code)
		}
		for _, cookie := range out.Result().Cookies() {
			cookies[cookie.Name] = cookie
		}
		if want == 200 {
			ok(json.Unmarshal(out.Body.Bytes(), &step))
		}
		return out.Header().Get("Location")
	}
	verifier := oauth2.GenerateVerifier()
	rp := oauth2.Config{ClientID: "demo", Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize"}, RedirectURL: "https://rp.test/cb", Scopes: []string{"openid", "api.read"}}
	visit(rp.AuthCodeURL("previous", oauth2.S256ChallengeOption(verifier)), nil, 200)
	visit(origin+step.Action, url.Values{"username": {"demo"}, "password": {"Test-only-3xy!"}, "csrf": {step.CSRF}}, 200)
	if mutate != nil {
		mutate(cookies)
	}
	cb := must(url.Parse(visit(origin+step.Action, url.Values{"decision": {"allow"}, "csrf": {step.CSRF}}, 303)))
	if mutate != nil {
		if cb.Query().Get("error") != "access_denied" || cb.Query().Get("code") != "" {
			t.Fatal("invalidated consent issued a code")
		}
		return ""
	}
	if cb.Query().Get("state") != "previous" || cb.Query().Get("code") == "" {
		t.Fatal("peer grant")
	}
	return url.Values{"code": {cb.Query().Get("code")}, "grant_type": {"authorization_code"}, "redirect_uri": {rp.RedirectURL}, "code_verifier": {verifier}}.Encode()
}

// Start a fresh process after the grant is committed. It must reopen the
// database, validate migrations and join the barrier before either request runs.
func processPeer(t *testing.T, kr *keyring.Manager, in peerInput) func() peerReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	for _, purpose := range []string{"oidc." + in.Tenant, "oidc.records." + in.Tenant, keyring.PurposeJWTSigning, keyring.PurposeSettingsEncryption} {
		for _, meta := range must(kr.List(ctx, purpose)) {
			k := must(kr.Get(ctx, purpose, meta.ID))
			in.Keys = append(in.Keys, fixtureKey{meta, k.Material.Bytes()})
		}
	}
	path := must(os.Executable())
	if in.Body == "" {
		path = os.Getenv("OIDC_PREVIOUS_TEST_BINARY")
	}
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestTokenProcess$", "-test.timeout=50s")
	cmd.Env = append(os.Environ(), "OIDC_PEER_PIPE=1")
	out := bufio.NewScanner(must(cmd.StdoutPipe()))
	pipe := must(cmd.StdinPipe())
	ok(cmd.Start())
	enc := json.NewEncoder(pipe)
	ok(enc.Encode(in))
	if !out.Scan() || out.Text() != "READY" {
		cancel()
		_ = cmd.Wait()
		t.Fatal("child could not load the persisted fixture")
	}
	return func() peerReply {
		defer cancel()
		defer pipe.Close()
		var v peerReply
		if enc.Encode(true) != nil {
			_ = cmd.Wait()
			return v
		}
		for out.Scan() {
			if line, ok := strings.CutPrefix(out.Text(), "RESULT "); ok {
				if json.Unmarshal([]byte(line), &v) != nil {
					v = peerReply{}
				}
			}
		}
		if cmd.Wait() != nil || out.Err() != nil {
			return peerReply{}
		}
		return v
	}
}

func FuzzOPRequestBoundaries(f *testing.F) {
	f.Add("__Secure-op-sid=first")
	f.Add("__Secure-op-sid=first; __Secure-op-sid=second")
	f.Add("other=x; __Secure-op-sid=\"example\"")
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 4096 {
			return
		}
		r := &http.Request{Header: make(http.Header)}
		r.Header.Set("Cookie", raw)
		if token, err := (op.OPSession{}).Resolve(t.Context(), op.SessionRequest{Request: r}); err != nil || token != "" && len(r.CookiesNamed("__Secure-op-sid")) != 1 {
			t.Fatal("ambiguous cookie")
		}
	})
}
