package i18n_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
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
