package i18n

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

type errOverrideStore struct {
	verErr  error
	listErr error
	tzErr   error
	tzVal   string
	tzFound bool
}

func (e errOverrideStore) Version(context.Context) (int64, error) { return 1, e.verErr }
func (e errOverrideStore) ListOverrides(context.Context, string) ([]Override, error) {
	return nil, e.listErr
}
func (e errOverrideStore) SetOverride(context.Context, Override) error { return nil }
func (e errOverrideStore) DeleteOverride(context.Context, string, string, string, string) error {
	return nil
}
func (e errOverrideStore) GetTenantTimezone(context.Context, string) (string, bool, error) {
	return e.tzVal, e.tzFound, e.tzErr
}
func (e errOverrideStore) SetTenantTimezone(context.Context, string, string) error { return nil }

func TestI18nCoverageEdges(t *testing.T) {
	if TimezoneFromContext(context.Background()) != time.UTC {
		t.Fatal("default tz must be UTC")
	}
	if NormalizeLocale("") != "" {
		t.Fatal("empty locale")
	}
	if NormalizeLocale("invalid_locale_tag_1234567890") == "" {
		t.Fatal("fallback normalize")
	}

	// NewManager error branches.
	if _, err := NewManager(nil, "en", []string{"invalid_locale_tag_1234567890"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad supported locale: %v", err)
	}
	if _, err := NewManager(nil, "en", nil, []Resource{{Name: ""}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty resource name: %v", err)
	}
	if _, err := NewManager(nil, "en", nil, []Resource{{Name: "dup"}, {Name: "dup"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dup resource: %v", err)
	}
	badJSONFS := fstest.MapFS{"locales/a/en.json": {Data: []byte(`{not-json`)}}
	b := vfs.NewBuilder()
	_ = b.Mount("", badJSONFS)
	if _, err := NewManager(b.Build(), "en", []string{"en"}, []Resource{{Name: "a", VirtualPath: "locales/a"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad json: %v", err)
	}

	// SupportedLocales, DefaultLocale, Negotiate edge cases, CheckCompleteness empty.
	goodFS := fstest.MapFS{"locales/a/en.json": {Data: []byte(`{"k":"v"}`)}}
	b2 := vfs.NewBuilder()
	_ = b2.Mount("", goodFS)
	mgr, err := NewManager(b2.Build(), "en", []string{"en", "ja"}, []Resource{
		{Name: "a", VirtualPath: "locales/a", DefaultLocale: "en"},
		{Name: "empty"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mgr.DefaultLocale() != "en" || len(mgr.SupportedLocales()) != 2 {
		t.Fatalf("locales mismatch: %q %v", mgr.DefaultLocale(), mgr.SupportedLocales())
	}
	if mgr.Negotiate("") != "en" || mgr.Negotiate(";;;invalid;;;") != "en" {
		t.Fatal("negotiate fallback failed")
	}
	if missing := mgr.CheckCompleteness(); len(missing) != 1 {
		t.Fatalf("expected 1 missing key in ja, got %+v", missing)
	}
	if got, ok := mgr.Localize(context.Background(), "unknown", "k"); ok || got != "k" {
		t.Fatal("unknown resource should miss")
	}
	if got, ok := mgr.Localize(context.Background(), "a", "k"); !ok || got != "v" {
		t.Fatalf("default locale lookup failed: %q %v", got, ok)
	}

	// ResolveTenantTimezone edge cases: empty tenant, store errors, invalid tz, cached tz.
	if loc, err := mgr.ResolveTenantTimezone(context.Background(), ""); err != nil || loc != time.UTC {
		t.Fatal(loc, err)
	}
	boom := errors.New("db down")
	mgrVerErr, _ := NewManager(nil, "en", nil, nil, WithOverrideStore(errOverrideStore{verErr: boom}))
	if _, err := mgrVerErr.ResolveTenantTimezone(context.Background(), "t1"); !errors.Is(err, boom) {
		t.Fatalf("expected verErr, got %v", err)
	}
	mgrListErr, _ := NewManager(nil, "en", nil, nil, WithOverrideStore(errOverrideStore{listErr: boom}))
	if _, err := mgrListErr.ResolveTenantTimezone(context.Background(), "t1"); !errors.Is(err, boom) {
		t.Fatalf("expected listErr, got %v", err)
	}
	mgrTZErr, _ := NewManager(nil, "en", nil, nil, WithOverrideStore(errOverrideStore{tzErr: boom}))
	if _, err := mgrTZErr.ResolveTenantTimezone(context.Background(), "t1"); !errors.Is(err, boom) {
		t.Fatalf("expected tzErr, got %v", err)
	}
	mgrBadTZ, _ := NewManager(nil, "en", nil, nil, WithOverrideStore(errOverrideStore{tzVal: "Bad/Zone", tzFound: true}))
	if _, err := mgrBadTZ.ResolveTenantTimezone(context.Background(), "t1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on bad tz, got %v", err)
	}
	mgrGoodTZ, _ := NewManager(nil, "en", nil, nil, WithOverrideStore(errOverrideStore{tzVal: "Asia/Tokyo", tzFound: true}))
	if loc, err := mgrGoodTZ.ResolveTenantTimezone(context.Background(), "t1"); err != nil || loc.String() != "Asia/Tokyo" {
		t.Fatalf("first tz resolve: %v %v", loc, err)
	}
	// Second call hits tzCache.
	if loc, err := mgrGoodTZ.ResolveTenantTimezone(context.Background(), "t1"); err != nil || loc.String() != "Asia/Tokyo" {
		t.Fatalf("cached tz resolve: %v %v", loc, err)
	}

	// Middleware with nil manager and ?lang= query param.
	rec := httptest.NewRecorder()
	Middleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("nil middleware: %d", rec.Code)
	}
	rec2 := httptest.NewRecorder()
	Middleware(mgr)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/?lang=ja", nil))
	if rec2.Header().Get("Content-Language") != "ja" {
		t.Fatalf("expected ja from query, got %q", rec2.Header().Get("Content-Language"))
	}
}
