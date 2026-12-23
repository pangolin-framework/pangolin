package staticfiles_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/transport/http/staticfiles"
)

func FuzzStaticFilesPath(f *testing.F) {
	for _, seed := range []string{
		"/",
		"/s/",
		"/s/modules/alpha/css/site.css",
		"/s/../Views/secret.html",
		"/s/%2e%2e/Views/secret.html",
		"/s/%5cfoo",
		"/s/%00",
		"/s//double",
		"/s/.hidden",
		"/s/CON.txt",
		"/s/a:b",
		"/s/trailing.",
		"/s/trailing ",
	} {
		f.Add(seed)
	}
	assets := fstest.MapFS{
		"modules/alpha/css/site.css": {Data: []byte("ok")},
	}
	mw, err := staticfiles.New(staticfiles.Config{FS: assets, Prefix: "/s/"})
	if err != nil {
		f.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	f.Fuzz(func(t *testing.T, rawPath string) {
		if !strings.HasPrefix(rawPath, "/") {
			rawPath = "/" + rawPath
		}
		req := &http.Request{Method: http.MethodGet, Header: http.Header{}}
		parsed, err := http.NewRequest(http.MethodGet, "http://example.test", nil)
		if err != nil {
			return
		}
		req.URL = parsed.URL
		req.URL.Path = rawPath
		req.URL.RawPath = rawPath
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		switch w.Code {
		case http.StatusOK, http.StatusNotFound, http.StatusTeapot:
		default:
			t.Fatalf("unexpected status %d for %q", w.Code, rawPath)
		}
	})
}
