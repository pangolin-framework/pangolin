package settings_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	settingshttp "github.com/pangolin-framework/pangolin/platform/settings/http"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

type denyAllAuthz struct{}

func (denyAllAuthz) Authorize(context.Context, string) error { return scope.ErrDenied }

func TestUC_SET_01_LayeredPrecedenceResolveAndInspect(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SettingsMigration(env.Engine),
		)
		store, err := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
		if err != nil {
			t.Fatalf("settingsdb.NewStore: %v", err)
		}
		cfgReader, _ := config.NewLoader(nil).Load([]config.Source{{
			Name:   "file",
			Values: map[string]string{"Settings:ui.theme": "config-theme"},
		}})
		cfgProv, err := settings.WithConfiguration(store, cfgReader, nil)
		if err != nil {
			t.Fatalf("WithConfiguration: %v", err)
		}
		memCache, _ := cache.NewMemory("app", "v1", 64)
		svc, err := settings.NewWithOptions(cfgProv, memCache, nil, time.Minute, settings.WithDefinitions(
			settings.Definition{Key: "ui.theme", Default: json.RawMessage(`"default-theme"`), Inherit: true},
		))
		if err != nil {
			t.Fatalf("settings.NewWithOptions: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-precedence-default-config-global-tenant-user-and-inspect", func(t *testing.T) {
			// Config overrides Default.
			rCfg, _ := svc.Resolve(ctx, "ui.theme")
			if string(rCfg.Value) != `"config-theme"` {
				t.Fatalf("config layer = %s, want config-theme", string(rCfg.Value))
			}
			// Global overrides Config.
			if _, err := svc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerGlobal, "ui.theme", json.RawMessage(`"global-theme"`)); err != nil {
				t.Fatalf("UpdateLayer Global: %v", err)
			}
			rGlob, _ := svc.Resolve(ctx, "ui.theme")
			if string(rGlob.Value) != `"global-theme"` {
				t.Fatalf("global layer = %s, want global-theme", string(rGlob.Value))
			}
			// Tenant overrides Global.
			_, _ = svc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "ui.theme", json.RawMessage(`"tenant-theme"`))
			rTen, _ := svc.Resolve(ctx, "ui.theme")
			if string(rTen.Value) != `"tenant-theme"` {
				t.Fatalf("tenant layer = %s, want tenant-theme", string(rTen.Value))
			}
			// User overrides Tenant.
			_, _ = svc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerUser, "ui.theme", json.RawMessage(`"user-theme"`))
			ins, err := svc.Inspect(ctx, "ui.theme")
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if ins.EffectiveLayer != settings.LayerUser || string(ins.Effective) != `"user-theme"` || len(ins.Chain) < 5 {
				t.Fatalf("Inspect = %+v", ins)
			}
		})

		t.Run("negative-undefined-setting-key-rejected", func(t *testing.T) {
			if _, err := svc.Resolve(ctx, "unknown.key"); !errors.Is(err, settings.ErrInvalid) {
				t.Fatalf("Resolve(unknown) err = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-delete-user-layer-falls-back-to-tenant", func(t *testing.T) {
			if _, err := svc.DeleteLayer(ctx, allowAllAuthz{}, settings.LayerUser, "ui.theme"); err != nil {
				t.Fatalf("DeleteLayer User: %v", err)
			}
			r, _ := svc.Resolve(ctx, "ui.theme")
			if string(r.Value) != `"tenant-theme"` {
				t.Fatalf("after Delete User got %s, want tenant-theme", string(r.Value))
			}
		})

		t.Run("happy-resolve-tenant-without-scope-binding-enforces-disallow-user-layer", func(t *testing.T) {
			memT := settings.NewMemoryProvider(nil)
			cT, cerr := cache.NewMemory("uc-set-tenant", "v1", 32)
			if cerr != nil {
				t.Fatal(cerr)
			}
			tSvc, serr := settings.NewWithOptions(memT, cT, nil, time.Minute,
				settings.WithDefinitions(
					settings.Definition{Key: "auth.policy", Default: json.RawMessage(`"def"`), Inherit: true, DisallowUserLayer: true},
					settings.Definition{Key: "ui.pref", Default: json.RawMessage(`"light"`), Inherit: true, DisallowUserLayer: false},
				),
			)
			if serr != nil {
				t.Fatal(serr)
			}
			if _, err := tSvc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "auth.policy", json.RawMessage(`"tenant-val"`)); err != nil {
				t.Fatal(err)
			}
			got, err := tSvc.ResolveTenant(context.Background(), "t-alpha", "auth.policy")
			if err != nil || string(got.Value) != `"tenant-val"` {
				t.Fatalf("ResolveTenant(auth.policy) = (%s, %v)", got.Value, err)
			}
			if _, err := tSvc.ResolveTenant(context.Background(), "t-alpha", "ui.pref"); !errors.Is(err, settings.ErrInvalid) {
				t.Fatalf("ResolveTenant must reject DisallowUserLayer=false key, got %v", err)
			}
		})
	})
}

