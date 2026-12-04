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
	"github.com/pangolin-framework/pangolin/security/scope"
)

type memOverrideStore struct {
	ver       int64
	overrides []Override
	timezones map[string]string
}

func (m *memOverrideStore) Version(context.Context) (int64, error) { return m.ver, nil }
func (m *memOverrideStore) ListOverrides(_ context.Context, tenantID string) ([]Override, error) {
	var out []Override
	for _, o := range m.overrides {
		if o.TenantID == tenantID {
			out = append(out, o)
		}
	}
	return out, nil
}
func (m *memOverrideStore) SetOverride(_ context.Context, o Override) error {
	m.ver++
	o.Version = m.ver
	for i := range m.overrides {
		if m.overrides[i].TenantID == o.TenantID && m.overrides[i].Resource == o.Resource && m.overrides[i].Locale == o.Locale && m.overrides[i].Key == o.Key {
			m.overrides[i] = o
			return nil
		}
	}
	m.overrides = append(m.overrides, o)
	return nil
}
func (m *memOverrideStore) DeleteOverride(_ context.Context, tenantID, resource, locale, key string) error {
	m.ver++
	var kept []Override
	for _, o := range m.overrides {
		if o.TenantID == tenantID && o.Resource == resource && o.Locale == locale && o.Key == key {
			continue
		}
		kept = append(kept, o)
	}
	m.overrides = kept
	return nil
}
func (m *memOverrideStore) GetTenantTimezone(_ context.Context, tenantID string) (string, bool, error) {
	tz, ok := m.timezones[tenantID]
	return tz, ok, nil
}
func (m *memOverrideStore) SetTenantTimezone(_ context.Context, tenantID, tz string) error {
	m.ver++
	if m.timezones == nil {
		m.timezones = map[string]string{}
	}
	m.timezones[tenantID] = tz
	return nil
}

type scopeStub struct{}

