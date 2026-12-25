package http_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/objectlocking"
	olhttp "github.com/pangolin-framework/pangolin/modules/objectlocking/http"
)

func TestMiddlewareExtractsToken(t *testing.T) {
	var got string
	var ok bool
	h := olhttp.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok = objectlocking.TokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPut, "/doc", nil)
	req.Header.Set(objectlocking.HeaderLockToken, "tok-abc")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !ok || got != "tok-abc" {
		t.Fatalf("got=(%q,%v), want (tok-abc,true)", got, ok)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/doc", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if ok {
		t.Fatalf("expected absent token when header missing, got %q", got)
	}
}
