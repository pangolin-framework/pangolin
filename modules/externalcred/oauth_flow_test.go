package externalcred_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	e "github.com/pangolin-framework/pangolin/modules/externalcred"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestOAuthRejectsStaleFlow(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	var exchanges atomic.Int32
	// Trigger changes synchronously on the server after the preflight check,
	// before the response is returned. No sleeps or timing assumptions.
	var svc atomic.Pointer[e.Service]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		switch r.FormValue("code") {
		case "revoke-in-flight":
			if err := svc.Load().RevokeAccountTokensHook()(ctx, "t1", "alice"); err != nil {
				t.Error(err)
			}
		case "change-in-flight":
			if _, err := svc.Load().UpdateConnection(ctx, e.ConnectionInput{TenantID: "t1", ConnectionID: "git", Name: "changed", AuthType: e.AuthTypeOAuth2PKCE, ClientID: "new", TokenURL: "https://example.invalid/token", AuthorizeURL: "https://example.invalid/authorize", APIBaseURL: "https://example.invalid", Enabled: true}, 2); err != nil {
				t.Error(err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"test-fixture","expires_in":3600}`))
	}))
	defer srv.Close()
	s, err := e.NewService(e.Config{Store: e.NewMemoryStore(clk), Encryptor: newTestEncryptor(t, clk), Clock: clk, HTTPClientFactory: testHTTPFactory(srv)})
	if err != nil {
		t.Fatal(err)
	}
	in := e.ConnectionInput{TenantID: "t1", ConnectionID: "git", Name: "git", AuthType: e.AuthTypeOAuth2PKCE, ClientID: "original", TokenURL: srv.URL + "/a", APIBaseURL: srv.URL, AuthorizeURL: srv.URL + "/auth", AllowPrivateNet: true, Enabled: true}
	svc.Store(s)
	_, err = s.CreateConnection(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	start, err := s.StartOAuth2(ctx, "t1", "git", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteConnection(ctx, "t1", "git"); err != nil {
		t.Fatal(err)
	}
	con, err := s.CreateConnection(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteOAuth2(ctx, start.State, "recreated"); !errors.Is(err, e.ErrOAuthState) || exchanges.Load() != 0 {
		t.Fatalf("recreated connection: %v", err)
	}
	start, err = s.StartOAuth2(ctx, "t1", "git", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	in.TokenURL = srv.URL + "/b"
	in.ClientID = "changed"
	if _, err = s.UpdateConnection(ctx, in, con.Version); err != nil {
		t.Fatal(err)
	}
	_, err = s.CompleteOAuth2(ctx, start.State, "code")
	if !errors.Is(err, e.ErrOAuthState) || exchanges.Load() != 0 {
		t.Error("old flow accepted after endpoint and client change")
	}
	fresh, err := s.StartOAuth2(ctx, "t1", "git", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CompleteOAuth2(ctx, fresh.State, "current"); err != nil {
		t.Fatal(err)
	}
	start, err = s.StartOAuth2(ctx, "t1", "git", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeAccountTokensHook()(ctx, "t1", "alice"); err != nil {
		t.Fatal(err)
	}
	_, before := s.AcquireAccessToken(ctx, "t1", "git", alice)
	_, err = s.CompleteOAuth2(ctx, start.State, "code2")
	_, after := s.AcquireAccessToken(ctx, "t1", "git", alice)
	if !errors.Is(before, e.ErrTokenRevoked) {
		t.Fatal("hook failed to revoke token")
	}
	if !errors.Is(err, e.ErrOAuthState) || !errors.Is(after, e.ErrTokenRevoked) || exchanges.Load() != 1 {
		t.Errorf("after delete hook before callback=%v callback=%v after callback=%v", before, err, after)
	}
	for _, code := range []string{"revoke-in-flight", "change-in-flight"} {
		flow, err := s.StartOAuth2(ctx, "t1", "git", alice, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CompleteOAuth2(ctx, flow.State, code); !errors.Is(err, e.ErrOAuthState) {
			t.Fatalf("%s: %v", code, err)
		}
		if _, err := s.AcquireAccessToken(ctx, "t1", "git", alice); !errors.Is(err, e.ErrTokenRevoked) {
			t.Fatalf("%s: token reactivated: %v", code, err)
		}
	}
}
