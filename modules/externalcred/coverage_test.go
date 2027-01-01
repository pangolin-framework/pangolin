package externalcred

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type nopUOWRes struct{}
type nopUOWTx struct{}

func (nopUOWTx) Commit(context.Context) error   { return nil }
func (nopUOWTx) Rollback(context.Context) error { return nil }
func (nopUOWRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, nopUOWTx{}, nil
}

func TestDefaultHTTPClientAndTokenParsingErrors(t *testing.T) {
	if _, err := defaultHTTPClient(false, ""); err != nil {
		t.Fatalf("defaultHTTPClient: %v", err)
	}
	if _, err := defaultHTTPClient(false, "not-a-pem"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid ca_pem = %v, want ErrInvalid", err)
	}
	now := clock.NewSentinelFake().Now().UTC()
	for _, tc := range []struct {
		name string
		ct   string
		body string
	}{
		{"json error field", "application/json", `{"error":"invalid_grant"}`},
		{"json malformed", "application/json", `{bad`},
		{"json empty access_token", "application/json", `{"token_type":"Bearer"}`},
		{"form error field", "application/x-www-form-urlencoded", "error=access_denied"},
		{"form malformed", "application/x-www-form-urlencoded", "%ZZ"},
		{"form empty access_token", "application/x-www-form-urlencoded", "token_type=Bearer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseTokenResponse(tc.ct, []byte(tc.body), now); !errors.Is(err, ErrRefreshFail) {
				t.Fatalf("parseTokenResponse(%s) = %v, want ErrRefreshFail", tc.name, err)
			}
		})
	}
	// VerifyOAuthState malformed & expired cases.
	var key [32]byte
	key[0] = 9
	clk := clock.NewSentinelFake()
	if _, err := VerifyOAuthState(key, clk, "not-two-parts"); !errors.Is(err, ErrOAuthState) {
		t.Fatal("bad parts")
	}
	if _, err := VerifyOAuthState(key, clk, "!!!.!!!"); !errors.Is(err, ErrOAuthState) {
		t.Fatal("bad base64")
	}
	expState, err := signOAuthState(key, OAuthStatePayload{
		TenantID: "t1", ConnectionID: "c1", Principal: scope.PrincipalRef{Kind: "user", ID: "u1"},
		Verifier: "v1", Nonce: "n1", ExpiresUnix: clk.Now().UTC().Add(-time.Second).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOAuthState(key, clk, expState); !errors.Is(err, ErrOAuthState) {
		t.Fatal("expired state must fail")
	}
	badSig, _ := signOAuthState([32]byte{1}, OAuthStatePayload{
		TenantID: "t1", ConnectionID: "c1", Principal: scope.PrincipalRef{Kind: "user", ID: "u1"},
		Verifier: "v1", Nonce: "n1", ExpiresUnix: clk.Now().UTC().Add(time.Minute).Unix(),
	})
	if _, err := VerifyOAuthState(key, clk, badSig); !errors.Is(err, ErrOAuthState) {
		t.Fatal("wrong key sig must fail")
	}
}

func TestMemoryStoreValidationAndErrorBranches(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	m := NewMemoryStore(clock.NewSentinelFake())
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	if _, err := m.CreateConnection(nil, Connection{}); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil ctx create")
	}
	if _, err := m.CreateConnection(canceled, Connection{}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled create")
	}
	if _, err := m.UpdateConnection(nil, Connection{}, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil ctx update")
	}
	if _, err := m.UpdateConnection(canceled, Connection{}, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled update")
	}
	validConn := Connection{
		TenantID: "t1", ConnectionID: "c1", Name: "C1", AuthType: AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", Enabled: true,
	}
	if _, err := m.UpdateConnection(ctx, validConn, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal("update missing")
	}
	created, err := m.CreateConnection(ctx, validConn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateConnection(ctx, validConn); !errors.Is(err, ErrConflict) {
		t.Fatal("dup create")
	}
	if _, err := m.UpdateConnection(ctx, created, 99); !errors.Is(err, ErrConflict) {
		t.Fatal("stale update")
	}
	if _, err := m.GetConnection(nil, "t1", "c1"); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil get")
	}
	if _, err := m.GetConnection(canceled, "t1", "c1"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled get")
	}
	if _, err := m.GetConnection(ctx, "t1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing get")
	}
	if _, err := m.ListConnections(nil, "t1"); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil list")
	}
	if _, err := m.ListConnections(canceled, "t1"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled list")
	}
	if err := m.DeleteConnection(nil, "t1", "c1"); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil delete")
	}
	if err := m.DeleteConnection(canceled, "t1", "c1"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled delete")
	}
	if err := m.DeleteConnection(ctx, "t1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing delete")
	}
	if _, err := m.GetPrincipalToken(nil, "t1", "c1", alice); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil get tok")
	}
	if _, err := m.GetPrincipalToken(canceled, "t1", "c1", alice); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled get tok")
	}
	if _, err := m.GetPrincipalToken(ctx, "t1", "c1", alice); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing get tok")
	}
	if _, err := m.UpsertPrincipalToken(nil, PrincipalToken{}); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil upsert")
	}
	if _, err := m.UpsertPrincipalToken(canceled, PrincipalToken{}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled upsert")
	}
	tok := PrincipalToken{TenantID: "t1", ConnectionID: "missing", Principal: alice, AccessTokenEnc: "enc"}
	if _, err := m.UpsertPrincipalToken(ctx, tok); !errors.Is(err, ErrNotFound) {
		t.Fatal("upsert missing conn")
	}
	tok.ConnectionID = "c1"
	stored, err := m.UpsertPrincipalToken(ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	// Upsert again increments version.
	if s2, err := m.UpsertPrincipalToken(ctx, tok); err != nil || s2.Version != 2 {
		t.Fatalf("re-upsert = (%+v, %v)", s2, err)
	}
	if _, err := m.UpdatePrincipalTokenCAS(nil, stored, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil cas")
	}
	if _, err := m.UpdatePrincipalTokenCAS(canceled, stored, 2); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled cas")
	}
	if _, err := m.UpdatePrincipalTokenCAS(ctx, stored, 1); !errors.Is(err, ErrConflict) {
		t.Fatal("stale cas")
	}
	missingTok := tok
	missingTok.ConnectionID = "nope"
	if _, err := m.UpdatePrincipalTokenCAS(ctx, missingTok, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal("cas missing")
	}
	if err := m.RevokePrincipalToken(nil, "t1", "c1", alice); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil revoke")
	}
	if err := m.RevokePrincipalToken(canceled, "t1", "c1", alice); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled revoke")
	}
	if err := m.RevokePrincipalToken(ctx, "t1", "c1", scope.PrincipalRef{Kind: "user", ID: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing revoke")
	}
	if err := m.RevokeAllPrincipalTokens(nil, "t1", alice); !errors.Is(err, ErrInvalid) {
		t.Fatal("nil revoke all")
	}
	if err := m.RevokeAllPrincipalTokens(canceled, "t1", alice); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled revoke all")
	}
	// ValidateConnection & ValidatePrincipalToken error branches.
	for _, c := range []Connection{
		{TenantID: "", ConnectionID: "c", Name: "N", AuthType: AuthTypeMachineToken, APIBaseURL: "https://a.test"},
		{TenantID: "t1", ConnectionID: "c", Name: "N", AuthType: "bad", APIBaseURL: "https://a.test"},
		{TenantID: "t1", ConnectionID: "c", Name: "N", AuthType: AuthTypeOAuth2PKCE, APIBaseURL: "https://a.test"},
		{TenantID: "t1", ConnectionID: "c", Name: "N", AuthType: AuthTypeOAuth2PKCE, ClientID: "id", APIBaseURL: "https://a.test", AuthorizeURL: "ftp://bad"},
		{TenantID: "t1", ConnectionID: "c", Name: "N", AuthType: AuthTypeOAuth2PKCE, ClientID: "id", APIBaseURL: "https://a.test", AuthorizeURL: "https://a.test", TokenURL: "ftp://bad"},
	} {
		if err := ValidateConnection(c); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected invalid connection for %+v", c)
		}
	}
	if err := ValidatePrincipalToken(PrincipalToken{TenantID: "t1", ConnectionID: "c1", Principal: alice, State: "weird", AccessTokenEnc: "enc"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid token state")
	}
	if err := ValidatePrincipalToken(PrincipalToken{TenantID: "t1", ConnectionID: "c1", Principal: alice}); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing AccessTokenEnc")
	}
}

