package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type replacementMFA struct {
	required bool
	offline  bool
	calls    int
}

func (p *replacementMFA) Required(_ context.Context, subject id.MFASubject) (bool, error) {
	if p.offline {
		return false, errors.New("offline")
	}
	return p.required && subject.TenantID == "one", nil
}
func (p *replacementMFA) Verify(_ context.Context, subject id.MFASubject, proof id.MFAProof) (string, error) {
	p.calls++
	if subject.AccountID == "" || subject.TenantID != "one" || proof.Code != "provider-test" {
		return "", id.ErrInvalidCredentials
	}
	return "otp", nil
}

func TestLoginChallenge(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	clk := clock.Func(func() time.Time { return now })
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	ks, e := keyring.NewMemoryStore()
	check(e)
	kr, e := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	check(e)
	cfg := id.Config{Store: id.NewMemoryStore(), KeyRing: kr, Clock: clk, Issuer: "local", Audience: "api", PasswordParams: id.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8}}
	svc, e := id.NewService(cfg)
	check(e)
	h, e := idhttp.NewHandlerWithMFA(idhttp.Options{Service: svc}, id.NewMemoryMFAChallengeStore(clk))
	check(e)
	post := func(path string, data any, want int) map[string]any {
		t.Helper()
		b, e := json.Marshal(data)
		check(e)
		r := httptest.NewRequest("POST", path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", path, w.Code, want)
		}
		if want == http.StatusAccepted && len(w.Result().Cookies()) != 0 {
			t.Fatal("challenge issued a cookie")
		}
		var result map[string]any
		check(json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	a, e := svc.Register(ctx, id.RegisterRequest{TenantID: "one", Username: "alex", Email: "alex@example.org", Password: "Test-only-3xy!"})
	check(e)
	credentials := map[string]string{"tenant_id": "one", "identifier": "alex", "password": "Test-only-3xy!"}
	if post("/auth/login", credentials, 200)["session_token"] == nil {
		t.Fatal("password-only login")
	}
	en, e := svc.EnrollTOTP(ctx, "one", a.ID, "test")
	check(e)
	code, _, e := id.GenerateTOTPCode(en.Secret, now)
	check(e)
	codes, e := svc.ConfirmTOTP(ctx, "one", a.ID, code)
	check(e)
	current := h
	h, e = idhttp.NewHandler(idhttp.Options{Service: svc})
	check(e)
	post("/auth/login", credentials, 428)
	h = current
	post("/auth/login", map[string]string{"tenant_id": "one", "identifier": "alex", "password": "incorrect"}, 401)
	begin := func() string {
		t.Helper()
		before, e := svc.ListSessions(ctx, "one", a.ID)
		check(e)
		response := post("/auth/login", credentials, 202)
		after, e := svc.ListSessions(ctx, "one", a.ID)
		check(e)
		challenge, _ := response["challenge"].(string)
		if len(before) != len(after) || len(response) != 2 || response["mfaRequired"] != true || challenge == "" {
			t.Fatal("invalid pending state")
		}
		return challenge
	}
	challenge := begin()
	// Login challenges have no authority over self-service enrollment.
	for _, path := range []string{"/me/totp/enroll", "/me/totp/confirm"} {
		post(path, map[string]string{"challenge": challenge, "code": code}, 403)
	}
	post("/auth/login/mfa", map[string]string{"setupToken": challenge, "code": code}, 400)
	const verify = "/auth/login/mfa"
	post(verify, map[string]string{"challenge": challenge, "password": "incorrect", "code": code}, 400)
	post(verify, map[string]string{"challenge": challenge, "code": code, "recoveryCode": codes[0]}, 400)
	post(verify, map[string]string{"challenge": challenge, "code": code}, 401)
	now = now.Add(30 * time.Second)
	code, _, e = id.GenerateTOTPCode(en.Secret, now)
	check(e)
	result := post(verify, map[string]string{"challenge": challenge, "code": code}, 200)
	session, _, e := svc.VerifySession(ctx, result["session_token"].(string))
	check(e)
	if !session.MFAVerified {
		t.Fatal("missing MFA")
	}
	post(verify, map[string]string{"challenge": challenge, "recoveryCode": codes[0]}, 401)
	post(verify, map[string]string{"challenge": begin(), "recoveryCode": codes[0]}, 200)
	expired := begin()
	now = now.Add(5 * time.Minute)
	post(verify, map[string]string{"challenge": expired, "recoveryCode": codes[1]}, 401)
	stale := begin()
	_, e = svc.ResetPasswordSystem(ctx, "one", a.ID, "New-Password-321!")
	check(e)
	post(verify, map[string]string{"challenge": stale, "recoveryCode": codes[1]}, 401)

	// A replacement factor works without enrolling a local TOTP secret.
	cfg.Store = id.NewMemoryStore()
	factor := &replacementMFA{required: true}
	svc, e = id.NewServiceWithMFA(cfg, factor)
	check(e)
	a, e = svc.Register(ctx, id.RegisterRequest{TenantID: "one", Username: "alex", Email: "alex@example.org", Password: credentials["password"]})
	check(e)
	h, e = idhttp.NewHandlerWithMFA(idhttp.Options{Service: svc}, id.NewMemoryMFAChallengeStore(clk))
	check(e)
	challenge = begin()
	factor.offline = true
	post(verify, map[string]string{"challenge": challenge, "code": "provider-test"}, 500)
	factor.offline = false
	post(verify, map[string]string{"challenge": challenge, "code": "wrong"}, 401)
	result = post(verify, map[string]string{"challenge": challenge, "code": "provider-test"}, 200)
	session, _, e = svc.VerifySession(ctx, result["session_token"].(string))
	check(e)
	if !session.MFAVerified || factor.calls != 2 {
		t.Fatal("replacement provider not used")
	}
	post(verify, map[string]string{"challenge": challenge, "code": "provider-test"}, 401)
	credentials["totp_code"] = "wrong"
	post("/auth/login", credentials, 401)
	delete(credentials, "totp_code")
	factor.required = false
	post("/auth/login", credentials, 200)
}
