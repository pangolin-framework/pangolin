package identity_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func newIdentityStack(t *testing.T, env *ucharness.Env, mode modid.UniquenessMode, clk *ucharness.Clock) (*modid.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.IdentityMigration(env.Engine),
	)
	store, err := identitydb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("identitydb.NewStore: %v", err)
	}
	jwtKey, err := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, clk.Now())
	if err != nil {
		t.Fatalf("GenerateKey jwt: %v", err)
	}
	krStore, err := keyring.NewMemoryStore(jwtKey)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	kr, err := keyring.NewManager(krStore)
	if err != nil {
		t.Fatalf("keyring.NewManager: %v", err)
	}
	aesRaw := make([]byte, 32)
	_, _ = rand.Read(aesRaw)
	enc, err := keyring.StaticEncryptor("enc-1", aesRaw)
	if err != nil {
		t.Fatalf("StaticEncryptor: %v", err)
	}
	pp := modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1}
	svc, err := modid.NewService(modid.Config{
		Store:          store,
		KeyRing:        kr,
		Encryptor:      enc,
		Issuer:         "https://auth.example.com",
		Audience:       "pangolin-api",
		Uniqueness:     mode,
		AccessTTL:      5 * time.Minute,
		RefreshTTL:     time.Hour,
		SessionTTL:     time.Hour,
		PasswordParams: pp,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("modid.NewService: %v", err)
	}

	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(modid.RegisterPermissions))
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	return svc, ucharness.NewActors(t, env), authz, gStore
}

func TestUC_ACC_01_RegisterUniquenessPerTenantVsGlobal(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, _, _, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)
		tbl := env.Observer.Table("pangolin_identity", "accounts")

		t.Run("happy-same-email-allowed-across-different-tenants-in-per-tenant-mode", func(t *testing.T) {
			a1, err := svc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
			})
			if err != nil {
				t.Fatalf("Register t-alpha: %v", err)
			}
			a2, err := svc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-beta", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!2",
			})
			if err != nil || a1.ID == a2.ID {
				t.Fatalf("Register t-beta: (%+v, %v)", a2, err)
			}
			if env.Observer.Count(t, tbl, "email='alice@example.com'") != 2 {
				t.Fatal("expected 2 isolated accounts across t-alpha and t-beta")
			}
		})

		t.Run("negative-duplicate-email-or-username-in-same-tenant-rejected", func(t *testing.T) {
			if _, err := svc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "alice@example.com", Username: "alice2", Password: "CorrectHorseBattery!3",
			}); !errors.Is(err, modid.ErrConflict) {
				t.Fatalf("dup email err = %v, want ErrConflict", err)
			}
			if _, err := svc.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "alice2@example.com", Username: "alice", Password: "CorrectHorseBattery!3",
			}); !errors.Is(err, modid.ErrConflict) {
				t.Fatalf("dup username err = %v, want ErrConflict", err)
			}
		})

		t.Run("boundary-global-mode-rejects-duplicate-across-tenants", func(t *testing.T) {
			envG := ucharness.OpenSQLiteMemory(t, "acc_01_global")
			svcG, _, _, _ := newIdentityStack(t, envG, modid.UniquenessGlobal, clk)
			if _, err := svcG.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-alpha", Email: "shared@example.com", Username: "shared", Password: "CorrectHorseBattery!1",
			}); err != nil {
				t.Fatalf("global Register 1: %v", err)
			}
			if _, err := svcG.Register(context.Background(), modid.RegisterRequest{
				TenantID: "t-beta", Email: "shared@example.com", Username: "other", Password: "CorrectHorseBattery!2",
			}); !errors.Is(err, modid.ErrConflict) {
				t.Fatalf("global cross-tenant dup email err = %v, want ErrConflict", err)
			}
		})
	})
}

