package staticfiles_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/transport/http/staticfiles"
)

func doReq(h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestConfigAndSettingsValidation(t *testing.T) {
	s := staticfiles.DefaultSettings()
	s.ImmutablePrefixes = []string{"/assets/"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	cloned := s.Clone()
	cloned.ImmutablePrefixes[0] = "/mutated/"
	if s.ImmutablePrefixes[0] != "/assets/" {
		t.Fatal("Clone aliased ImmutablePrefixes")
	}
	if _, err := staticfiles.New(s.Config(fstest.MapFS{})); err != nil {
		t.Fatal(err)
	}

	var nilFS fstest.MapFS
	badConfigs := []staticfiles.Config{
		{FS: nil},
		{FS: nilFS},
		{FS: fstest.MapFS{}, Prefix: "no-leading-slash"},
		{FS: fstest.MapFS{}, Prefix: "/a?b"},
		{FS: fstest.MapFS{}, Prefix: "/a#b"},
		{FS: fstest.MapFS{}, Prefix: "/a/../b"},
		{FS: fstest.MapFS{}, Prefix: "/a//b"},
		{FS: fstest.MapFS{}, Prefix: "/a "},
		{FS: fstest.MapFS{}, Prefix: "/a\x01b"},
		{FS: fstest.MapFS{}, MaxFileBytes: -1},
		{FS: fstest.MapFS{}, DefaultCacheControl: "no-cache\r\nX: y"},
		{FS: fstest.MapFS{}, ImmutableCacheControl: "immutable\nX: y"},
		{FS: fstest.MapFS{}, ImmutablePrefixes: []string{"/"}},
		{FS: fstest.MapFS{}, ImmutablePrefixes: []string{"../x"}},
	}
	for i, cfg := range badConfigs {
		if _, err := staticfiles.New(cfg); !errors.Is(err, staticfiles.ErrInvalidConfig) {
			t.Fatalf("case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}
	badSettings := []staticfiles.Settings{
		{Prefix: "relative"},
		{MaxFileBytes: -1},
		{DefaultCacheControl: "bad\r\n"},
		{ImmutablePrefixes: []string{"../bad"}},
	}
	for i, bs := range badSettings {
		if err := bs.Validate(); !errors.Is(err, staticfiles.ErrInvalidConfig) {
			t.Fatalf("settings case %d: expected ErrInvalidConfig, got %v", i, err)
		}
	}
}

func TestFallthroughConditionalRangeAndHeaders(t *testing.T) {
	assets := fstest.MapFS{
		"modules/alpha/css/site.css": {Data: []byte("body{}")},
		"file.unknownext":            {Data: []byte("raw")},
		"big.bin":                    {Data: bytes.Repeat([]byte("a"), 64)},
	}
	mw, err := staticfiles.New(staticfiles.Config{
		FS:           assets,
		Prefix:       "/s",
		MaxFileBytes: 32,
	})
	if err != nil {
		t.Fatal(err)
	}
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusTeapot)
	})
	h := mw(next)

	// Pass-through paths and methods hit next once with zero headers written.
	for _, tc := range []struct{ method, path string }{
		{"POST", "/s/modules/alpha/css/site.css"},
		{"GET", "/s"},
		{"GET", "/s/"},
		{"GET", "/s/modules"},
		{"GET", "/s/modules/"},
		{"GET", "/s/missing.css"},
		{"GET", "/s2/modules/alpha/css/site.css"},
	} {
		nextCalls = 0
		w := doReq(h, tc.method, tc.path)
		if w.Code != http.StatusTeapot || nextCalls != 1 || len(w.Header()) != 0 {
			t.Fatalf("%s %s: code=%d next=%d headers=%v", tc.method, tc.path, w.Code, nextCalls, w.Header())
		}
	}

	// Adversarial paths terminate with 404 and never call next.
	for _, p := range []string{
		"/s/../Views/a.html",
		"/s/%2e%2e/Views/a.html",
		"/s/%5cfoo",
		"/s/%00foo",
		"/s/%252e%252e",
		"/s/x%2Fy",
		"/s//double",
		"/s/a:b",
		"/s/.hidden",
		"/s/trailing.",
		"/s/CON.txt",
		"/s/lpt1",
	} {
		nextCalls = 0
		w := doReq(h, "GET", p)
		if w.Code != http.StatusNotFound || nextCalls != 0 {
			t.Fatalf("%s: code=%d next=%d", p, w.Code, nextCalls)
		}
	}

	// Normal GET, MIME fallback, HEAD, 304, 412, 206, 416.
	w := doReq(h, "GET", "/s/modules/alpha/css/site.css?v=1")
	if w.Code != 200 || w.Body.String() != "body{}" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected GET response: code=%d headers=%v body=%q", w.Code, w.Header(), w.Body.String())
	}
	etag := w.Header().Get("ETag")
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || len(etag) != 66 {
		t.Fatalf("headers=%v", w.Header())
	}
	head := doReq(h, "HEAD", "/s/modules/alpha/css/site.css")
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("ETag") != etag || head.Header().Get("Content-Length") != "6" {
		t.Fatalf("unexpected HEAD: %d len=%d hdr=%v", head.Code, head.Body.Len(), head.Header())
	}
	if doReq(h, "GET", "/s/modules/alpha/css/site.css", "If-None-Match", etag).Code != 304 {
		t.Fatal("expected 304")
	}
	if doReq(h, "GET", "/s/modules/alpha/css/site.css", "If-Match", `"other"`).Code != 412 {
		t.Fatal("expected 412")
	}
	r206 := doReq(h, "GET", "/s/modules/alpha/css/site.css", "Range", "bytes=0-3")
	if r206.Code != 206 || r206.Body.String() != "body" {
		t.Fatalf("expected 206 body, got %d %q", r206.Code, r206.Body.String())
	}
	if unk := doReq(h, "GET", "/s/file.unknownext"); unk.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("expected octet-stream, got %q", unk.Header().Get("Content-Type"))
	}
	if big := doReq(h, "GET", "/s/big.bin"); big.Code != 500 {
		t.Fatalf("expected 500 over MaxFileBytes, got %d", big.Code)
	}

	// Outer Cache-Control: no-store MUST survive even on HTTP 416 from Go 1.27 ServeContent.
	outer := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("Pragma", "no-cache")
		h.ServeHTTP(rw, r)
	})
	w416 := doReq(outer, "GET", "/s/modules/alpha/css/site.css", "Range", "bytes=999-")
	if w416.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416, got %d", w416.Code)
	}
	if w416.Header().Get("Cache-Control") != "no-store" || w416.Header().Get("Pragma") != "no-cache" || w416.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("416 dropped strict headers: %v", w416.Header())
	}
}