func TestUC_SET_02_LockedKeyCannotBeOverriddenByTenant(t *testing.T) {
	memProv := settings.NewMemoryProvider(nil)
	cfgReader, _ := config.NewLoader(nil).Load([]config.Source{{
		Name:   "environment",
		Values: map[string]string{"Settings:security.mfa_required": "true"},
	}})
	lockedProv, err := settings.WithLockedConfiguration(memProv, cfgReader, map[string]func(string) (json.RawMessage, error){
		"security.mfa_required": func(v string) (json.RawMessage, error) { return json.RawMessage(v), nil },
	})
	if err != nil {
		t.Fatalf("WithLockedConfiguration: %v", err)
	}
	memCache, _ := cache.NewMemory("app", "v1", 64)
	svc, err := settings.NewWithOptions(lockedProv, memCache, nil, time.Minute, settings.WithDefinitions(
		settings.Definition{Key: "security.mfa_required", Default: json.RawMessage(`false`), Inherit: true},
	))
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-tenant-override-on-locked-key-returns-ErrLocked", func(t *testing.T) {
		_, err := svc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "security.mfa_required", json.RawMessage(`false`))
		if !errors.Is(err, settings.ErrLocked) {
			t.Fatalf("UpdateLayer on locked key err = %v, want ErrLocked", err)
		}
		res, _ := svc.Resolve(ctx, "security.mfa_required")
		if string(res.Value) != `true` {
			t.Fatalf("locked value changed to %s", string(res.Value))
		}
	})

	t.Run("negative-delete-on-locked-key-returns-ErrLocked", func(t *testing.T) {
		if _, err := svc.DeleteLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "security.mfa_required"); !errors.Is(err, settings.ErrLocked) {
			t.Fatalf("DeleteLayer on locked key err = %v, want ErrLocked", err)
		}
	})

	t.Run("happy-inspect-reports-locked-true", func(t *testing.T) {
		ins, err := svc.Inspect(ctx, "security.mfa_required")
		if err != nil || !ins.Locked {
			t.Fatalf("Inspect = (%+v, %v), want Locked=true", ins, err)
		}
	})
}