func TestUC_ACC_02_PasswordLoginAndNonEnumeratingGenericError(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "acc_02")
	clk := ucharness.NewDefaultClock()
	svc, actors, _, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)

	acc, err := svc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	t.Run("happy-valid-password-issues-short-jwt-and-refresh-token", func(t *testing.T) {
		toks, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice@example.com", Password: "CorrectHorseBattery!1", ClientIP: "127.0.0.1",
		})
		if err != nil {
			t.Fatalf("Login: %v", err)
		}
		if toks.AccessToken == "" || toks.RefreshToken == "" || toks.SessionToken == "" || toks.Account.ID != acc.ID {
			t.Fatalf("incomplete AuthTokens: %+v", toks)
		}
		// Verify JWT with service verifier!
		verifier := svc.AccessTokenVerifier()
		res, err := verifier.Verify(context.Background(), secid.Credential{Kind: secid.BearerKind, Value: toks.AccessToken})
		if err != nil || res.Principal.ID != acc.ID || res.Tenant != "t-alpha" {
			t.Fatalf("AccessTokenVerifier = (%+v, %v)", res, err)
		}
	})

	t.Run("negative-wrong-password-and-unknown-user-return-identical-generic-error", func(t *testing.T) {
		_, errWrongPw := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice@example.com", Password: "WrongPassword!99",
		})
		_, errNoUser := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "nobody@example.com", Password: "WrongPassword!99",
		})
		if !errors.Is(errWrongPw, modid.ErrInvalidCredentials) || !errors.Is(errNoUser, modid.ErrInvalidCredentials) {
			t.Fatalf("errors wrong=%v noUser=%v, want ErrInvalidCredentials", errWrongPw, errNoUser)
		}
		if errWrongPw.Error() != errNoUser.Error() {
			t.Fatalf("login error leaks account existence: %q vs %q", errWrongPw.Error(), errNoUser.Error())
		}
	})

	t.Run("boundary-cross-tenant-login-cannot-authenticate-alpha-account", func(t *testing.T) {
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-beta", Identifier: "alice@example.com", Password: "CorrectHorseBattery!1",
		}); !errors.Is(err, modid.ErrInvalidCredentials) {
			t.Fatalf("cross-tenant login err = %v, want ErrInvalidCredentials", err)
		}
	})

	t.Run("happy-runtime-tenant-policies-via-settings-and-fail-closed-on-outage", func(t *testing.T) {
		defs, derr := modid.SettingDefinitions()
		if derr != nil {
			t.Fatal(derr)
		}
		memProv := settings.NewMemoryProvider(nil)
		scCache, cerr := cache.NewMemory("uc-id-settings", "v1", 32)
		if cerr != nil {
			t.Fatal(cerr)
		}
		setSvc, serr := settings.NewWithOptions(memProv, scCache, nil, time.Minute, settings.WithDefinitions(defs...))
		if serr != nil {
			t.Fatal(serr)
		}
		idStore, serr := identitydb.NewStore(env.AppDB, env.Dialect)
		if serr != nil {
			t.Fatal(serr)
		}
		jwtKey, kerr := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, clk.Now())
		if kerr != nil {
			t.Fatal(kerr)
		}
		krStore, kerr := keyring.NewMemoryStore(jwtKey)
		if kerr != nil {
			t.Fatal(kerr)
		}
		kr, kerr := keyring.NewManager(krStore)
		if kerr != nil {
			t.Fatal(kerr)
		}
		rtSvc, serr := modid.NewService(modid.Config{
			Store:          idStore,
			KeyRing:        kr,
			Issuer:         "https://auth.example.com",
			Audience:       "pangolin-api",
			Settings:       setSvc,
			PasswordParams: modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1},
			Clock:          clk,
		})
		if serr != nil {
			t.Fatal(serr)
		}
		adminCtx := actors.AsUser(t, "t-alpha", "admin")
		if _, err := setSvc.UpdateLayer(adminCtx, ucAllowAllAuthz{}, settings.LayerTenant, modid.SettingKeyAccessTTL, json.RawMessage(`"3m"`)); err != nil {
			t.Fatal(err)
		}
		if _, err := setSvc.UpdateLayer(adminCtx, ucAllowAllAuthz{}, settings.LayerTenant, modid.SettingKeyRequireApproval, json.RawMessage(`true`)); err != nil {
			t.Fatal(err)
		}
		pend, err := rtSvc.Register(context.Background(), modid.RegisterRequest{
			TenantID: "t-alpha", Email: "pending-uc@example.com", Username: "pending-uc", Password: "CorrectHorseBattery!1",
		})
		if err != nil || pend.State != modid.StatePending {
			t.Fatalf("expected pending registration via settings, got %+v err=%v", pend, err)
		}
		toks, err := rtSvc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice@example.com", Password: "CorrectHorseBattery!1",
		})
		if err != nil {
			t.Fatal(err)
		}
		if gotDur := toks.ExpiresAt.Sub(clk.Now()); gotDur != 3*time.Minute {
			t.Fatalf("expected 3m access TTL from settings, got %v", gotDur)
		}
		outageErr := errors.New("settings down")
		failSvc, serr := modid.NewService(modid.Config{
			Store:          idStore,
			KeyRing:        kr,
			Issuer:         "https://auth.example.com",
			Audience:       "pangolin-api",
			Settings:       ucFailingTenantSettings{err: outageErr},
			PasswordParams: modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1},
			Clock:          clk,
		})
		if serr != nil {
			t.Fatal(serr)
		}
		if _, err := failSvc.Register(context.Background(), modid.RegisterRequest{
			TenantID: "t-alpha", Email: "outage@example.com", Username: "outage", Password: "CorrectHorseBattery!1",
		}); !errors.Is(err, outageErr) {
			t.Fatalf("Register must fail closed on settings outage, got %v", err)
		}
	})
}