func TestSeekableImmutableDevUpdateAndRepresentation(t *testing.T) {
	dir := t.TempDir()
	raw := bytes.Repeat([]byte("0123456789abcdef"), 256)
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	if err := os.WriteFile(filepath.Join(dir, "app.js"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.js.gz"), gz.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Immutable seekable large asset beyond MaxFileBytes, with precompressed representation.
	immMW, err := staticfiles.New(staticfiles.Config{
		FS:           root.FS(),
		Prefix:       "/",
		MaxFileBytes: 64,
		Immutable:    true,
		SelectRepresentation: func(r *http.Request, rel string) (string, string, bool) {
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && rel == "app.js" {
				return "app.js.gz", "gzip", true
			}
			return "", "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := immMW(http.NotFoundHandler())
	plain := doReq(h, "GET", "/app.js", "Range", "bytes=0-3")
	if plain.Code != 206 || plain.Body.String() != "0123" || !strings.Contains(plain.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("plain immutable: code=%d body=%q hdr=%v", plain.Code, plain.Body.String(), plain.Header())
	}
	comp := doReq(h, "GET", "/app.js", "Accept-Encoding", "gzip")
	if comp.Code != 200 || comp.Header().Get("Content-Encoding") != "gzip" || comp.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("gzip: code=%d hdr=%v", comp.Code, comp.Header())
	}
	if comp.Header().Get("ETag") == plain.Header().Get("ETag") {
		t.Fatal("distinct representations must not share ETag")
	}

	// DevMode forcibly disables immutable caching and reflects edits immediately.
	devMW, err := staticfiles.New(staticfiles.Config{
		FS:        root.FS(),
		Prefix:    "/",
		Immutable: true,
		DevMode:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dh := devMW(http.NotFoundHandler())
	if err := os.WriteFile(filepath.Join(dir, "live.css"), []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	w1 := doReq(dh, "GET", "/live.css")
	if w1.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("dev mode must not serve immutable: %v", w1.Header())
	}
	if err := os.WriteFile(filepath.Join(dir, "live.css"), []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	w2 := doReq(dh, "GET", "/live.css", "If-None-Match", w1.Header().Get("ETag"))
	if w2.Code != 200 || w2.Body.String() != "v2" {
		t.Fatalf("dev update failed: %d %q", w2.Code, w2.Body.String())
	}

	// Permission and IO errors return safe 404/500 without calling next.
	permMW, _ := staticfiles.New(staticfiles.Config{FS: errFS{err: fs.ErrPermission}})
	if code := doReq(permMW(http.NotFoundHandler()), "GET", "/x").Code; code != 404 {
		t.Fatalf("expected 404 on ErrPermission, got %d", code)
	}
	ioMW, _ := staticfiles.New(staticfiles.Config{FS: errFS{err: errors.New("disk failure")}})
	if code := doReq(ioMW(http.NotFoundHandler()), "GET", "/x").Code; code != 500 {
		t.Fatalf("expected 500 on IO error, got %d", code)
	}

	// Symlink escape via isolated os.Root fails safely with 404.
	secretDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(secretDir, "secret.txt"), []byte("nope"), 0o600)
	if err := os.Symlink(secretDir, filepath.Join(dir, "escape")); err == nil {
		if code := doReq(dh, "GET", "/escape/secret.txt").Code; code != 404 {
			t.Fatalf("expected 404 on symlink escape, got %d", code)
		}
	}

	// ImmutablePrefixes and IsImmutableAsset callback paths.
	prefMW, err := staticfiles.New(staticfiles.Config{
		FS:                root.FS(),
		Prefix:            "/",
		Immutable:         true,
		ImmutablePrefixes: []string{"/assets/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "assets", "hashed.js"), []byte("h"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "plain.js"), []byte("p"), 0o600)
	ph := prefMW(http.NotFoundHandler())
	if cc := doReq(ph, "GET", "/assets/hashed.js").Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable under prefix, got %q", cc)
	}
	if cc := doReq(ph, "GET", "/plain.js").Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("expected no-cache outside prefix, got %q", cc)
	}
	// Cached ETag hit on second immutable request.
	if w := doReq(ph, "GET", "/assets/hashed.js"); w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	customImmMW, err := staticfiles.New(staticfiles.Config{
		FS:        root.FS(),
		Prefix:    "/",
		Immutable: true,
		IsImmutableAsset: func(rel string) bool {
			return rel == "plain.js"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cc := doReq(customImmMW(http.NotFoundHandler()), "GET", "/plain.js").Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected custom immutable callback match, got %q", cc)
	}

	// Non-regular special file returns 404 without calling next.
	nextCalls := 0
	specialMW, _ := staticfiles.New(staticfiles.Config{FS: fstest.MapFS{"sock": {Data: []byte("x"), Mode: fs.ModeSocket}}})
	sh := specialMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusTeapot)
	}))
	if w := doReq(sh, "GET", "/sock"); w.Code != 404 || nextCalls != 0 {
		t.Fatalf("expected 404 no-next on special file, got %d next=%d", w.Code, nextCalls)
	}

	// Precompressed representation validation (bad variant path and bad encoding token) and Vary merging.
	badVarMW, _ := staticfiles.New(staticfiles.Config{
		FS: root.FS(),
		SelectRepresentation: func(*http.Request, string) (string, string, bool) {
			return "../escape", "gzip", true
		},
	})
	if code := doReq(badVarMW(http.NotFoundHandler()), "GET", "/plain.js").Code; code != 404 {
		t.Fatalf("expected 404 for bad variant path, got %d", code)
	}
	badEncMW, _ := staticfiles.New(staticfiles.Config{
		FS: root.FS(),
		SelectRepresentation: func(*http.Request, string) (string, string, bool) {
			return "plain.js", "gzip\r\ninjected", true
		},
	})
	if code := doReq(badEncMW(http.NotFoundHandler()), "GET", "/plain.js").Code; code != 500 {
		t.Fatalf("expected 500 for bad content encoding, got %d", code)
	}
	varyOuter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin")
		h.ServeHTTP(w, r)
	})
	vw := doReq(varyOuter, "GET", "/app.js", "Accept-Encoding", "gzip")
	if v := vw.Header().Get("Vary"); v != "Origin, Accept-Encoding" {
		t.Fatalf("expected merged Vary, got %q", v)
	}

	// Directory trailing slash and root bare slash pass through.
	dirMW, _ := staticfiles.New(staticfiles.Config{FS: fstest.MapFS{"dir/a.txt": {Data: []byte("a")}}})
	dh2 := dirMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	for _, p := range []string{"/", "/dir/", "/dir"} {
		if code := doReq(dh2, "GET", p).Code; code != http.StatusTeapot {
			t.Fatalf("expected pass-through for %s, got %d", p, code)
		}
	}

	// Non-root prefix with non-slash URL, nil next, and nil request URL.
	if w := doReq(h, "GET", "http://example.test/"); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on bare root with NotFoundHandler, got %d", w.Code)
	}
	nilNextMW, _ := staticfiles.New(staticfiles.Config{FS: fstest.MapFS{}})
	if code := doReq(nilNextMW(nil), "GET", "/missing").Code; code != 404 {
		t.Fatalf("expected 404 for nil next fallback, got %d", code)
	}
	rec := httptest.NewRecorder()
	nilNextMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})).ServeHTTP(rec, &http.Request{Method: http.MethodGet})
	if rec.Code != http.StatusTeapot {
		t.Fatalf("expected pass-through on nil URL, got %d", rec.Code)
	}

	// Stat error after Open distinguishes ErrNotExist (next) vs ErrPermission (404) vs IO (500).
	for _, tc := range []struct {
		err  error
		want int
	}{
		{fs.ErrNotExist, http.StatusTeapot},
		{fs.ErrPermission, http.StatusNotFound},
		{errors.New("stat-io"), http.StatusInternalServerError},
	} {
		smw, _ := staticfiles.New(staticfiles.Config{FS: statErrFS{err: tc.err}})
		sh2 := smw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		}))
		if code := doReq(sh2, "GET", "/f").Code; code != tc.want {
			t.Fatalf("stat err %v: got %d want %d", tc.err, code, tc.want)
		}
	}
}

type statErrFS struct{ err error }

func (s statErrFS) Open(string) (fs.File, error) { return statErrFile{err: s.err}, nil }

type statErrFile struct{ err error }

func (f statErrFile) Stat() (fs.FileInfo, error) { return nil, f.err }
func (f statErrFile) Read([]byte) (int, error)   { return 0, f.err }
func (f statErrFile) Close() error               { return nil }

type errFS struct{ err error }

func (e errFS) Open(string) (fs.File, error) { return nil, e.err }
