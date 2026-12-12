package i18n_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_I18N_03_MiddlewareAcceptLanguageQValueNegotiation(t *testing.T) {
	b := vfs.NewBuilder()
	_ = b.Mount("locales/app", fstest.MapFS{
		"en.json":      {Data: []byte(`{"hello":"Hello"}`)},
		"zh-Hant.json": {Data: []byte(`{"hello":"哈囉"}`)},
		"ja-JP.json":   {Data: []byte(`{"hello":"こんにちは"}`)},
	})
	mgr, err := i18n.NewManager(
		b.Build(),
		"en",
		[]string{"en", "zh-Hant", "ja-JP"},
		[]i18n.Resource{{Name: "app", VirtualPath: "locales/app", DefaultLocale: "en"}},
	)
	if err != nil {
		t.Fatalf("i18n.NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	var gotLocale, gotText string
	h := i18n.Middleware(mgr)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLocale, _ = i18n.LocaleFromContext(r.Context())
		gotText = mgr.T(r.Context(), "app", "hello")
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("happy-q-value-selects-highest-weighted-supported-locale", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		req.Header.Set("Accept-Language", "fr-FR;q=0.9, ja-JP;q=0.8, zh-Hant;q=0.95")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if gotLocale != "zh-Hant" || gotText != "哈囉" {
			t.Fatalf("got=(%q, %q), want (zh-Hant, 哈囉)", gotLocale, gotText)
		}
	})

	t.Run("negative-unsupported-locale-falls-back-to-default", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		req.Header.Set("Accept-Language", "kl-TLH, xx-ZZ;q=0.5")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if gotLocale != "en" || gotText != "Hello" {
			t.Fatalf("unsupported fallback got=(%q, %q), want (en, Hello)", gotLocale, gotText)
		}
	})

	t.Run("boundary-explicit-lang-query-overrides-accept-language", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?lang=ja-JP", nil).WithContext(ctx)
		req.Header.Set("Accept-Language", "zh-Hant;q=1.0")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if gotLocale != "ja-JP" || gotText != "こんにちは" {
			t.Fatalf("query param override got=(%q, %q), want (ja-JP, こんにちは)", gotLocale, gotText)
		}
	})
}