type ucAllowAllAuthz struct{}

func (ucAllowAllAuthz) Authorize(context.Context, string) error { return nil }

type ucFailingTenantSettings struct{ err error }

func (u ucFailingTenantSettings) ResolveTenant(context.Context, string, string) (settings.Result, error) {
	return settings.Result{}, u.err
}

func TestUC_ACC_03_RefreshRotationAndReplayRevokesEntireFamily(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, _, _, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)
		_, _ = svc.Register(context.Background(), modid.RegisterRequest{
			TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
		})
		tok1, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1",
		})
		if err != nil {
			t.Fatalf("Login: %v", err)
		}

		var tok2 modid.AuthTokens
		t.Run("happy-refresh-rotates-opaque-token", func(t *testing.T) {
			tok2, err = svc.Refresh(context.Background(), tok1.RefreshToken, "127.0.0.1")
			if err != nil {
				t.Fatalf("Refresh: %v", err)
			}
			if tok2.RefreshToken == "" || tok2.RefreshToken == tok1.RefreshToken {
				t.Fatalf("expected new rotated refresh token")
			}
		})

		t.Run("negative-replay-old-refresh-revokes-entire-family-including-latest", func(t *testing.T) {
			// Replaying consumed tok1 triggers ErrRefreshReplay and revokes tok2's family!
			if _, err := svc.Refresh(context.Background(), tok1.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrRefreshReplay) {
				t.Fatalf("replay err = %v, want ErrRefreshReplay", err)
			}
			if _, err := svc.Refresh(context.Background(), tok2.RefreshToken, "127.0.0.1"); err == nil {
				t.Fatal("expected tok2 in compromised family to be revoked")
			}
		})

		t.Run("boundary-expired-or-unknown-refresh-rejected", func(t *testing.T) {
			if _, err := svc.Refresh(context.Background(), "non-existent-refresh-token", "127.0.0.1"); err == nil {
				t.Fatal("expected unknown refresh token to fail")
			}
			fresh, _ := svc.Login(context.Background(), modid.LoginRequest{
				TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1",
			})
			clk.Advance(2 * time.Hour)
			if _, err := svc.Refresh(context.Background(), fresh.RefreshToken, "127.0.0.1"); err == nil {
				t.Fatal("expected expired refresh token to fail")
			}
		})
	})
}