func (scopeStub) Kinds() []string { return []string{"tenant"} }
func (scopeStub) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (scopeStub) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func boundTenant(t *testing.T, tid string) context.Context {
	t.Helper()
	r, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, scopeStub{})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestVFSOverlayMergeInheritanceOverridesAndMiddleware(t *testing.T) {
	baseFS := fstest.MapFS{
		"locales/common/en.json":      {Data: []byte(`{"save":"Save","cancel":"Cancel"}`)},
		"locales/common/zh-Hant.json": {Data: []byte(`{"save":"儲存"}`)},
		"locales/orders/en.json":      {Data: []byte(`{"texts":{"title":"Orders","greeting":"Hello, {name}!"}}`)},
		"locales/orders/zh-Hant.json": {Data: []byte(`{"title":"訂單","greeting":"你好，{name}！"}`)},
	}
	// Downstream module partially overrides only "title" in orders/zh-Hant.json without repeating "greeting".
	downstreamFS := fstest.MapFS{
		"locales/orders/zh-Hant.json": {Data: []byte(`{"title":"商業訂單"}`)},
	}

	b := vfs.NewBuilder()
	_ = b.MountLayer("base-mod", "", baseFS)
	_ = b.MountLayer("custom-mod", "", downstreamFS)
	overlay := b.Build()

	store := &memOverrideStore{}
	mgr, err := NewManager(overlay, "en", []string{"en", "zh-Hant", "ja"}, []Resource{
		{Name: "common", VirtualPath: "locales/common"},
		{Name: "orders", VirtualPath: "locales/orders", BaseResources: []string{"common"}},
	}, WithOverrideStore(store))
	if err != nil {
		t.Fatal(err)
	}

	// Verify VFS partial override merged cleanly.
	zhCtx := WithLocale(context.Background(), "zh-Hant-TW")
	if got := mgr.T(zhCtx, "orders", "title"); got != "商業訂單" {
		t.Fatalf("expected downstream VFS override, got %q", got)
	}
	if got := mgr.T(zhCtx, "orders", "greeting", map[string]any{"name": "Ada"}); got != "你好，Ada！" {
		t.Fatalf("expected base VFS key preserved + formatted, got %q", got)
	}
	// Verify resource inheritance + locale fallback chain (orders -> common -> zh-Hant -> en).
	if got := mgr.T(zhCtx, "orders", "save"); got != "儲存" {
		t.Fatalf("expected inherited common/zh-Hant key, got %q", got)
	}
	if got := mgr.T(zhCtx, "orders", "cancel"); got != "Cancel" {
		t.Fatalf("expected inherited fallback to en, got %q", got)
	}
	if got, ok := mgr.Localize(zhCtx, "orders", "does.not.exist"); ok || got != "does.not.exist" {
		t.Fatalf("expected missing key passthrough, got %q ok=%v", got, ok)
	}

	// Verify completeness check catches missing zh-Hant/cancel and missing ja keys.
	missing := mgr.CheckCompleteness("zh-Hant")
	if len(missing) != 1 || missing[0].Resource != "common" || missing[0].Key != "cancel" {
		t.Fatalf("unexpected missing list: %+v", missing)
	}
	if len(mgr.Keys()) < 4 {
		t.Fatalf("expected defined keys, got %v", mgr.Keys())
	}

	// Verify BCP-47 Accept-Language negotiation.
	if got := mgr.Negotiate("zh-TW,zh;q=0.9,en;q=0.8"); got != "zh-Hant" {
		t.Fatalf("expected zh-Hant negotiation, got %q", got)
	}
	if got := mgr.Negotiate("ja-JP,en;q=0.5"); got != "ja" {
		t.Fatalf("expected ja negotiation, got %q", got)
	}
	if got := mgr.Negotiate("fr-FR"); got != "en" {
		t.Fatalf("expected default en fallback for unsupported fr-FR, got %q", got)
	}

	// Dynamic DB overrides: system < tenant, auto-invalidated on version bump.
	t1Ctx := WithLocale(boundTenant(t, "t1"), "zh-Hant")
	t2Ctx := WithLocale(boundTenant(t, "t2"), "zh-Hant")
	_ = store.SetOverride(t1Ctx, Override{TenantID: "", Resource: "orders", Locale: "zh-Hant", Key: "title", Value: "系統自訂訂單"})
	if got := mgr.T(t1Ctx, "orders", "title"); got != "系統自訂訂單" {
		t.Fatalf("expected system DB override, got %q", got)
	}
	_ = store.SetOverride(t1Ctx, Override{TenantID: "t1", Resource: "orders", Locale: "zh-Hant", Key: "title", Value: "租戶一專屬訂單"})
	if got := mgr.T(t1Ctx, "orders", "title"); got != "租戶一專屬訂單" {
		t.Fatalf("expected tenant DB override, got %q", got)
	}
	// Tenant t2 still sees system override, not t1's override.
	if got := mgr.T(t2Ctx, "orders", "title"); got != "系統自訂訂單" {
		t.Fatalf("tenant override leaked to t2: got %q", got)
	}

	// Tenant timezone + HTTP Middleware.
	_ = store.SetTenantTimezone(context.Background(), "t1", "Asia/Taipei")
	mgr.Invalidate()
	var gotLoc string
	var gotTZ string
	h := Middleware(mgr)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLoc, _ = LocaleFromContext(r.Context())
		gotTZ = TimezoneFromContext(r.Context()).String()
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/orders", nil).WithContext(boundTenant(t, "t1"))
	req.Header.Set("Accept-Language", "zh-TW")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if gotLoc != "zh-Hant" || gotTZ != "Asia/Taipei" || rec.Header().Get("Content-Language") != "zh-Hant" {
		t.Fatalf("middleware mismatch: loc=%q tz=%q header=%q", gotLoc, gotTZ, rec.Header().Get("Content-Language"))
	}
}

func TestValidationAndCycles(t *testing.T) {
	if _, err := ParseLocation(""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty tz: %v", err)
	}
	if _, err := ParseLocation("Mars/Olympus_Mons"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad tz: %v", err)
	}
	if loc, err := ParseLocation("America/New_York"); err != nil || loc.String() != "America/New_York" {
		t.Fatalf("valid tz: %v %v", loc, err)
	}
	if TimezoneFromContext(WithTimezone(context.Background(), nil)) != time.UTC {
		t.Fatal("nil tz should default to UTC")
	}
	if _, err := NewManager(nil, "", nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty default locale: %v", err)
	}
	if _, err := NewManager(nil, "en", nil, []Resource{
		{Name: "a", BaseResources: []string{"b"}},
		{Name: "b", BaseResources: []string{"a"}},
	}); !errors.Is(err, ErrCycle) {
		t.Fatalf("expected ErrCycle, got %v", err)
	}
	if _, err := NewManager(nil, "en", nil, []Resource{
		{Name: "a", BaseResources: []string{"missing"}},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown base, got %v", err)
	}
}