func TestRefreshSingleflightLeaderCancelAndWriteTxGuard(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-fresh","refresh_token":"ref-fresh","token_type":"Bearer","expires_in":3600}`))
	}))
	defer srv.Close()

	memRing, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	store := NewMemoryStore(clk)
	svc, err := NewService(Config{
		Store: store, Encryptor: enc, Clock: clk,
		HTTPClientFactory: func(bool, string) (*http.Client, error) { return srv.Client(), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.CreateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "git", Name: "Git", AuthType: AuthTypeOAuth2PKCE,
		AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
		ClientID: "cid", ClientSecret: keyring.NewSecretBytes([]byte("cs")), AllowPrivateNet: true, Enabled: true,
	})
	exp := clk.Now().UTC().Add(10 * time.Second)
	_, _ = svc.BindToken(ctx, BindTokenInput{
		TenantID: "t1", ConnectionID: "git", Principal: alice,
		AccessToken: keyring.NewSecretBytes([]byte("old")), RefreshToken: keyring.NewSecretBytes([]byte("ref-old")),
		ExpiresAt: &exp,
	})

	var joined atomic.Int64
	allJoined := make(chan struct{})
	svc.onShare = func() {
		if joined.Add(1) == 2 {
			close(allJoined)
		}
	}
	leaderCtx, cancelLeader := context.WithCancel(ctx)
	var wg sync.WaitGroup
	leaderErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := svc.AcquireAccessToken(leaderCtx, "t1", "git", alice)
		leaderErr <- err
	}()
	<-entered
	waiterResults := make([]string, 2)
	waiterErrs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			at, err := svc.AcquireAccessToken(ctx, "t1", "git", alice)
			waiterErrs[idx] = err
			if err == nil {
				waiterResults[idx] = string(at.Token.Bytes())
			}
		}(i)
	}
	<-allJoined
	cancelLeader()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader error = %v, want Canceled", err)
	}
	close(release)
	wg.Wait()
	for i := range 2 {
		if waiterErrs[i] != nil || waiterResults[i] != "tok-fresh" {
			t.Fatalf("waiter %d = (%q, %v)", i, waiterResults[i], waiterErrs[i])
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 refresh call, got %d", calls.Load())
	}

	// Refuse OAuth2 exchange/refresh inside active ReadWrite UOW.
	mgr, _ := uow.NewManager(nopUOWRes{}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2,
	})
	tctx, _ := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	start, _ := svc.StartOAuth2(ctx, "t1", "git", alice, "")
	err = mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, e := svc.CompleteOAuth2(txCtx, start.State, "code")
		return e
	})
	if !errors.Is(err, ErrRefreshFail) {
		t.Fatalf("CompleteOAuth2 inside write tx = %v, want ErrRefreshFail", err)
	}
	// UpdateConnection with new ClientSecret + invalid expectedVersion.
	if _, err := svc.UpdateConnection(ctx, ConnectionInput{TenantID: "t1", ConnectionID: "git", Name: "G"}, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal("expected ErrInvalid for expectedVersion=0")
	}
	if _, err := svc.UpdateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "git", Name: "Git2", AuthType: AuthTypeOAuth2PKCE,
		AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
		ClientID: "cid", ClientSecret: keyring.NewSecretBytes([]byte("cs2")), AllowPrivateNet: true, Enabled: true,
	}, 1); err != nil {
		t.Fatal(err)
	}
	// Audit recorder branch inside UOW + extra error branches on Service.
	aud := &audit.Recorder{Dialect: dbport.SQLiteDialect, Clock: clk}
	svcAud, _ := NewService(Config{Store: store, Encryptor: enc, Clock: clk, Audit: aud})
	_ = mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		svcAud.emitAudit(txCtx, "externalcred.test", "git", "ok")
		return nil
	})
	if _, err := svc.StartOAuth2(ctx, "t1", "git", scope.PrincipalRef{Kind: "bad", ID: "x"}, ""); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid principal StartOAuth2")
	}
	if _, err := svc.StartOAuth2(ctx, "t1", "missing", alice, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing conn StartOAuth2")
	}
	_, _ = svc.UpdateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "git", Name: "Git2", AuthType: AuthTypeOAuth2PKCE,
		AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
		ClientID: "cid", AllowPrivateNet: true, Enabled: false,
	}, 2)
	if _, err := svc.StartOAuth2(ctx, "t1", "git", alice, ""); !errors.Is(err, ErrDisabled) {
		t.Fatal("disabled StartOAuth2")
	}
	if _, err := svc.CompleteOAuth2(ctx, start.State, "code"); !errors.Is(err, ErrDisabled) {
		t.Fatal("disabled CompleteOAuth2")
	}
	if _, err := svc.CompleteOAuth2(ctx, start.State, ""); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty code CompleteOAuth2")
	}
	if _, err := svc.BindToken(ctx, BindTokenInput{TenantID: "t1", ConnectionID: "git", Principal: alice}); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty token BindToken")
	}
	if _, err := svc.AcquireAccessToken(ctx, "", "git", alice); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty tenant AcquireAccessToken")
	}
	if err := svc.RevokeToken(ctx, "t1", "git", scope.PrincipalRef{Kind: "user", ID: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("revoke missing token")
	}
	if err := svc.RevokePrincipalTokens(ctx, "", alice); !errors.Is(err, ErrInvalid) {
		t.Fatal("revoke all invalid tenant")
	}
	if err := svc.DeleteConnection(ctx, "t1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("delete missing conn")
	}
	if _, err := svc.CreateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "bad", Name: "Bad", AuthType: AuthTypeMachineToken,
		APIBaseURL: "http://example.com", Enabled: true,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatal("invalid CreateConnection")
	}
	// postTokenForm upstream 500 error branch.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	if _, err := postTokenForm(ctx, errSrv.Client(), errSrv.URL, map[string][]string{"grant_type": {"refresh_token"}}, clk.Now().UTC()); !errors.Is(err, ErrRefreshFail) {
		t.Fatalf("postTokenForm 500 = %v, want ErrRefreshFail", err)
	}
	// refreshWithDistributedLock missing refresh token branch.
	_, _ = svc.UpdateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "git", Name: "Git2", AuthType: AuthTypeOAuth2PKCE,
		AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
		ClientID: "cid", AllowPrivateNet: true, Enabled: true,
	}, 3)
	expPast := clk.Now().UTC().Add(-time.Second)
	_, _ = svc.BindToken(ctx, BindTokenInput{
		TenantID: "t1", ConnectionID: "git", Principal: alice,
		AccessToken: keyring.NewSecretBytes([]byte("old")), ExpiresAt: &expPast,
	})
	if _, err := svc.AcquireAccessToken(ctx, "t1", "git", alice); !errors.Is(err, ErrRefreshFail) {
		t.Fatalf("missing refresh token = %v, want ErrRefreshFail", err)
	}
	if defaultTokenType("") != "Bearer" || defaultTokenType("Basic") != "Basic" {
		t.Fatal("defaultTokenType mismatch")
	}
	// Trigger upstream 502 error on refresh and revoked/canceled branches.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer failSrv.Close()
	svcFail, _ := NewService(Config{
		Store: store, Encryptor: enc, Clock: clk,
		HTTPClientFactory: func(bool, string) (*http.Client, error) { return failSrv.Client(), nil },
	})
	_, _ = svcFail.CreateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "git-fail", Name: "GitFail", AuthType: AuthTypeOAuth2PKCE,
		AuthorizeURL: failSrv.URL + "/a", TokenURL: failSrv.URL + "/t", APIBaseURL: failSrv.URL + "/api",
		ClientID: "cid", AllowPrivateNet: true, Enabled: true,
	})
	_, _ = svcFail.BindToken(ctx, BindTokenInput{
		TenantID: "t1", ConnectionID: "git-fail", Principal: alice,
		AccessToken: keyring.NewSecretBytes([]byte("old")), RefreshToken: keyring.NewSecretBytes([]byte("ref")),
		ExpiresAt: &expPast,
	})
	if _, err := svcFail.AcquireAccessToken(ctx, "t1", "git-fail", alice); !errors.Is(err, ErrRefreshFail) {
		t.Fatalf("refresh HTTP 502 = %v, want ErrRefreshFail", err)
	}
	// Revoke token inside AcquireAccessToken.
	_ = svc.RevokeToken(ctx, "t1", "git", alice)
	if _, err := svc.AcquireAccessToken(ctx, "t1", "git", alice); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("revoked acquire = %v, want ErrTokenRevoked", err)
	}
	// CompleteOAuth2 with canceled context fails cleanly.
	cancCtx, canc := context.WithCancel(ctx)
	canc()
	if _, err := svc.CompleteOAuth2(cancCtx, start.State, "code"); err == nil {
		t.Fatal("expected canceled CompleteOAuth2 error")
	}
	// AcquireAccessToken canceled during refreshSingleflight.
	if _, err := svc.refreshSingleflight(cancCtx, Connection{TenantID: "t1", ConnectionID: "git"}, alice); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled refreshSingleflight = %v, want Canceled", err)
	}
	// Machine token missing secret returns ErrNotFound, TokenExchanger error wraps ErrRefreshFail, and StartOAuth2 custom scopes.
	_, _ = svc.CreateConnection(ctx, ConnectionInput{
		TenantID: "t1", ConnectionID: "pat-empty", Name: "Empty", AuthType: AuthTypeMachineToken,
		APIBaseURL: "https://git.example.com", Enabled: true,
	})
	if _, err := svc.AcquireAccessToken(ctx, "t1", "pat-empty", alice); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty machine secret = %v, want ErrNotFound", err)
	}
	svcExErr, _ := NewService(Config{
		Store: store, Encryptor: enc, Clock: clk,
		TokenExchanger: fakeExchanger{err: errors.New("exchange fail")},
	})
	if _, err := svcExErr.AcquireAccessToken(ctx, "t1", "pat-empty", alice); !errors.Is(err, ErrRefreshFail) {
		t.Fatalf("exchanger error = %v, want ErrRefreshFail", err)
	}
	if _, err := svc.StartOAuth2(ctx, "t1", "git", alice, "repo:write"); err != nil {
		t.Fatalf("StartOAuth2 custom scope: %v", err)
	}
	if _, err := svc.AcquireAccessToken(ctx, "t1", "git", scope.PrincipalRef{Kind: "user", ID: "ghost"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing principal token = %v, want ErrNotFound", err)
	}
	if _, err := svc.AcquireAccessToken(ctx, "t1", "missing-conn", alice); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing conn = %v, want ErrNotFound", err)
	}
	// RevokePrincipalTokens succeeds cleanly.
	if err := svc.RevokePrincipalTokens(ctx, "t1", alice); err != nil {
		t.Fatalf("RevokePrincipalTokens: %v", err)
	}
}