func TestUC_ACC_04_TOTPBindingStepReuseRejectedAndSingleUseRecoveryCode(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "acc_04")
	clk := ucharness.NewDefaultClock()
	svc, _, _, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)

	acc, _ := svc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	enr, err := svc.EnrollTOTP(context.Background(), "t-alpha", acc.ID, "panGOlin")
	if err != nil || enr.Secret == "" {
		t.Fatalf("EnrollTOTP: (%+v, %v)", enr, err)
	}
	code1, _, err := modid.GenerateTOTPCode(enr.Secret, clk.Now())
	if err != nil {
		t.Fatalf("GenerateTOTPCode: %v", err)
	}
	recCodes, err := svc.ConfirmTOTP(context.Background(), "t-alpha", acc.ID, code1)
	if err != nil || len(recCodes) == 0 {
		t.Fatalf("ConfirmTOTP: (%v, %v)", recCodes, err)
	}

	t.Run("happy-totp-next-step-authenticates", func(t *testing.T) {
		clk.Advance(30 * time.Second)
		code2, _, _ := modid.GenerateTOTPCode(enr.Secret, clk.Now())
		toks, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1", TOTPCode: code2,
		})
		if err != nil || toks.AccessToken == "" {
			t.Fatalf("TOTP Login err = %v", err)
		}
	})

	t.Run("negative-reusing-same-totp-step-rejected", func(t *testing.T) {
		sameCode, _, _ := modid.GenerateTOTPCode(enr.Secret, clk.Now())
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1", TOTPCode: sameCode,
		}); !errors.Is(err, modid.ErrInvalidTOTP) {
			t.Fatalf("reused step err = %v, want ErrInvalidTOTP", err)
		}
	})

	t.Run("boundary-recovery-code-works-once-then-rejected", func(t *testing.T) {
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1", RecoveryCode: recCodes[0],
		}); err != nil {
			t.Fatalf("first recovery code login: %v", err)
		}
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1", RecoveryCode: recCodes[0],
		}); !errors.Is(err, modid.ErrInvalidTOTP) {
			t.Fatalf("reused recovery code err = %v, want ErrInvalidTOTP", err)
		}
	})
}

func TestUC_ACC_05_LogoutRevokesSession(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "acc_05")
	clk := ucharness.NewDefaultClock()
	svc, _, _, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)

	acc, _ := svc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	toks, err := svc.Login(context.Background(), modid.LoginRequest{
		TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1",
	})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	t.Run("happy-active-session-verifies-before-logout", func(t *testing.T) {
		sess, _, err := svc.VerifySession(context.Background(), toks.SessionToken)
		if err != nil || sess.ID != toks.SessionID {
			t.Fatalf("VerifySession = (%+v, %v)", sess, err)
		}
	})

	t.Run("negative-revoked-session-rejected-after-logout", func(t *testing.T) {
		if err := svc.RevokeSession(context.Background(), "t-alpha", acc.ID, toks.SessionID); err != nil {
			t.Fatalf("RevokeSession: %v", err)
		}
		if _, _, err := svc.VerifySession(context.Background(), toks.SessionToken); err == nil {
			t.Fatal("expected VerifySession after RevokeSession to fail")
		}
		ver := svc.SessionVerifier()
		if _, err := ver.Verify(context.Background(), secid.Credential{Kind: ver.Kind(), Value: toks.SessionToken}); err == nil {
			t.Fatal("expected SessionVerifier to reject revoked session")
		}
	})

	t.Run("boundary-unknown-session-revoke-fails", func(t *testing.T) {
		if err := svc.RevokeSession(context.Background(), "t-alpha", acc.ID, "no-such-session"); err == nil {
			t.Fatal("expected unknown session revoke to fail")
		}
	})
}