func TestUC_SET_03_EncryptedSettingCiphertextInDBAndRedactedInInspect(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.KeyringMigration(env.Engine),
			ucharness.SettingsMigration(env.Engine),
		)
		kek := make([]byte, 32)
		_, _ = rand.Read(kek)
		enc, _ := keyring.StaticEncryptor("set-kek-1", kek)
		store, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
		memCache, _ := cache.NewMemory("app", "v1", 64)
		svc, err := settings.NewWithOptions(
			store, memCache, nil, time.Minute,
			settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
			settings.WithDefinitions(settings.Definition{
				Key:       "smtp.password",
				Default:   json.RawMessage(`""`),
				Encrypted: true,
			}),
		)
		if err != nil {
			t.Fatalf("NewWithOptions: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		const secretPass = "TOP-SECRET-SMTP-PASS-999"

		t.Run("happy-encrypted-at-rest-decrypted-on-resolve-and-redacted-in-inspect", func(t *testing.T) {
			if _, err := svc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "smtp.password", json.RawMessage(`"`+secretPass+`"`)); err != nil {
				t.Fatalf("UpdateLayer: %v", err)
			}
			// Independent Observer verifies DB contains ciphertext, NOT plaintext!
			tbl := env.Observer.Table("pangolin_settings", "entries")
			var stored string
			if err := env.Observer.Row(fmt.Sprintf("SELECT value_json FROM %s WHERE setting_key='smtp.password'", tbl)).Scan(&stored); err != nil {
				t.Fatalf("Observer scan: %v", err)
			}
			if strings.Contains(stored, secretPass) {
				t.Fatalf("DB stored plaintext secret: %s", stored)
			}

			// Resolve decrypts back to plaintext.
			res, err := svc.Resolve(ctx, "smtp.password")
			if err != nil || string(res.Value) != `"`+secretPass+`"` {
				t.Fatalf("Resolve = (%s, %v)", string(res.Value), err)
			}

			// Inspect redacts to "[REDACTED]".
			ins, err := svc.Inspect(ctx, "smtp.password")
			if err != nil || string(ins.Effective) != `"[REDACTED]"` || strings.Contains(fmt.Sprintf("%+v", ins), secretPass) {
				t.Fatalf("Inspect leaked secret or failed redaction: %+v", ins)
			}
		})

		t.Run("negative-encrypted-definition-without-encryptor-returns-ErrEncryptorRequired", func(t *testing.T) {
			svcNoEnc, err := settings.NewWithOptions(store, memCache, nil, time.Minute, settings.WithDefinitions(
				settings.Definition{Key: "smtp.password", Default: json.RawMessage(`""`), Encrypted: true},
			))
			if err != nil {
				t.Fatalf("NewWithOptions: %v", err)
			}
			if _, err := svcNoEnc.UpdateLayer(ctx, allowAllAuthz{}, settings.LayerTenant, "smtp.password", json.RawMessage(`"x"`)); !errors.Is(err, settings.ErrEncryptorRequired) {
				t.Fatalf("UpdateLayer without encryptor err = %v, want ErrEncryptorRequired", err)
			}
		})

		t.Run("boundary-other-tenant-cannot-see-alpha-encrypted-setting", func(t *testing.T) {
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			res, err := svc.Resolve(betaCtx, "smtp.password")
			if err != nil || string(res.Value) != `""` {
				t.Fatalf("beta Resolve = (%s, %v), want empty default", string(res.Value), err)
			}
		})
	})
}

