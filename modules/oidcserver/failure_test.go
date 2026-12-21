package oidcserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

var errOffline = errors.New("storage offline")

// Only the record under test is readable. All other I/O fails, never "missing".
type brokenStore struct {
	Store
	kind  string
	value any
}

func (s brokenStore) Read(_ context.Context, kind, id string) ([]byte, int64, error) {
	if s.kind == kind {
		return must(json.Marshal(s.value)), 1, nil
	}
	return nil, 0, errOffline
}
func (brokenStore) Lock(context.Context, string, string) error                 { return errOffline }
func (brokenStore) Write(context.Context, string, string, int64, []byte) error { return errOffline }
func (brokenStore) IDs(context.Context, string, string, int) ([]string, error) {
	return nil, errOffline
}

func TestConsentLookupFailsClosed(t *testing.T) {
	ctx := t.Context()
	cl := Client{ID: "app", Revision: 1, ReuseConsent: true}
	s := &Server{cfg: Config{Clock: clock.System(), Store: brokenStore{}}}
	a := &adapter{Server: s, clients: map[string]Client{cl.ID: cl}}
	x := &g.Grant{ID: "id", ClientID: cl.ID, Subject: "user", Store: map[string]any{"sid": "session"}}
	if err := a.saveConsent(ctx, x, cl); !errors.Is(err, errOffline) {
		t.Fatal("index read failure", err)
	}
	if status, err := a.silent(ctx, &g.AuthnSession{}, cl, x.Subject); status != g.StatusFailure || !errors.Is(err, errOffline) {
		t.Fatal("authority unavailable", err)
	}
	s.cfg.Store = brokenStore{kind: "approval", value: consentIndex{Source: "old", ExpiresAt: 1}}
	if err := a.saveConsent(ctx, x, cl); !errors.Is(err, errOffline) {
		t.Fatal("index write failure", err)
	}
	if status, err := a.silent(ctx, &g.AuthnSession{}, cl, x.Subject); status != g.StatusFailure || !errors.Is(err, denied) {
		t.Fatal("expired approval", err)
	}
	for _, source := range []any{nil, "", 1} {
		x.Store["consent_source"] = source
		if _, rev, err := a.currentConsent(ctx, x); rev != 0 || err != nil {
			t.Fatal("invalid source", rev, err)
		}
	}
	x.Store["consent_source"] = "old"
	key := a.consentBinding(cl, x.Subject, "", "", x.Store)
	for _, item := range []consent{
		{Binding: key, ExpiresAt: s.cfg.Clock.Now().Unix()},
		{Binding: key, ExpiresAt: s.cfg.Clock.Now().Unix() + 60, Revoked: true},
		{Binding: "other", ExpiresAt: s.cfg.Clock.Now().Unix() + 60},
	} {
		s.cfg.Store = brokenStore{kind: "consent", value: item}
		if _, rev, err := a.currentConsent(ctx, x); rev != 0 || err != nil {
			t.Fatal("inactive consent", rev, err)
		}
	}
	s.cfg.Store = brokenStore{kind: "consent", value: consent{Binding: key, ExpiresAt: s.cfg.Clock.Now().Unix() + 60}}
	if _, rev, err := a.currentConsent(ctx, x); rev != 0 || !errors.Is(err, errOffline) {
		t.Fatal("missing source grant authority", rev, err)
	}
}