func TestUC_ACC_06_SuspendedAccountRejectedAndRecordsSecurityEvent(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "acc_06")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)

	acc, _ := svc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	adminCtx := actors.AsUser(t, "t-alpha", "admin")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "admin", Kind: "user"}),
		Permission: modid.PermissionAccountsManage, Decision: policy.Allow,
	})

	t.Run("negative-suspended-account-login-rejected-and-records-security-event", func(t *testing.T) {
		if _, err := svc.SuspendAccount(adminCtx, authz, acc.ID, "abuse"); err != nil {
			t.Fatalf("SuspendAccount: %v", err)
		}
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1",
		}); !errors.Is(err, modid.ErrAccountSuspended) {
			t.Fatalf("Login suspended err = %v, want ErrAccountSuspended", err)
		}
		evs, err := svc.ListSecurityEvents(context.Background(), "t-alpha", acc.ID, 20)
		if err != nil || len(evs) == 0 {
			t.Fatalf("expected security events recorded, got (%+v, %v)", evs, err)
		}
	})

	t.Run("happy-reactivated-account-can-login-again", func(t *testing.T) {
		if _, err := svc.ActivateAccount(adminCtx, authz, acc.ID); err != nil {
			t.Fatalf("ActivateAccount: %v", err)
		}
		if _, err := svc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice", Password: "CorrectHorseBattery!1",
		}); err != nil {
			t.Fatalf("Login after ActivateAccount: %v", err)
		}
	})

	t.Run("boundary-suspend-without-permission-denied", func(t *testing.T) {
		noPermCtx := actors.AsUser(t, "t-alpha", "guest")
		if _, err := svc.SuspendAccount(noPermCtx, authz, acc.ID, "nope"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("unauthorized SuspendAccount err = %v, want ErrDenied", err)
		}
	})
}

