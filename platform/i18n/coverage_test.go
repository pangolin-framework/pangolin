package i18n

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

type blockingOverrideStore struct {
	versionFn func(ctx context.Context) (int64, error)
	listFn    func(ctx context.Context, tenantID string) ([]Override, error)
	tzFn      func(ctx context.Context, tenantID string) (string, bool, error)
}

func (b *blockingOverrideStore) Version(ctx context.Context) (int64, error) {
	return b.versionFn(ctx)
}
func (b *blockingOverrideStore) ListOverrides(ctx context.Context, tenantID string) ([]Override, error) {
	return b.listFn(ctx, tenantID)
}
func (b *blockingOverrideStore) SetOverride(context.Context, Override) error { return nil }
func (b *blockingOverrideStore) DeleteOverride(context.Context, string, string, string, string) error {
	return nil
}
func (b *blockingOverrideStore) GetTenantTimezone(ctx context.Context, tenantID string) (string, bool, error) {
	return b.tzFn(ctx, tenantID)
}
func (b *blockingOverrideStore) SetTenantTimezone(context.Context, string, string) error { return nil }

func TestI18nHardeningAndConcurrency(t *testing.T) {
	// 1. ParseLocation rejects "Local" / "local" (host-dependent non-IANA).
	for _, bad := range []string{"Local", "local", " LOCAL "} {
		if _, err := ParseLocation(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ParseLocation(%q) = %v, want ErrInvalid", bad, err)
		}
	}

	// 2. Resource.DefaultLocale validated (invalid rejected) and loaded from VFS even if outside supportedLocales.
	if _, err := NewManager(nil, "en", []string{"en"}, []Resource{
		{Name: "bad", DefaultLocale: "invalid_locale_tag_1234567890"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid Resource.DefaultLocale = %v, want ErrInvalid", err)
	}
	resFS := fstest.MapFS{
		"locales/custom/fr.json": {Data: []byte(`{"hi":"Bonjour {a} {b}"}`)},
	}
	vb := vfs.NewBuilder()
	_ = vb.Mount("", resFS)
	mgr, err := NewManager(vb.Build(), "en", []string{"en"}, []Resource{
		{Name: "custom", VirtualPath: "locales/custom", DefaultLocale: "fr"},
	})
	if err != nil {
		t.Fatalf("NewManager with resource-specific DefaultLocale failed: %v", err)
	}
	// 3. Single-pass strings.NewReplacer prevents second-order placeholder substitution.
	got, ok := mgr.Localize(context.Background(), "custom", "hi", map[string]any{
		"a": "{b}",
		"b": "SECRET",
	})
	if !ok || got != "Bonjour {b} SECRET" {
		t.Fatalf("second-order placeholder substitution bug: got %q ok=%v", got, ok)
	}

	// 4. ListOverrides runs OUTSIDE m.mu.Lock() AND monotonic overrideVer prevents stale overwrite!
	inSlowList := make(chan struct{})
	releaseSlowList := make(chan struct{})
	var callNum int
	var verMu = make(chan struct{}, 1)
	verMu <- struct{}{}
	slowStore := &blockingOverrideStore{
		versionFn: func(context.Context) (int64, error) {
			<-verMu
			callNum++
			n := callNum
			verMu <- struct{}{}
			if n == 1 {
				return 1, nil // Slow goroutine sees stale version 1
			}
			return 2, nil // Fast goroutine sees newer version 2
		},
		listFn: func(_ context.Context, tenantID string) ([]Override, error) {
			if tenantID == "t-slow" {
				close(inSlowList)
				<-releaseSlowList
				return []Override{{TenantID: "t-slow", Resource: "custom", Locale: "fr", Key: "hi", Value: "STALE-V1"}}, nil
			}
			if tenantID == "t-fast" {
				return []Override{{TenantID: "t-fast", Resource: "custom", Locale: "fr", Key: "hi", Value: "FRESH-V2"}}, nil
			}
			return []Override{{TenantID: "", Resource: "custom", Locale: "fr", Key: "hi", Value: "SYS-V2"}}, nil
		},
		tzFn: func(context.Context, string) (string, bool, error) {
			return "UTC", true, nil
		},
	}
	mgrConc, err := NewManager(vb.Build(), "en", []string{"en"}, []Resource{
		{Name: "custom", VirtualPath: "locales/custom", DefaultLocale: "fr"},
	}, WithOverrideStore(slowStore))
	if err != nil {
		t.Fatal(err)
	}
	slowDone := make(chan error, 1)
	go func() {
		slowDone <- mgrConc.ensureOverrides(context.Background(), "t-slow")
	}()
	// Wait until slow goroutine is inside ListOverrides("t-slow").
	<-inSlowList
	// Because ListOverrides runs OUTSIDE m.mu.Lock(), fast goroutine advances overrideVer to 2 immediately without deadlock!
	if err := mgrConc.ensureOverrides(context.Background(), "t-fast"); err != nil {
		t.Fatalf("fast ensureOverrides failed while slow ListOverrides in flight: %v", err)
	}
	close(releaseSlowList)
	if err := <-slowDone; err != nil {
		t.Fatalf("slow ensureOverrides err: %v", err)
	}
	mgrConc.mu.RLock()
	gotVer := mgrConc.overrideVer
	_, hasStale := mgrConc.overrides["t-slow"]
	mgrConc.mu.RUnlock()
	if gotVer != 2 || hasStale {
		t.Fatalf("monotonic overrideVer violated: ver=%d hasStale=%v", gotVer, hasStale)
	}

	// 5. Stale GetTenantTimezone does NOT poison tzCache if overrideVer/Invalidate changed during DB I/O.
	inTZ := make(chan struct{})
	releaseTZ := make(chan struct{})
	tzCalls := 0
	tzStore := &blockingOverrideStore{
		versionFn: func(context.Context) (int64, error) { return 1, nil },
		listFn:    func(context.Context, string) ([]Override, error) { return nil, nil },
		tzFn: func(context.Context, string) (string, bool, error) {
			tzCalls++
			if tzCalls == 1 {
				close(inTZ)
				<-releaseTZ
				return "America/New_York", true, nil
			}
			return "Asia/Tokyo", true, nil
		},
	}
	mgrTZ, _ := NewManager(nil, "en", []string{"en"}, nil, WithOverrideStore(tzStore))
	tzDone := make(chan struct{})
	go func() {
		_, _ = mgrTZ.ResolveTenantTimezone(context.Background(), "t-tz")
		close(tzDone)
	}()
	<-inTZ
	// Invalidate while GetTenantTimezone is in flight!
	mgrTZ.Invalidate()
	close(releaseTZ)
	<-tzDone
	// Subsequent call must observe Asia/Tokyo, NOT stale America/New_York cached before Invalidate!
	loc, err := mgrTZ.ResolveTenantTimezone(context.Background(), "t-tz")
	if err != nil || loc.String() != "Asia/Tokyo" {
		t.Fatalf("stale timezone poisoned tzCache: got %v err=%v", loc, err)
	}
}

func FuzzLocalizeAndNegotiate(f *testing.F) {
	f.Add("zh-TW,zh;q=0.9,en;q=0.8", "hello", "user", "{other}", "world")
	f.Add("ja-JP;q=0.5,en-US", "greet", "a", "{b}", "{a}")
	f.Add("", "missing", "", "", "")
	f.Add(";;;invalid;;;", "greet", "name", "Ada", "ignored")

	baseFS := fstest.MapFS{
		"locales/app/en.json":      {Data: []byte(`{"hello":"Hello {user} and {other}","greet":"Hi {a} {b} {name}"}`)},
		"locales/app/zh-Hant.json": {Data: []byte(`{"hello":"你好 {user} 與 {other}"}`)},
	}
	vb := vfs.NewBuilder()
	_ = vb.Mount("", baseFS)
	mgr, err := NewManager(vb.Build(), "en", []string{"en", "zh-Hant", "ja"}, []Resource{
		{Name: "app", VirtualPath: "locales/app"},
	})
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, acceptLang, key, argKey, argVal1, argVal2 string) {
		loc := mgr.Negotiate(acceptLang)
		if loc == "" {
			t.Fatal("Negotiate returned empty locale")
		}
		ctx := WithLocale(context.Background(), loc)
		_ = FallbackChain(loc, mgr.DefaultLocale())
		_, _ = mgr.Localize(ctx, "app", key, map[string]any{
			argKey:  argVal1,
			"other": argVal2,
			"b":     argVal2,
		})
		// ParseLocation must never accept "Local" regardless of input.
		if parsed, err := ParseLocation(acceptLang); err == nil && parsed == time.Local && !strings.EqualFold(strings.TrimSpace(acceptLang), "UTC") {
			// time.LoadLocation never returns time.Local unless input was "Local".
			if strings.EqualFold(strings.TrimSpace(acceptLang), "Local") {
				t.Fatalf("ParseLocation unexpectedly accepted Local")
			}
		}
	})
}