func TestUC_SET_05_TenantEnterpriseOrganizationIsolationAndInheritance(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "set_05")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.OrganizationMigration(env.Engine),
		ucharness.IdempotencyMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
	)
	idem, _ := idempotency.New(idempotency.Config{
		MaxKeyBytes: 128, MaxBodyBytes: 4096, RetryWindow: time.Minute, Retention: time.Hour, Dialect: env.Dialect,
		Protect: func(b []byte) ([]byte, error) { return b, nil }, Unprotect: func(b []byte) ([]byte, error) { return b, nil },
	}, func(context.Context, string) error { return nil })
	mgr := env.NewUOW()
	orgStore, err := organization.NewStore(organization.StoreOptions{
		AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Manager: mgr, Identity: tenancy.Identity,
		Tenants: tenancydb.Authority{DB: env.WorkerDB, Dialect: env.Dialect}, Idempotency: idem,
		Permissions: organization.PermissionFunc(func(context.Context, organization.Snapshot, string) error { return nil }),
		Effects:     organization.EffectsFunc(func(context.Context, organization.Change) error { return nil }),
		UseChecker:  organization.UseCheckerFunc(func(context.Context, scope.ScopeRef) (bool, error) { return false, nil }),
	})
	if err != nil {
		t.Fatalf("organization.NewStore: %v", err)
	}
	orgProv, _ := organization.NewProvider(orgStore)
	actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(orgProv))

	aliceTenant := actors.AsUser(t, "t-alpha", "alice")
	ent, _ := orgStore.CreateEnterprise(aliceTenant, contracts.CreateEnterprise{TenantID: "t-alpha", Slug: "e1", IdempotencyKey: "e1"})
	org1, _ := orgStore.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", EnterpriseID: &ent.Ref.ID, Slug: "o1", IdempotencyKey: "o1"})
	org2, _ := orgStore.CreateOrganization(aliceTenant, contracts.CreateOrganization{TenantID: "t-alpha", EnterpriseID: &ent.Ref.ID, Slug: "o2", IdempotencyKey: "o2"})

	store, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
	memCache, _ := cache.NewMemory("app", "v1", 64)
	svc, err := settings.NewWithOptions(store, memCache, orgStore, time.Minute, settings.WithDefinitions(
		settings.Definition{Key: "locale", Default: json.RawMessage(`"en"`), Inherit: true},
	))
	if err != nil {
		t.Fatalf("settings.NewWithOptions: %v", err)
	}

	aliceEnt := actors.AsUserInScope(t, "t-alpha", "alice", ent.Ref)
	aliceOrg1 := actors.AsUserInScope(t, "t-alpha", "alice", org1.Ref)
	aliceOrg2 := actors.AsUserInScope(t, "t-alpha", "alice", org2.Ref)

	t.Run("happy-inheritance-tenant-enterprise-org-and-org-isolation", func(t *testing.T) {
		_, _ = svc.Update(aliceTenant, allowAllAuthz{}, "locale", json.RawMessage(`"fr"`))
		_, _ = svc.Update(aliceEnt, allowAllAuthz{}, "locale", json.RawMessage(`"de"`))
		_, _ = svc.Update(aliceOrg1, allowAllAuthz{}, "locale", json.RawMessage(`"ja"`))

		// org1 sees own override "ja".
		r1, _ := svc.Resolve(aliceOrg1, "locale")
		// org2 inherits enterprise "de" (never sees org1's "ja"!).
		r2, _ := svc.Resolve(aliceOrg2, "locale")
		// tenant sees "fr" (never sees enterprise/org).
		rt, _ := svc.Resolve(aliceTenant, "locale")

		if string(r1.Value) != `"ja"` || string(r2.Value) != `"de"` || string(rt.Value) != `"fr"` {
			t.Fatalf("got org1=%s org2=%s tenant=%s", string(r1.Value), string(r2.Value), string(rt.Value))
		}
	})

	t.Run("negative-cross-tenant-isolation", func(t *testing.T) {
		betaTenant := actors.AsUser(t, "t-beta", "bob")
		rb, _ := svc.Resolve(betaTenant, "locale")
		if string(rb.Value) != `"en"` {
			t.Fatalf("t-beta leaked t-alpha setting: %s", string(rb.Value))
		}
	})

	t.Run("boundary-layers-order-matches-A80", func(t *testing.T) {
		layers, err := svc.Layers(aliceOrg1, "locale")
		if err != nil {
			t.Fatalf("Layers: %v", err)
		}
		if len(layers) != 7 || layers[0] != settings.LayerUser || layers[1] != settings.LayerOrganization || layers[2] != settings.LayerEnterprise || layers[3] != settings.LayerTenant {
			t.Fatalf("unexpected Layers order: %v", layers)
		}
	})
}

