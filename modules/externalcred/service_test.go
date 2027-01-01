package externalcred_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func newTestEncryptor(t *testing.T, clk clock.Clock) keyring.EnvelopeEncryptor {
	t.Helper()
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(ring, true)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func testHTTPFactory(srv *httptest.Server) func(bool, string) (*http.Client, error) {
	return func(bool, string) (*http.Client, error) {
		return srv.Client(), nil
	}
}

type fakeExchanger struct {
	token string
	err   error
}

func (f fakeExchanger) Exchange(_ context.Context, _ externalcred.Connection, _ keyring.SecretBytes, _ scope.PrincipalRef) (externalcred.ExchangedToken, error) {
	if f.err != nil {
		return externalcred.ExchangedToken{}, f.err
	}
	return externalcred.ExchangedToken{AccessToken: keyring.NewSecretBytes([]byte(f.token)), TokenType: "Bearer", Scopes: "repo"}, nil
}

func TestExternalCredOAuth2PKCEAndConcurrentRefresh(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	var challenge atomic.Value
	var refreshCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "good-code" || r.Form.Get("code_verifier") == "" || challenge.Load() != base64.RawURLEncoding.EncodeToString(sum[:]) {
				http.Error(w, "bad code", http.StatusBadRequest)
				return
			}
			// Deliberately omit id_token (GitHub-style OAuth app).
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-v1",
				"refresh_token": "ref-v1",
				"token_type":    "Bearer",
				"scope":         "repo:read",
				"expires_in":    120,
			})
		case "refresh_token":
			n := refreshCalls.Add(1)
			if r.Form.Get("refresh_token") != "ref-v1" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusUnauthorized)
				return
			}
			if n == 1 {
				w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
				_, _ = w.Write([]byte("access_token=tok-v2&refresh_token=ref-v2&token_type=Bearer&scope=repo%3Aread&expires_in=3600"))
				return
			}
			http.Error(w, "replayed rotating refresh token", http.StatusConflict)
		default:
			http.Error(w, "unsupported grant", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	store := externalcred.NewMemoryStore(clk)
	enc := newTestEncryptor(t, clk)
	locker := lock.NewMemory(lock.WithClock(clk))
	svc, err := externalcred.NewService(externalcred.Config{
		Store:             store,
		Encryptor:         enc,
		Locker:            locker,
		Clock:             clk,
		HTTPClientFactory: testHTTPFactory(srv),
		RefreshLeadTime:   60 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID:        "t1",
		ConnectionID:    "gitea",
		Name:            "Gitea",
		AuthType:        externalcred.AuthTypeOAuth2PKCE,
		AuthorizeURL:    srv.URL + "/authorize",
		TokenURL:        srv.URL + "/token",
		APIBaseURL:      srv.URL + "/api",
		ClientID:        "cid",
		ClientSecret:    keyring.NewSecretBytes([]byte("csecret-top")),
		RedirectURL:     srv.URL + "/cb",
		DefaultScopes:   "repo:read",
		AllowPrivateNet: true,
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// JSON serialization MUST redact secrets.
	connJSON, _ := json.Marshal(conn)
	if strings.Contains(string(connJSON), "csecret-top") || strings.Contains(string(connJSON), conn.ClientSecretEnc) {
		t.Fatalf("connection JSON leaked secret: %s", connJSON)
	}

	start, err := svc.StartOAuth2(ctx, "t1", "gitea", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(start.AuthorizeURL, "code_challenge_method=S256") {
		t.Fatalf("missing PKCE S256 in authorize URL: %s", start.AuthorizeURL)
	}
	u, err := url.Parse(start.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(u.Query().Get("code_challenge"))
	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(u.Query().Get("state"), ".")[0])
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if _, present := state["v"]; present || u.Query().Has("code_verifier") {
		t.Error("verifier in front channel")
	}
	// Complete OAuth2 without id_token.
	tok, err := svc.CompleteOAuth2(ctx, start.State, "good-code")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteOAuth2(ctx, start.State, "good-code"); !errors.Is(err, externalcred.ErrOAuthState) {
		t.Errorf("reused state: %v", err)
	}
	// Verify JSON redaction on AccessToken & PrincipalToken + slog safety.
	tokJSON, _ := json.Marshal(tok)
	if strings.Contains(string(tokJSON), "tok-v1") || strings.Contains(string(tokJSON), tok.AccessTokenEnc) {
		t.Fatalf("PrincipalToken JSON leaked secret: %s", tokJSON)
	}
	got, err := svc.AcquireAccessToken(ctx, "t1", "gitea", alice)
	if err != nil || string(got.Token.Bytes()) != "tok-v1" {
		t.Fatalf("AcquireAccessToken = (%q, %v), want tok-v1", string(got.Token.Bytes()), err)
	}
	var logBuf strings.Builder
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	logger.Info("acquired", "tok", got.Token)
	if strings.Contains(logBuf.String(), "tok-v1") {
		t.Fatalf("slog leaked secret: %s", logBuf.String())
	}

	// Cross-tenant AAD transplant must fail decryption.
	if _, err := enc.Decrypt(ctx, keyring.PurposeExternalCred, []byte(tok.AccessTokenEnc), externalcred.TokenAAD("t2", "gitea", alice)); err == nil {
		t.Fatal("cross-tenant AAD decryption must fail closed")
	}

	// Advance into refresh lead window (120s - 60s = 60s) and fire 16 concurrent acquires.
	clk.Advance(70 * time.Second)
	const n = 16
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]string, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			at, aerr := svc.AcquireAccessToken(ctx, "t1", "gitea", alice)
			errs[idx] = aerr
			if aerr == nil {
				results[idx] = string(at.Token.Bytes())
			}
		}(i)
	}
	close(startCh)
	wg.Wait()
	if refreshCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream refresh under 16 concurrent callers, got %d", refreshCalls.Load())
	}
	for i := range n {
		if errs[i] != nil || results[i] != "tok-v2" {
			t.Fatalf("caller %d = (%q, %v), want tok-v2", i, results[i], errs[i])
		}
	}

	// Account deletion hook revokes tokens immediately.
	hook := svc.RevokeAccountTokensHook()
	if err := hook(ctx, "t1", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AcquireAccessToken(ctx, "t1", "gitea", alice); !errors.Is(err, externalcred.ErrTokenRevoked) {
		t.Fatalf("revoked token must fail with ErrTokenRevoked, got %v", err)
	}
}

func TestExternalCredMachineTokenLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	store := externalcred.NewMemoryStore(clk)
	enc := newTestEncryptor(t, clk)

	if _, err := externalcred.NewService(externalcred.Config{}); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("missing store/encryptor must fail")
	}

	svc, err := externalcred.NewService(externalcred.Config{Store: store, Encryptor: enc, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	// Reject plain http when AllowPrivateNet=false.
	if _, err := svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "bad", Name: "Bad", AuthType: externalcred.AuthTypeMachineToken,
		APIBaseURL: "http://example.com", Enabled: true,
	}); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatalf("plain http without allow_private_net must fail, got %v", err)
	}
	c, err := svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "pat", Name: "PAT", AuthType: externalcred.AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", ClientSecret: keyring.NewSecretBytes([]byte("pat-1")), Enabled: true,
	})
	if err != nil || c.Version != 1 {
		t.Fatalf("CreateConnection = (%+v, %v)", c, err)
	}
	at, err := svc.AcquireAccessToken(ctx, "t1", "pat", alice)
	if err != nil || string(at.Token.Bytes()) != "pat-1" {
		t.Fatalf("AcquireAccessToken(machine) = (%q, %v)", string(at.Token.Bytes()), err)
	}
	// Update preserving secret when ClientSecret is empty.
	c2, err := svc.UpdateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "pat", Name: "PAT2", AuthType: externalcred.AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", Enabled: true,
	}, 1)
	if err != nil || c2.Version != 2 {
		t.Fatalf("UpdateConnection = (%+v, %v)", c2, err)
	}
	if _, err := svc.GetConnection(ctx, "t1", "pat"); err != nil {
		t.Fatal(err)
	}
	if list, err := svc.ListConnections(ctx, "t1"); err != nil || len(list) != 1 {
		t.Fatalf("ListConnections = (%+v, %v)", list, err)
	}
	// StartOAuth2 rejected on machine_token.
	if _, err := svc.StartOAuth2(ctx, "t1", "pat", alice, ""); !errors.Is(err, externalcred.ErrInvalid) {
		t.Fatal("StartOAuth2 on machine_token must fail")
	}
	// Machine TokenExchanger path.
	exSvc, _ := externalcred.NewService(externalcred.Config{
		Store: store, Encryptor: enc, Clock: clk,
		TokenExchanger: fakeExchanger{token: "short-lived-install-tok"},
	})
	atEx, err := exSvc.AcquireAccessToken(ctx, "t1", "pat", alice)
	if err != nil || string(atEx.Token.Bytes()) != "short-lived-install-tok" {
		t.Fatalf("TokenExchanger = (%q, %v)", string(atEx.Token.Bytes()), err)
	}
	// Disable connection blocks acquire.
	if _, err := svc.UpdateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "pat", Name: "PAT2", AuthType: externalcred.AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", Enabled: false,
	}, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AcquireAccessToken(ctx, "t1", "pat", alice); !errors.Is(err, externalcred.ErrDisabled) {
		t.Fatalf("disabled conn = %v, want ErrDisabled", err)
	}
	// Bind & revoke & delete connection.
	if _, err := svc.BindToken(ctx, externalcred.BindTokenInput{
		TenantID: "t1", ConnectionID: "pat", Principal: alice, AccessToken: keyring.NewSecretBytes([]byte("manual")),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteConnection(ctx, "t1", "pat"); !errors.Is(err, externalcred.ErrConflict) {
		t.Fatalf("delete conn with bound token = %v, want ErrConflict", err)
	}
	if err := svc.RevokeToken(ctx, "t1", "pat", alice); err != nil {
		t.Fatal(err)
	}
	// Invalid state rejected.
	if _, err := svc.CompleteOAuth2(ctx, "bad.state", "code"); !errors.Is(err, externalcred.ErrOAuthState) {
		t.Fatalf("invalid state = %v, want ErrOAuthState", err)
	}
	// Delete fresh connection with no tokens.
	_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "unused", Name: "Unused", AuthType: externalcred.AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", Enabled: true,
	})
	if err := svc.DeleteConnection(ctx, "t1", "unused"); err != nil {
		t.Fatal(err)
	}
}