func TestStorageFailureIsNotMissing(t *testing.T) {
	ctx := t.Context()
	s := &Server{cfg: Config{Clock: clock.System(), Store: brokenStore{}, Authorize: func(context.Context, Access) error { return nil }}}
	for _, path := range []string{"clients", "operations/x", "clients/x", "grants"} {
		if _, e := s.manage(ctx, "admin", httptest.NewRequest("GET", "/", nil), path); !errors.Is(e, errOffline) {
			t.Fatal(path, e)
		}
	}
	for _, action := range []string{"grant.revoke", "consent.revoke", "session.revoke"} {
		if err := s.revoke(ctx, "x", 1, action); !errors.Is(err, errOffline) {
			t.Fatal(action, err)
		}
	}
	if _, err := s.grantSummary(ctx, "x"); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if !errors.Is(s.record(ctx, "login", "x"), uow.ErrRequired) {
		t.Fatal("audit outside UOW")
	}
	for _, route := range []string{"/authorize/", "/logout/", "/token", "/userinfo"} {
		a := &adapter{Server: s, route: route, versions: map[string]int64{}}
		r := httptest.NewRequest("POST", route+"x", nil)
		r.PostForm = map[string][]string{"code": {"x"}}
		r.Form = r.PostForm
		if route == "/userinfo" {
			r.Header.Set("Authorization", "Bearer a.eyJjbGllbnRfaWQiOiJ4In0.c")
		}
		if err := a.handle(ctx, &response{}, r); !errors.Is(err, errOffline) {
			t.Fatal(route, err)
		}
	}
	a := &adapter{Server: s, clients: map[string]Client{"app": {ID: "app", Revision: 1}}, versions: map[string]int64{}}
	x := &g.Grant{ID: "id", ClientID: "app", Store: map[string]any{"revision": "1"}}
	if err := a.SaveGrant(ctx, x); !errors.Is(err, errOffline) || !errors.Is(a.failure, errOffline) {
		t.Fatal("ignored consent storage failure")
	}
	s.cfg.Store = brokenStore{kind: "grant", value: x}
	if _, err := a.Grant(ctx, "id"); !errors.Is(err, errOffline) {
		t.Fatal("missing consent treated as permission")
	}
	s.cfg.Store = brokenStore{kind: "code", value: "id"}
	if _, err := a.GrantByAuthCode(ctx, "x"); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if _, err := a.GrantByRefreshToken(ctx, "x"); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if err := a.SaveSession(ctx, &g.AuthnSession{ID: "x"}); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if err := a.jti(ctx, "id"); !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if err := a.jti(ctx, ""); err == nil {
		t.Fatal("empty jti")
	}
	if err := a.SaveGrant(ctx, &g.Grant{}); err == nil {
		t.Fatal("unknown client")
	}
	if err := a.SaveGrant(ctx, &g.Grant{ClientID: "app"}); err == nil {
		t.Fatal("missing policy revision")
	}
	if _, err := a.byToken(ctx, "code", ""); err == nil {
		t.Fatal("empty code")
	}
}

type brokenUI struct{ err error }

func (u brokenUI) Render(context.Context, interactionui.View) ([]byte, error) { return nil, u.err }

func TestInteractionFailsClosed(t *testing.T) {
	for _, e := range []error{nil, errOffline} {
		a := &adapter{Server: &Server{cfg: Config{UI: brokenUI{e}}}}
		out := httptest.NewRecorder()
		if _, err := a.render(out, httptest.NewRequest("GET", "/", nil), interactionui.View{}, "id"); err == nil || a.failure == nil || out.Header().Get("Set-Cookie") != "" {
			t.Fatal("published a broken page")
		}
	}
	out := &response{header: make(http.Header)}
	if _, err := out.Write(make([]byte, maxResponse+1)); err == nil || out.failed == nil || out.body.Len() != 0 {
		t.Fatal("unbounded response")
	}
	for _, raw := range []string{strings.Repeat("x", 16385), "a", "a.!.b", "a.YQ.b", "a.e30.b"} {
		if clientHint(raw, true) != "" {
			t.Fatal("untrusted logout hint")
		}
	}
	if validScopes([]string{""}) || validAudiences("", "anything") {
		t.Fatal("empty member")
	}
	for _, cl := range []Client{{}, {ID: "test", Name: "test", Scopes: []string{"bad"}}, {ID: "test", Name: "test", Kind: "unknown", Scopes: []string{"openid"}}} {
		if (&Server{}).validClient(cl) {
			t.Fatal("malformed client")
		}
	}
}