func TestUC_SET_06_HTTPPermissionsAndSecretRedaction(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "set_06")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.KeyringMigration(env.Engine),
		ucharness.SettingsMigration(env.Engine),
	)
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	enc, _ := keyring.StaticEncryptor("http-set-kek", kek)
	store, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
	memCache, _ := cache.NewMemory("app", "v1", 64)
	svc, err := settings.NewWithOptions(
		store, memCache, nil, time.Minute,
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
		settings.WithDefinitions(
			settings.Definition{Key: "api.token", Default: json.RawMessage(`""`), Encrypted: true},
		),
	)
	if err != nil {
		t.Fatalf("settings.NewWithOptions: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	newHTTP := func(authz func(context.Context, string) error) http.Handler {
		h, err := settingshttp.NewHandler(settingshttp.Options{
			Service:      svc,
			Authorizer:   authzFunc(authz),
			MaxBodyBytes: 64 * 1024,
			ResolveContext: func(*http.Request) (context.Context, error) {
				return ctx, nil
			},
		})
		if err != nil {
			t.Fatalf("settingshttp.NewHandler: %v", err)
		}
		return h
	}

	t.Run("negative-missing-read-or-write-returns-403", func(t *testing.T) {
		readOnly := newHTTP(func(_ context.Context, perm string) error {
			if perm == settings.PermissionRead {
				return nil
			}
			return scope.ErrDenied
		})
		// PUT without settings.write -> 403
		reqPut := httptest.NewRequest(http.MethodPut, "/settings/api.token", strings.NewReader(`{"layer":"tenant","value":"secret-999"}`))
		recPut := httptest.NewRecorder()
		readOnly.ServeHTTP(recPut, reqPut)
		if recPut.Code != http.StatusForbidden {
			t.Fatalf("PUT without settings.write status=%d, want 403", recPut.Code)
		}

		// GET without settings.read -> 403
		noPerms := newHTTP(func(context.Context, string) error { return scope.ErrDenied })
		recGet := httptest.NewRecorder()
		noPerms.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/settings/api.token", nil))
		if recGet.Code != http.StatusForbidden {
			t.Fatalf("GET without settings.read status=%d, want 403", recGet.Code)
		}
	})

	t.Run("happy-write-and-read-redacts-secret-in-http-response", func(t *testing.T) {
		rw := newHTTP(func(context.Context, string) error { return nil })
		reqPut := httptest.NewRequest(http.MethodPut, "/settings/api.token", strings.NewReader(`{"layer":"tenant","value":"my-api-secret-xyz"}`))
		recPut := httptest.NewRecorder()
		rw.ServeHTTP(recPut, reqPut)
		if recPut.Code != http.StatusOK {
			t.Fatalf("PUT status=%d body=%s", recPut.Code, recPut.Body.String())
		}

		recGet := httptest.NewRecorder()
		rw.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/settings/api.token", nil))
		if recGet.Code != http.StatusOK {
			t.Fatalf("GET status=%d", recGet.Code)
		}
		if strings.Contains(recGet.Body.String(), "my-api-secret-xyz") || !strings.Contains(recGet.Body.String(), "[REDACTED]") {
			t.Fatalf("HTTP response leaked secret or lacked [REDACTED]: %s", recGet.Body.String())
		}
	})

	t.Run("boundary-unknown-setting-key-returns-400", func(t *testing.T) {
		rw := newHTTP(func(context.Context, string) error { return nil })
		rec := httptest.NewRecorder()
		rw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/nonexistent.key", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown key status=%d, want 400", rec.Code)
		}
	})
}

type authzFunc func(context.Context, string) error

func (f authzFunc) Authorize(ctx context.Context, p string) error { return f(ctx, p) }

type failingDeleteCache struct {
	inner cache.Store
	err   error
	fail  bool
}

func (c *failingDeleteCache) Get(ctx context.Context, r cache.Resource) ([]byte, bool, error) {
	return c.inner.Get(ctx, r)
}
func (c *failingDeleteCache) Set(ctx context.Context, r cache.Resource, val []byte, ttl time.Duration) error {
	return c.inner.Set(ctx, r, val, ttl)
}
func (c *failingDeleteCache) Delete(ctx context.Context, r cache.Resource) error {
	if c.fail {
		return c.err
	}
	return c.inner.Delete(ctx, r)
}