type fakeExchanger struct {
	err error
}

func (f fakeExchanger) Exchange(context.Context, Connection, keyring.SecretBytes, scope.PrincipalRef) (ExchangedToken, error) {
	return ExchangedToken{}, f.err
}

func TestOAuthStateAtomicConsumptionExpiryAndCapacity(t *testing.T) {
	clk := clock.NewSentinelFake()
	ctx := context.Background()
	m := &memoryOAuthStates{clk: clk, pending: make(map[string]pendingAuthorization)}
	exp := clk.Now().Add(time.Minute)
	if err := m.Put(ctx, "nonce", "secret", exp); err != nil {
		t.Fatal(err)
	}
	if err := m.Put(ctx, "nonce", "wrong", exp); !errors.Is(err, ErrOAuthState) {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Go(func() {
			<-start
			verifier, err := m.Take(ctx, "nonce")
			if err == nil && verifier == "secret" {
				wins.Add(1)
			} else if !errors.Is(err, ErrOAuthState) || verifier != "" {
				t.Error("unexpected Take result")
			}
		})
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("consumed %d times", wins.Load())
	}
	for i := range maxPendingAuthorizations {
		m.pending[string(rune(i))] = pendingAuthorization{"secret", exp}
	}
	if err := m.Put(ctx, "overflow", "secret", exp); !errors.Is(err, ErrOAuthState) {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	if _, err := m.Take(ctx, "x"); !errors.Is(err, ErrOAuthState) {
		t.Fatal(err)
	}
	if err := m.Put(ctx, "new", "secret", exp.Add(time.Minute)); err != nil || len(m.pending) != 1 {
		t.Fatal("expired records not released", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.Put(canceled, "nonce", "secret", exp); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := m.Take(canceled, "new"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBoundMemoryStoreRejectsForeignTenant(t *testing.T) {
	ctx, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}).Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore(nil)
	if _, err := store.ListConnections(ctx, "t2"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := store.DeleteConnection(ctx, "t2", "git"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := store.ListConnections(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
}
