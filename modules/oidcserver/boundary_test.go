package oidcserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

// Even a replacement key provider must not expose the application's
// existing JWT signing key as the OP's active or retiring key.
type keySource struct {
	keyring.KeyRing
	active, retiring keyring.Key
	list             []keyring.KeyMetadata
	err              error
}

func (k keySource) Active(context.Context, string) (keyring.Key, error)         { return k.active, nil }
func (k keySource) List(context.Context, string) ([]keyring.KeyMetadata, error) { return k.list, k.err }
func (k keySource) Get(context.Context, string, string) (keyring.Key, error) {
	if k.retiring.ID == "" {
		return keyring.Key{}, errOffline
	}
	return k.retiring, nil
}

func TestSeparateJWTSigningPurpose(t *testing.T) {
	ctx := t.Context()
	// Provisioning the local signing purpose alone must never initialize
	// the OP or choose the legacy key as a fallback.
	manager := must(keyring.NewManager(must(keyring.NewMemoryStore())))
	must(manager.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgRS256))
	withoutOP := Server{cfg: Config{Tenant: "one", Keys: manager, Clock: clock.System()}}
	if _, err := withoutOP.keys(ctx); err == nil {
		t.Fatal("OP accepted local key as default")
	}
	if len(must(manager.List(ctx, "oidc.one"))) != 0 {
		t.Fatal("implicit provisioning")
	}
	now := clock.System().Now()
	local := must(keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgRS256, now))
	active := must(keyring.GenerateKey("oidc.one", keyring.AlgRS256, now))
	other := must(keyring.GenerateKey("oidc.two", keyring.AlgRS256, now))
	other.State = keyring.StateRetiring
	local.State = keyring.StateRetiring
	previous := local
	previous.Purpose = active.Purpose
	meta := []keyring.KeyMetadata{previous.Metadata()}
	localActive := local
	localActive.State = keyring.StateActive
	expired := active
	expired.ExpiresAt = &now
	malformed := active
	malformed.Material = keyring.SecretBytes{}
	unreadable := previous
	unreadable.Material = keyring.SecretBytes{}
	for name, src := range map[string]keySource{
		"local":                   {active: localActive},
		"expired":                 {active: expired},
		"invalid signer":          {active: malformed},
		"list down":               {active: active, err: errOffline},
		"retiring unavailable":    {active: active, list: meta},
		"foreign key material":    {active: active, list: meta, retiring: local},
		"foreign metadata":        {active: active, list: []keyring.KeyMetadata{other.Metadata()}, retiring: other},
		"invalid retiring signer": {active: active, list: meta, retiring: unreadable},
	} {
		s := Server{cfg: Config{Tenant: "one", Clock: clock.System(), Keys: src}}
		if _, e := s.keys(ctx); e == nil {
			t.Fatal(name)
		}
	}
}

type auditSource struct {
	page audit.QueryPage
	err  error
}

type authMethodStub struct {
	methods LoginMethods
	err     error
}

func (m authMethodStub) Methods(context.Context, LoginContext) (LoginMethods, error) {
	return m.methods, m.err
}

func TestLoginStepBoundaries(t *testing.T) {
	owned := Server{cfg: Config{Scopes: []string{"api.read"}, Owners: map[string]OwnerPolicy{"owned": {}}}}
	if _, err := owned.ownerStamp(t.Context(), "owned", ""); err == nil {
		t.Fatal("empty user acquired owner")
	}
	if owned.ownerMatches(t.Context(), "other", "user", map[string]any{"owner_stamp": "stale"}) {
		t.Fatal("tenant policy silently dropped owner")
	}
	if owned.validClient(Client{ID: "owned", Kind: "service", Name: "Service", Scopes: []string{"api.read"}}) {
		t.Fatal("machine obtained user scope")
	}
	s := &Server{cfg: Config{Sessions: OPSession{}, Authorize: func(context.Context, Access) error { return denied }}}
	client := &g.Client{ID: "app"}
	invoke := func(step string, methods authMethodStub, fields url.Values) {
		t.Helper()
		s.cfg.Authentication = methods
		a := &adapter{Server: s, clients: map[string]Client{"app": {Kind: "public", Revision: 1}}}
		x := &g.AuthnSession{ID: "challenge", Status: g.StatusPending, ClientID: "app", Store: map[string]any{"step": step, "revision": "1", "user": digest("demo"), "proof": digest("browser.csrf")}}
		x.Scopes = "openid"
		r := httptest.NewRequest("POST", "/authorize/challenge", nil)
		r.AddCookie(&http.Cookie{Name: "__Secure-op-challenge", Value: "browser"})
		r.PostForm = fields
		r.PostForm.Set("csrf", "csrf")
		out := httptest.NewRecorder()
		if status, e := a.interact(out, r, x, client); status != g.StatusFailure || e == nil || out.Body.Len() != 0 || out.Header().Get("Set-Cookie") != "" {
			t.Fatal("failed login advanced", step)
		}
	}
	unavailable := authMethodStub{err: errOffline}
	invoke("", unavailable, url.Values{})
	invoke("login", unavailable, url.Values{})
	invoke("login", authMethodStub{}, url.Values{})
	invoke("login", authMethodStub{methods: LoginMethods{External: map[string]ExternalMethod{"bad!": {}}}}, url.Values{})
	invoke("external", unavailable, url.Values{})
	invoke("unknown", unavailable, url.Values{})
	invoke("mfa", unavailable, url.Values{"username": {"switched"}})
	prompt := authMethodStub{methods: LoginMethods{Password: func(context.Context, identity.LoginRequest) (string, error) { return "", identity.ErrTOTPRequired }}}
	invoke("mfa", prompt, url.Values{"username": {"demo"}})
	invoke("mfa", prompt, url.Values{"username": {"demo"}, "totp": {"123456"}, "recovery": {"unused"}})
	onlyExternal := authMethodStub{methods: LoginMethods{External: map[string]ExternalMethod{"test": {Label: "External", Begin: func(context.Context) (string, string, error) { return "", "", errOffline }, Complete: func(context.Context, string, string) (string, error) { return "", errOffline }}}}}
	invoke("", onlyExternal, url.Values{})
	invoke("login", onlyExternal, url.Values{})
}