func TestUC_SET_04_CacheNotificationFailureReportedAndConvergesAfterTTL(t *testing.T) {
	errPub := errors.New("cache-invalidation-bus-down")
	clk := ucharness.NewSentinelClock()
	memCache, _ := cache.NewMemoryWithClock("app", "v1", 64, clk)
	fc := &failingDeleteCache{inner: memCache, err: errPub}
	prov := settings.NewMemoryProvider(settings.PublisherFunc(func(context.Context, settings.Change) error {
		return errPub
	}))
	svc, err := settings.NewWithOptions(prov, fc, nil, time.Minute, settings.WithDefinitions(
		settings.Definition{Key: "ui.theme", Default: json.RawMessage(`"light"`), Inherit: true},
	))
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-initial-resolve-warms-cache", func(t *testing.T) {
		r, err := svc.Resolve(ctx, "ui.theme")
		if err != nil || string(r.Value) != `"light"` {
			t.Fatalf("initial Resolve = (%+v, %v)", r, err)
		}
	})

	t.Run("negative-update-reports-notification-failure-with-new-version-and-converges-after-TTL", func(t *testing.T) {
		fc.fail = true
		ver, err := svc.Update(ctx, allowAllAuthz{}, "ui.theme", json.RawMessage(`"dark"`))
		if ver == 0 || !errors.Is(err, errPub) {
			t.Fatalf("Update = (ver=%d, err=%v), want version>0 and wrapped errPub", ver, err)
		}
		// Before TTL expires, cached stale value may still be returned; advance past TTL -> converges to "dark"!
		clk.Advance(time.Minute + time.Second)
		rAfter, err := svc.Resolve(ctx, "ui.theme")
		if err != nil || string(rAfter.Value) != `"dark"` {
			t.Fatalf("Resolve after TTL = (%s, %v), want \"dark\"", string(rAfter.Value), err)
		}
	})

	t.Run("boundary-healthy-cache-delete-clears-immediately-when-provider-succeeds", func(t *testing.T) {
		fc.fail = false
		cleanProv := settings.NewMemoryProvider(nil)
		cleanSvc, _ := settings.NewWithOptions(cleanProv, memCache, nil, time.Minute, settings.WithDefinitions(
			settings.Definition{Key: "ui.theme", Default: json.RawMessage(`"light"`)},
		))
		_, _ = cleanSvc.Resolve(ctx, "ui.theme")
		if _, err := cleanSvc.Update(ctx, allowAllAuthz{}, "ui.theme", json.RawMessage(`"solarized"`)); err != nil {
			t.Fatalf("clean Update: %v", err)
		}
		if r, _ := cleanSvc.Resolve(ctx, "ui.theme"); string(r.Value) != `"solarized"` {
			t.Fatalf("expected immediate cache refresh to solarized, got %s", string(r.Value))
		}
	})
}

func TestUC_SET_07_DefinitionValidationRejectsWrongTypeOrDisallowedValue(t *testing.T) {
	prov := settings.NewMemoryProvider(nil)
	memCache, _ := cache.NewMemory("app", "v1", 64)
	svc, err := settings.NewWithOptions(prov, memCache, nil, time.Minute, settings.WithDefinitions(
		settings.Definition{
			Key:     "export.format",
			Default: json.RawMessage(`"csv"`),
			Validate: func(raw json.RawMessage) error {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return fmt.Errorf("%w: must be string", settings.ErrInvalid)
				}
				if s != "csv" && s != "jsonl" {
					return fmt.Errorf("%w: unsupported format %q", settings.ErrInvalid, s)
				}
				return nil
			},
		},
	))
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-wrong-type-and-disallowed-enum-value-rejected-without-overwriting", func(t *testing.T) {
		if _, err := svc.Update(ctx, allowAllAuthz{}, "export.format", json.RawMessage(`123`)); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("numeric Update err = %v, want ErrInvalid", err)
		}
		if _, err := svc.Update(ctx, allowAllAuthz{}, "export.format", json.RawMessage(`"xml"`)); !errors.Is(err, settings.ErrInvalid) {
			t.Fatalf("disallowed value Update err = %v, want ErrInvalid", err)
		}
		if r, _ := svc.Resolve(ctx, "export.format"); string(r.Value) != `"csv"` {
			t.Fatalf("value mutated after rejected updates: %s", string(r.Value))
		}
	})

	t.Run("happy-valid-allowed-value-persisted", func(t *testing.T) {
		if _, err := svc.Update(ctx, allowAllAuthz{}, "export.format", json.RawMessage(`"jsonl"`)); err != nil {
			t.Fatalf("valid Update err = %v", err)
		}
		if r, _ := svc.Resolve(ctx, "export.format"); string(r.Value) != `"jsonl"` {
			t.Fatalf("got %s, want \"jsonl\"", string(r.Value))
		}
	})

	t.Run("boundary-undefined-key-and-invalid-json-rejected", func(t *testing.T) {
		if _, err := svc.Update(ctx, allowAllAuthz{}, "unknown.key", json.RawMessage(`"x"`)); err == nil {
			t.Fatal("expected undefined setting key to fail")
		}
		if _, err := svc.Update(ctx, allowAllAuthz{}, "export.format", json.RawMessage(`{bad`)); err == nil {
			t.Fatal("expected invalid JSON to fail")
		}
	})
}