func TestUC_I18N_01_FallbackChainLocaleScriptDefault(t *testing.T) {
	b := vfs.NewBuilder()
	_ = b.Mount("locales/ui", fstest.MapFS{
		"en.json":         {Data: []byte(`{"only_en":"EnglishOnly","greeting":"Hi"}`)},
		"zh-Hant.json":    {Data: []byte(`{"greeting":"你好","region":"傳統"}`)},
		"zh-Hant-TW.json": {Data: []byte(`{"region":"臺灣"}`)},
	})
	mgr, err := i18n.NewManager(
		b.Build(),
		"en",
		[]string{"en", "zh-Hant", "zh-Hant-TW"},
		[]i18n.Resource{{Name: "ui", VirtualPath: "locales/ui", DefaultLocale: "en"}},
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	t.Run("happy-fallback-chain-resolves-tw-then-hant-then-en", func(t *testing.T) {
		ctx := i18n.WithLocale(context.Background(), "zh-Hant-TW")
		if got := mgr.T(ctx, "ui", "region"); got != "臺灣" {
			t.Fatalf("tw region = %q, want 臺灣", got)
		}
		if got := mgr.T(ctx, "ui", "greeting"); got != "你好" {
			t.Fatalf("hant fallback greeting = %q, want 你好", got)
		}
		if got := mgr.T(ctx, "ui", "only_en"); got != "EnglishOnly" {
			t.Fatalf("default en fallback = %q, want EnglishOnly", got)
		}
	})

	t.Run("negative-missing-key-returns-false-on-Localize", func(t *testing.T) {
		ctx := i18n.WithLocale(context.Background(), "zh-Hant-TW")
		if _, ok := mgr.Localize(ctx, "ui", "does.not.exist"); ok {
			t.Fatal("expected Localize missing key to return false")
		}
	})

	t.Run("boundary-FallbackChain-helper-preserves-exact-order", func(t *testing.T) {
		chain := i18n.FallbackChain("zh-Hant-TW", "en")
		if len(chain) < 3 || chain[0] != "zh-Hant-TW" || chain[1] != "zh-Hant" || chain[len(chain)-1] != "en" {
			t.Fatalf("FallbackChain = %v", chain)
		}
	})
}

func TestUC_I18N_02_VFSModuleLayerOverridesTranslations(t *testing.T) {
	b := vfs.NewBuilder()
	_ = b.Mount("locales/app", fstest.MapFS{
		"en.json": {Data: []byte(`{"title":"Core Title","save":"Save"}`)},
	})
	_ = b.Mount("locales/app", fstest.MapFS{
		"en.json": {Data: []byte(`{"title":"Plugin Custom Title"}`)},
	})
	mgr, err := i18n.NewManager(
		b.Build(),
		"en",
		[]string{"en"},
		[]i18n.Resource{{Name: "app", VirtualPath: "locales/app", DefaultLocale: "en"}},
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := i18n.WithLocale(context.Background(), "en")

	t.Run("happy-later-vfs-layer-overrides-title-and-inherits-save", func(t *testing.T) {
		if got := mgr.T(ctx, "app", "title"); got != "Plugin Custom Title" {
			t.Fatalf("title = %q, want Plugin Custom Title", got)
		}
		if got := mgr.T(ctx, "app", "save"); got != "Save" {
			t.Fatalf("save = %q, want Save", got)
		}
	})

	t.Run("negative-unknown-resource-returns-false", func(t *testing.T) {
		if _, ok := mgr.Localize(ctx, "unknown", "title"); ok {
			t.Fatal("expected unknown resource to return false")
		}
	})

	t.Run("boundary-invalid-default-locale-rejected", func(t *testing.T) {
		if _, err := i18n.NewManager(b.Build(), "", []string{"en"}, nil); err == nil {
			t.Fatal("expected empty defaultLocale to fail")
		}
	})
}

func TestUC_I18N_04_TenantDBOverrideWinsOverFileAndIsolatesTenants(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.I18nMigration(env.Engine))
		store, err := i18ndb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatalf("i18ndb.NewStore: %v", err)
		}
		b := vfs.NewBuilder()
		_ = b.Mount("locales/app", fstest.MapFS{
			"en.json": {Data: []byte(`{"welcome":"File Welcome"}`)},
		})
		mgr, err := i18n.NewManager(
			b.Build(),
			"en",
			[]string{"en"},
			[]i18n.Resource{{Name: "app", VirtualPath: "locales/app", DefaultLocale: "en"}},
			i18n.WithOverrideStore(store),
		)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		alphaCtx := i18n.WithLocale(actors.AsUser(t, "t-alpha", "alice"), "en")
		betaCtx := i18n.WithLocale(actors.AsUser(t, "t-beta", "bob"), "en")

		t.Run("happy-tenant-override-wins-over-system-and-file", func(t *testing.T) {
			ctx := context.Background()
			if err := store.SetOverride(ctx, i18n.Override{TenantID: "", Resource: "app", Locale: "en", Key: "welcome", Value: "System Welcome"}); err != nil {
				t.Fatalf("SetOverride system: %v", err)
			}
			if err := store.SetOverride(ctx, i18n.Override{TenantID: "t-alpha", Resource: "app", Locale: "en", Key: "welcome", Value: "Alpha Welcome"}); err != nil {
				t.Fatalf("SetOverride alpha: %v", err)
			}
			mgr.Invalidate()

			if got := mgr.T(alphaCtx, "app", "welcome"); got != "Alpha Welcome" {
				t.Fatalf("alpha welcome = %q, want Alpha Welcome", got)
			}
			// t-beta sees System Welcome (never t-alpha's override!).
			if got := mgr.T(betaCtx, "app", "welcome"); got != "System Welcome" {
				t.Fatalf("beta welcome = %q, want System Welcome", got)
			}
		})

		t.Run("negative-deleting-tenant-override-reverts-to-system-or-file", func(t *testing.T) {
			if err := store.DeleteOverride(context.Background(), "t-alpha", "app", "en", "welcome"); err != nil {
				t.Fatalf("DeleteOverride: %v", err)
			}
			mgr.Invalidate()
			if got := mgr.T(alphaCtx, "app", "welcome"); got != "System Welcome" {
				t.Fatalf("alpha after delete = %q, want System Welcome", got)
			}
		})

		t.Run("boundary-invalid-override-key-rejected", func(t *testing.T) {
			if err := store.SetOverride(context.Background(), i18n.Override{TenantID: "t-alpha", Resource: "", Locale: "en", Key: "k", Value: "v"}); err == nil {
				t.Fatal("expected empty resource in SetOverride to fail")
			}
		})
	})
}

func TestUC_I18N_05_TenantTimezoneAndInvalidIANARejected(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "i18n_05")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.I18nMigration(env.Engine))
	store, _ := i18ndb.NewStore(env.AppDB, env.Dialect)
	b := vfs.NewBuilder()
	_ = b.Mount("locales/app", fstest.MapFS{"en.json": {Data: []byte(`{"ok":"OK"}`)}})
	mgr, _ := i18n.NewManager(b.Build(), "en", []string{"en"}, []i18n.Resource{{Name: "app", VirtualPath: "locales/app", DefaultLocale: "en"}}, i18n.WithOverrideStore(store))

	t.Run("happy-valid-iana-timezone-persisted-and-resolved", func(t *testing.T) {
		if err := store.SetTenantTimezone(context.Background(), "t-alpha", "Asia/Taipei"); err != nil {
			t.Fatalf("SetTenantTimezone: %v", err)
		}
		loc, err := mgr.ResolveTenantTimezone(context.Background(), "t-alpha")
		if err != nil || loc == nil || loc.String() != "Asia/Taipei" {
			t.Fatalf("ResolveTenantTimezone = (%v, %v)", loc, err)
		}
	})

	t.Run("negative-invalid-iana-timezone-rejected", func(t *testing.T) {
		if _, err := i18n.ParseLocation("Mars/Olympus_Mons"); err == nil {
			t.Fatal("expected invalid IANA name to fail ParseLocation")
		}
		if err := store.SetTenantTimezone(context.Background(), "t-alpha", "Invalid/Zone"); err == nil {
			t.Fatal("expected invalid IANA timezone to fail SetTenantTimezone")
		}
	})

	t.Run("boundary-unset-tenant-timezone-defaults-to-utc", func(t *testing.T) {
		loc, err := mgr.ResolveTenantTimezone(context.Background(), "t-unset")
		if err != nil || loc == nil || loc.String() != "UTC" {
			t.Fatalf("unset tenant timezone = (%v, %v), want UTC", loc, err)
		}
	})
}