func TestUC_ACC_07_HTTPHandlerEndToEndRegisterLoginRefreshLogoutTOTP(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "acc_07")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, _ := newIdentityStack(t, env, modid.UniquenessPerTenant, clk)
	accTbl := env.Observer.Table("pangolin_identity", "accounts")

	h, err := idhttp.NewHandler(idhttp.Options{
		Service:    svc,
		Authorizer: authz,
		TOTPIssuer: "panGOlin-UC",
		ResolveContext: func(r *http.Request) (context.Context, error) {
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if tok == "" {
				return nil, modid.ErrInvalidCredentials
			}
			res, err := svc.AccessTokenVerifier().Verify(r.Context(), secid.Credential{Kind: secid.BearerKind, Value: tok})
			if err != nil {
				return nil, err
			}
			actors.GrantTenant(t, res.Tenant, res.Principal, 1)
			pipe, _ := secid.NewPipeline(svc.AccessTokenVerifier())
			authCtx, err := pipe.AuthenticateCredential(r.Context(), secid.Credential{Kind: secid.BearerKind, Value: tok})
			if err != nil {
				return nil, err
			}
			tenCtx, err := actors.Resolver.Resolve(authCtx, res.Tenant, "")
			if err != nil {
				return nil, err
			}
			return actors.Registry.Bind(tenCtx, scope.ScopeRef{TenantID: res.Tenant, Kind: "tenant", ID: res.Tenant})
		},
	})
	if err != nil {
		t.Fatalf("idhttp.NewHandler: %v", err)
	}

	doJSON := func(method, path string, body any, bearer string) *httptest.ResponseRecorder {
		var rBody ioReaderOrNil = nil
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
			rBody = &buf
		}
		var req *http.Request
		if rBody != nil {
			req = httptest.NewRequest(method, path, rBody)
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	var tokens modid.AuthTokens
	t.Run("happy-register-login-totp-refresh-logout-end-to-end", func(t *testing.T) {
		recReg := doJSON(http.MethodPost, "/auth/register", map[string]string{
			"tenant_id": "t-alpha", "email": "http@example.com", "username": "httpuser", "password": "CorrectHorseBattery!1",
		}, "")
		if recReg.Code != http.StatusCreated {
			t.Fatalf("register=%d (%s)", recReg.Code, recReg.Body.String())
		}
		if cc := recReg.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Fatalf("expected Cache-Control: no-store, got %q", cc)
		}

		recLog := doJSON(http.MethodPost, "/auth/login", map[string]string{
			"tenant_id": "t-alpha", "identifier": "http@example.com", "password": "CorrectHorseBattery!1",
		}, "")
		if recLog.Code != http.StatusOK {
			t.Fatalf("login=%d (%s)", recLog.Code, recLog.Body.String())
		}
		_ = json.Unmarshal(recLog.Body.Bytes(), &tokens)

		// Enroll + confirm TOTP over HTTP!
		recEnr := doJSON(http.MethodPost, "/me/totp/enroll", nil, tokens.AccessToken)
		if recEnr.Code != http.StatusOK {
			t.Fatalf("enroll=%d (%s)", recEnr.Code, recEnr.Body.String())
		}
		var enr modid.TOTPEnrollment
		_ = json.Unmarshal(recEnr.Body.Bytes(), &enr)
		code, _, _ := modid.GenerateTOTPCode(enr.Secret, clk.Now())
		recConf := doJSON(http.MethodPost, "/me/totp/confirm", map[string]string{"code": code}, tokens.AccessToken)
		if recConf.Code != http.StatusOK {
			t.Fatalf("confirm=%d (%s)", recConf.Code, recConf.Body.String())
		}

		// Refresh over HTTP!
		recRef := doJSON(http.MethodPost, "/auth/refresh", map[string]string{"refresh_token": tokens.RefreshToken}, "")
		if recRef.Code != http.StatusOK {
			t.Fatalf("refresh=%d (%s)", recRef.Code, recRef.Body.String())
		}
		var refToks modid.AuthTokens
		_ = json.Unmarshal(recRef.Body.Bytes(), &refToks)

		// Logout over HTTP!
		recOut := doJSON(http.MethodPost, "/auth/logout", map[string]string{"session_id": refToks.SessionID}, refToks.AccessToken)
		if recOut.Code != http.StatusOK {
			t.Fatalf("logout=%d (%s)", recOut.Code, recOut.Body.String())
		}
		if env.Observer.Count(t, accTbl, "username='httpuser' AND totp_enabled=1") != 1 {
			t.Fatal("expected totp_enabled=1 persisted in DB")
		}
	})

	t.Run("negative-unauthenticated-me-and-bad-login-rejected", func(t *testing.T) {
		recMe := doJSON(http.MethodGet, "/me", nil, "")
		if recMe.Code != http.StatusUnauthorized {
			t.Fatalf("unauth /me=%d, want 401", recMe.Code)
		}
		recBad := doJSON(http.MethodPost, "/auth/login", map[string]string{
			"tenant_id": "t-alpha", "identifier": "http@example.com", "password": "WrongPassword!",
		}, "")
		if recBad.Code != http.StatusUnauthorized {
			t.Fatalf("bad login=%d, want 401", recBad.Code)
		}
	})

	t.Run("boundary-unknown-json-field-on-register-rejected", func(t *testing.T) {
		rec := doJSON(http.MethodPost, "/auth/register", map[string]any{
			"tenant_id": "t-alpha", "email": "x@y.com", "password": "CorrectHorseBattery!1", "admin": true,
		}, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown field=%d, want 400", rec.Code)
		}
	})
}

type ioReaderOrNil = *bytes.Buffer

var _ = authn.ErrUnauthenticated