func (a auditSource) Query(context.Context, audit.QueryFilter) (audit.QueryPage, error) {
	return a.page, a.err
}

func TestAuditReaderIsolation(t *testing.T) {
	s := &Server{cfg: Config{Tenant: "one"}}
	allowed := func(action, key string) bool { return action == "audit.read" && key != "blocked" }
	query := func() (any, error) {
		return s.auditEvents(t.Context(), httptest.NewRequest("GET", "/audit?action=oidc.login&after=1", nil), allowed)
	}
	if _, e := query(); !errors.Is(e, missing) {
		t.Fatal("reader required")
	}
	s.cfg.AuditReader = auditSource{err: errOffline}
	if _, e := query(); !errors.Is(e, errOffline) {
		t.Fatal("fault suppressed")
	}
	if _, e := s.auditEvents(t.Context(), nil, func(string, string) bool { return false }); !errors.Is(e, denied) {
		t.Fatal("audit permission ignored")
	}
	row := audit.StoredRecord{ID: "visible", Action: "oidc.login", ScopeKind: "tenant", TenantID: "one", ScopeID: "one", Trace: "sensitive"}
	for _, change := range []func(*audit.StoredRecord){
		func(x *audit.StoredRecord) { x.TenantID = "two" }, func(x *audit.StoredRecord) { x.ScopeID = "two" }, func(x *audit.StoredRecord) { x.ScopeKind = "org.organization" }, func(x *audit.StoredRecord) { x.Action = "oidc.logout" },
	} {
		wrong := row
		change(&wrong)
		s.cfg.AuditReader = auditSource{page: audit.QueryPage{Records: []audit.StoredRecord{row, wrong}}}
		if result, e := query(); !errors.Is(e, denied) || result != nil {
			t.Fatal("mixed audit result")
		}
	}
	hidden := row
	hidden.ID = "blocked"
	s.cfg.AuditReader = auditSource{page: audit.QueryPage{Records: []audit.StoredRecord{row, hidden}, Total: 4}}
	raw := string(must(json.Marshal(must(query()))))
	if strings.Contains(raw, "blocked") || strings.Contains(raw, "sensitive") || !strings.Contains(raw, "visible") || !strings.Contains(raw, `"next":"3"`) {
		t.Fatal("projection")
	}
}

func TestMalformedCleanupRecords(t *testing.T) {
	s := &Server{cfg: Config{Store: brokenStore{}}}
	for _, k := range sweepKinds {
		if k == "consent" {
			continue
		}
		if remove, e := s.expired(t.Context(), k, "id", []byte("{"), 100); remove || e == nil {
			t.Fatal("removed malformed record", k)
		}
	}
	for _, k := range []string{"operation", "grant", "session"} {
		if remove, e := s.expired(t.Context(), k, "id", []byte("{}"), 100); remove || e != nil {
			t.Fatal("legacy record", k)
		}
	}
	if remove, e := s.expired(t.Context(), "external", "id", []byte(`{"Interaction":"id"}`), 100); remove || !errors.Is(e, errOffline) {
		t.Fatal("missing authority")
	}
}

func TestBrowserReturnValidation(t *testing.T) {
	r := httptest.NewRequest("POST", "/authorize/continue", nil)
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	for _, target := range []string{"javascript:bad", "//other", "https://a.test/\r\nHeader:"} {
		out := httptest.NewRecorder()
		if !browserReturn(out, r, target) || out.Code != 503 || strings.Contains(out.Body.String(), target) {
			t.Fatal("invalid navigation target")
		}
	}
	out := httptest.NewRecorder()
	if !browserReturn(out, r, "https://rp.test/cb?a=1&b=%23") || !strings.Contains(out.Body.String(), "a=1&amp;b=%23") || out.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("callback not preserved")
	}
}
