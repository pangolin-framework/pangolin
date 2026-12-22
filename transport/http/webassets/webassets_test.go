package webassets_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/transport/http/webassets"
)

type stubProvider struct {
	id   string
	fsys fs.FS
	err  error
}

func (p *stubProvider) Resources() (string, fs.FS, error) {
	return p.id, p.fsys, p.err
}

type nonProvider struct{}

func mustRead(t *testing.T, fsys fs.FS, p string) string {
	t.Helper()
	b, err := fs.ReadFile(fsys, p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestFourLayerPrecedenceAndSeparation(t *testing.T) {
	alphaFS := fstest.MapFS{
		"wwwroot/css/site.css":   {Data: []byte("alpha-css")},
		"Views/Home/Index.html":  {Data: []byte("alpha-view")},
		"Views/Shared/Part.html": {Data: []byte("alpha-part")},
		"Pages/Index.html":       {Data: []byte("alpha-page")},
	}
	betaFS := fstest.MapFS{
		"wwwroot/css/site.css":  {Data: []byte("beta-css")},
		"Views/Home/Index.html": {Data: []byte("beta-view")},
		"Pages/Index.html":      {Data: []byte("beta-page")},
	}
	themeFS := fstest.MapFS{
		"wwwroot/modules/alpha/css/site.css":  {Data: []byte("theme-css")},
		"wwwroot/modules/alpha/css/other.css": {Data: []byte("theme-other")},
		"wwwroot/site.ico":                    {Data: []byte("ico")},
	}
	hostFS := fstest.MapFS{
		"wwwroot/modules/alpha/css/site.css": {Data: []byte("host-css")},
		"Views/alpha/Shared/Part.html":       {Data: []byte("host-part")},
	}

	pubDir := t.TempDir()
	cssDir := filepath.Join(pubDir, "modules", "alpha", "css")
	if err := os.MkdirAll(cssDir, 0o755); err != nil {
		t.Fatal(err)
	}
	devCSS := filepath.Join(cssDir, "site.css")
	if err := os.WriteFile(devCSS, []byte("dev-css"), 0o600); err != nil {
		t.Fatal(err)
	}
	viewsDir := t.TempDir()
	partDir := filepath.Join(viewsDir, "alpha", "Shared")
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partDir, "Part.html"), []byte("dev-part"), 0o600); err != nil {
		t.Fatal(err)
	}
	pagesDir := t.TempDir()
	dr, err := webassets.OpenDevRoots(webassets.DevRootsConfig{
		PublicDir: pubDir,
		ViewsDir:  viewsDir,
		PagesDir:  pagesDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dr.Close(); err != nil {
			t.Fatal(err)
		}
		// Idempotent second Close.
		if err := dr.Close(); err != nil {
			t.Fatal(err)
		}
	}()

	col := webassets.NewCollector()
	if err := col.Visit(t.Context(), "mod-alpha", &stubProvider{id: "alpha", fsys: alphaFS}); err != nil {
		t.Fatal(err)
	}
	if err := col.Visit(t.Context(), "mod-plain", &nonProvider{}); err != nil {
		t.Fatal(err)
	}
	if err := col.Visit(t.Context(), "mod-beta", &stubProvider{id: "beta", fsys: betaFS}); err != nil {
		t.Fatal(err)
	}

	bundle, err := col.Build(
		webassets.WithTheme("theme-1", themeFS),
		webassets.WithHost("host-1", hostFS),
		webassets.WithDevRoots(dr),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !bundle.HasDevOverrides() {
		t.Fatal("expected HasDevOverrides=true")
	}
	if got := strings.Join(bundle.ModuleIDs(), ","); got != "alpha,beta" {
		t.Fatalf("module IDs = %q", got)
	}

	pub := bundle.Public()
	tmpl := bundle.Templates()
	if got := mustRead(t, pub, "modules/alpha/css/site.css"); got != "dev-css" {
		t.Fatalf("got %q, want dev-css", got)
	}
	if got := mustRead(t, pub, "modules/alpha/css/other.css"); got != "theme-other" {
		t.Fatalf("got %q, want theme-other", got)
	}
	if got := mustRead(t, pub, "modules/beta/css/site.css"); got != "beta-css" {
		t.Fatalf("got %q, want beta-css", got)
	}
	if got := mustRead(t, pub, "site.ico"); got != "ico" {
		t.Fatalf("got %q, want ico", got)
	}
	if got := mustRead(t, tmpl, "Views/alpha/Shared/Part.html"); got != "dev-part" {
		t.Fatalf("got %q, want dev-part", got)
	}
	if got := mustRead(t, tmpl, "Views/beta/Home/Index.html"); got != "beta-view" {
		t.Fatalf("got %q, want beta-view", got)
	}

	// ReadAll reports base-to-override diagnostic layers.
	layers, err := pub.ReadAll("modules/alpha/css/site.css")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range layers {
		names = append(names, l.Layer)
	}
	if got := strings.Join(names, ","); got != "alpha,theme-1,host-1,dev" {
		t.Fatalf("layers = %q", got)
	}

	// Public overlay never leaks templates; template overlay never leaks wwwroot.
	if _, err := fs.Stat(pub, "Views/alpha/Shared/Part.html"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("public leaked template: %v", err)
	}
	if _, err := fs.Stat(tmpl, "modules/alpha/css/site.css"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("templates leaked static file: %v", err)
	}

	// Removing dev override falls back to host immediately.
	if err := os.Remove(devCSS); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, pub, "modules/alpha/css/site.css"); got != "host-css" {
		t.Fatalf("fallback after remove got %q, want host-css", got)
	}

	// Collector is sealed after Build.
	if err := col.Visit(t.Context(), "late", &nonProvider{}); !errors.Is(err, webassets.ErrCollectorSealed) {
		t.Fatalf("expected ErrCollectorSealed, got %v", err)
	}
	if err := col.Add("late", "late", alphaFS); !errors.Is(err, webassets.ErrCollectorSealed) {
		t.Fatalf("expected ErrCollectorSealed, got %v", err)
	}
	if _, err := col.Build(); !errors.Is(err, webassets.ErrCollectorSealed) {
		t.Fatalf("expected ErrCollectorSealed, got %v", err)
	}
}

func TestOnlyPagesAndCollectorAdd(t *testing.T) {
	col := webassets.NewCollector()
	if err := col.Add("solo-owner", "solo", fstest.MapFS{
		"Pages/Index.html": {Data: []byte("solo")},
	}); err != nil {
		t.Fatal(err)
	}
	bundle, err := col.Build()
	if err != nil {
		t.Fatal(err)
	}
	if bundle.HasDevOverrides() {
		t.Fatal("expected HasDevOverrides=false")
	}
	if got := mustRead(t, bundle.Templates(), "Pages/solo/Index.html"); got != "solo" {
		t.Fatalf("got %q", got)
	}
	if _, err := bundle.Public().Stat("modules/solo"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected public entry: %v", err)
	}
}

func TestValidationAndShadowedConflicts(t *testing.T) {
	validFS := fstest.MapFS{"wwwroot/a.css": {Data: []byte("a")}}

	// Invalid IDs, duplicate owners, duplicate IDs, nil FS, unknown order.
	cases := []struct {
		name    string
		sources []webassets.ModuleSource
		opts    []webassets.BuildOption
		wantErr error
	}{
		{"empty-owner", []webassets.ModuleSource{{Owner: "", ID: "alpha", FS: validFS}}, nil, webassets.ErrInvalidOwner},
		{"dup-owner", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}, {Owner: "a", ID: "beta", FS: validFS}}, nil, webassets.ErrDuplicateOwner},
		{"bad-id-upper", []webassets.ModuleSource{{Owner: "a", ID: "Alpha", FS: validFS}}, nil, webassets.ErrInvalidResourceID},
		{"bad-id-slash", []webassets.ModuleSource{{Owner: "a", ID: "a/b", FS: validFS}}, nil, webassets.ErrInvalidResourceID},
		{"dup-id", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}, {Owner: "b", ID: "alpha", FS: validFS}}, nil, webassets.ErrDuplicateResourceID},
		{"nil-fs", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: nil}}, nil, webassets.ErrInvalidSource},
		{"missing-from-order", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithModuleOrder([]string{"other"})}, webassets.ErrInvalidOwner},
		{"dup-order", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithModuleOrder([]string{"a", "a"})}, webassets.ErrDuplicateOwner},
		{"empty-order", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithModuleOrder([]string{""})}, webassets.ErrInvalidOwner},
		{"nil-opt", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{nil}, webassets.ErrInvalidOverride},
		{"dup-theme", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithTheme("t1", validFS), webassets.WithTheme("t2", validFS)}, webassets.ErrInvalidOverride},
		{"dup-host", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithHost("h1", validFS), webassets.WithHost("h2", validFS)}, webassets.ErrInvalidOverride},
		{"nil-theme", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithTheme("t1", nil)}, webassets.ErrInvalidSource},
		{"nil-host", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithHost("h1", nil)}, webassets.ErrInvalidSource},
		{"nil-dev-roots", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithDevRoots(nil)}, webassets.ErrInvalidOverride},
		{"dup-dev-pub", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithDevPublic(fstest.MapFS{}), webassets.WithDevPublic(fstest.MapFS{})}, webassets.ErrInvalidOverride},
		{"dup-dev-views", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithDevViews(fstest.MapFS{}), webassets.WithDevViews(fstest.MapFS{})}, webassets.ErrInvalidOverride},
		{"dup-dev-pages", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithDevPages(fstest.MapFS{}), webassets.WithDevPages(fstest.MapFS{})}, webassets.ErrInvalidOverride},
		{"unknown-pub-override", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithHost("h", fstest.MapFS{"wwwroot/modules/ghost/a.css": {Data: []byte("x")}})}, webassets.ErrUnknownModuleOverride},
		{"unknown-view-override", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithTheme("t", fstest.MapFS{"Views/ghost/a.html": {Data: []byte("x")}})}, webassets.ErrUnknownModuleOverride},
		{"unknown-page-override", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithDevPages(fstest.MapFS{"ghost/a.html": {Data: []byte("x")}})}, webassets.ErrUnknownModuleOverride},
		{"non-dir-root", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"wwwroot": {Data: []byte("file")}}}}, nil, webassets.ErrPathConflict},
		{"case-variant-root", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"views/a.html": {Data: []byte("x")}}}}, nil, webassets.ErrPathConflict},
		{"modules-as-file", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithHost("h", fstest.MapFS{"wwwroot/modules": {Data: []byte("x")}})}, webassets.ErrPathConflict},
		{"module-id-as-file-view", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: validFS}}, []webassets.BuildOption{webassets.WithHost("h", fstest.MapFS{"Views/alpha": {Data: []byte("x")}})}, webassets.ErrPathConflict},
		{"case-alias-collision", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"wwwroot/Site.css": {Data: []byte("1")}, "wwwroot/site.css": {Data: []byte("2")}}}}, nil, webassets.ErrPathConflict},
		{"special-file", []webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"wwwroot/link": {Data: []byte("x"), Mode: fs.ModeSymlink}}}}, nil, webassets.ErrPathConflict},
		{"file-dir-conflict-across-layers",
			[]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"wwwroot/x": {Data: []byte("file")}}}},
			[]webassets.BuildOption{webassets.WithHost("h", fstest.MapFS{"wwwroot/modules/alpha/x/y.css": {Data: []byte("nested")}})},
			webassets.ErrPathConflict,
		},
		{"shadowed-file-dir-conflict",
			[]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"wwwroot/x/y.css": {Data: []byte("dir")}}}},
			[]webassets.BuildOption{
				webassets.WithTheme("t", fstest.MapFS{"wwwroot/modules/alpha/x": {Data: []byte("file")}}),
				webassets.WithHost("h", fstest.MapFS{"wwwroot/modules/alpha/x/y.css": {Data: []byte("restored")}}),
			},
			webassets.ErrPathConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := webassets.BuildOrdered(tc.sources, tc.opts...)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
			if err == nil || err.Error() == "" {
				t.Fatal("expected non-empty formatted error")
			}
		})
	}
}

func TestCollectorEdgeCases(t *testing.T) {
	col := webassets.NewCollector()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := col.Visit(ctx, "a", &nonProvider{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := col.Visit(t.Context(), "", &nonProvider{}); !errors.Is(err, webassets.ErrInvalidOwner) {
		t.Fatalf("expected ErrInvalidOwner, got %v", err)
	}
	var nilInst *stubProvider
	if err := col.Visit(t.Context(), "nil-inst", nilInst); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource, got %v", err)
	}
	sentinel := errors.New("res-err")
	if err := col.Visit(t.Context(), "bad-prov", &stubProvider{id: "ok", fsys: fstest.MapFS{}, err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if err := col.Visit(t.Context(), "bad-id", &stubProvider{id: "BAD", fsys: fstest.MapFS{}}); !errors.Is(err, webassets.ErrInvalidResourceID) {
		t.Fatalf("expected ErrInvalidResourceID, got %v", err)
	}
	if err := col.Visit(t.Context(), "nil-fs", &stubProvider{id: "good", fsys: nil}); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource, got %v", err)
	}
	if err := col.Visit(t.Context(), "dup", &nonProvider{}); err != nil {
		t.Fatal(err)
	}
	if err := col.Visit(t.Context(), "dup", &nonProvider{}); !errors.Is(err, webassets.ErrDuplicateOwner) {
		t.Fatalf("expected ErrDuplicateOwner, got %v", err)
	}
	if err := col.Add("", "id", fstest.MapFS{}); !errors.Is(err, webassets.ErrInvalidOwner) {
		t.Fatalf("expected ErrInvalidOwner, got %v", err)
	}
	if err := col.Add("o2", "BAD", fstest.MapFS{}); !errors.Is(err, webassets.ErrInvalidResourceID) {
		t.Fatalf("expected ErrInvalidResourceID, got %v", err)
	}
	if err := col.Add("o2", "good", nil); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource, got %v", err)
	}
	if err := col.Add("dup", "good", fstest.MapFS{}); !errors.Is(err, webassets.ErrDuplicateOwner) {
		t.Fatalf("expected ErrDuplicateOwner, got %v", err)
	}
}

func TestOpenDevRootsOverlapAndSymlinkConfinement(t *testing.T) {
	base := t.TempDir()
	pub := filepath.Join(base, "wwwroot")
	priv := filepath.Join(base, "Views")
	if err := os.Mkdir(pub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(priv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(priv, "secret.html"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reject identical or ancestor/descendant dirs.
	if err := (webassets.DevRootsConfig{PublicDir: base, ViewsDir: pub}).Validate(); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected overlap error, got %v", err)
	}
	if err := (webassets.DevRootsConfig{PublicDir: pub, ViewsDir: pub}).Validate(); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	if err := (webassets.DevRootsConfig{PublicDir: "bad\x00path"}).Validate(); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected NUL error, got %v", err)
	}

	// Non-directory path rejected.
	filePath := filepath.Join(base, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := webassets.OpenDevRoots(webassets.DevRootsConfig{PublicDir: filePath}); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected non-dir error, got %v", err)
	}

	// Independent roots confine symlinks out of wwwroot.
	if err := os.Symlink(filepath.Join("..", "Views"), filepath.Join(pub, "escape")); err != nil {
		t.Skipf("symlink unavailable in this environment: %v", err)
	}
	dr, err := webassets.OpenDevRoots(webassets.DevRootsConfig{PublicDir: pub, ViewsDir: priv})
	if err != nil {
		t.Fatal(err)
	}
	defer dr.Close()
	if _, err := fs.ReadFile(dr.PublicFS(), "escape/secret.html"); err == nil {
		t.Fatal("symlink escaped isolated os.Root")
	}

	// Nil receiver guards and DevRootsConfig.Clone().
	var nilDR *webassets.DevRoots
	if nilDR.PublicFS() != nil || nilDR.ViewsFS() != nil || nilDR.PagesFS() != nil || nilDR.Close() != nil {
		t.Fatal("expected nil DevRoots accessors and Close to be no-ops")
	}
	var nilBundle *webassets.Bundle
	if nilBundle.Public() != nil || nilBundle.Templates() != nil || nilBundle.ModuleIDs() != nil || nilBundle.HasDevOverrides() {
		t.Fatal("expected nil Bundle accessors to return zero values")
	}
	var nilErr *webassets.Error
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatal("expected safe nil Error formatting")
	}
	cfg := webassets.DevRootsConfig{PublicDir: pub, ViewsDir: priv}
	if cfg.Clone() != cfg {
		t.Fatal("Clone mismatch")
	}

	// Symlink pointing to same directory overlaps after EvalSymlinks.
	aliasPub := filepath.Join(base, "pub-alias")
	if err := os.Symlink(pub, aliasPub); err == nil {
		if _, err := webassets.OpenDevRoots(webassets.DevRootsConfig{PublicDir: pub, ViewsDir: aliasPub}); !errors.Is(err, webassets.ErrInvalidOverride) {
			t.Fatalf("expected symlink overlap error, got %v", err)
		}
	}

	// Non-existent dir fails OpenDevRoots.
	if _, err := webassets.OpenDevRoots(webassets.DevRootsConfig{PublicDir: filepath.Join(base, "does-not-exist")}); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected unavailable dir error, got %v", err)
	}

	// Nil Collector guards.
	var nilCol *webassets.Collector
	if err := nilCol.Visit(t.Context(), "a", &nonProvider{}); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource on nil collector Visit, got %v", err)
	}
	if err := nilCol.Add("a", "alpha", fstest.MapFS{}); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource on nil collector Add, got %v", err)
	}
	if _, err := nilCol.Build(); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource on nil collector Build, got %v", err)
	}

	// Default layer names when empty, plus parent-file conflict in Views override.
	bundle, err := webassets.BuildOrdered(
		[]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{"Views/x/y.html": {Data: []byte("ok")}}}},
		webassets.WithTheme("", fstest.MapFS{"wwwroot/t.css": {Data: []byte("t")}}),
		webassets.WithHost("", fstest.MapFS{"wwwroot/h.css": {Data: []byte("h")}}),
		webassets.WithDevPublic(fstest.MapFS{"d.css": {Data: []byte("d")}}),
		webassets.WithDevViews(fstest.MapFS{"alpha/x/y.html": {Data: []byte("dv")}}),
		webassets.WithDevPages(fstest.MapFS{"alpha/p.html": {Data: []byte("dp")}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, bundle.Public(), "t.css"); got != "t" {
		t.Fatalf("got %q", got)
	}
	if got := mustRead(t, bundle.Templates(), "Views/alpha/x/y.html"); got != "dv" {
		t.Fatalf("got %q", got)
	}
	// Duplicate DevRoots with existing DevPublic rejected.
	if _, err := webassets.BuildOrdered(
		[]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: fstest.MapFS{}}},
		webassets.WithDevPublic(fstest.MapFS{}),
		webassets.WithDevRoots(dr),
	); !errors.Is(err, webassets.ErrInvalidOverride) {
		t.Fatalf("expected ErrInvalidOverride for combined dev options, got %v", err)
	}
	// Error.Unwrap returns both kind and cause when cause is present.
	cause := errors.New("underlying")
	we := &webassets.Error{Kind: webassets.ErrInvalidSource, Owner: "a", Layer: "a", Path: "x", Detail: "fail", Cause: cause}
	if !errors.Is(we, webassets.ErrInvalidSource) || !errors.Is(we, cause) {
		t.Fatalf("expected wrapped errors in %v", we)
	}
	// ReadDir error and Stat error on custom fs.FS propagate as ErrInvalidSource.
	errStatFS := statFailFS{err: errors.New("io-boom")}
	if _, err := webassets.BuildOrdered([]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: errStatFS}}); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource for read dir failure, got %v", err)
	}
	if _, err := webassets.BuildOrdered([]webassets.ModuleSource{{Owner: "a", ID: "alpha", FS: errSubStatFS{err: errors.New("stat-boom")}}}); !errors.Is(err, webassets.ErrInvalidSource) {
		t.Fatalf("expected ErrInvalidSource for stat failure, got %v", err)
	}
}

type statFailFS struct{ err error }

func (f statFailFS) Open(string) (fs.File, error) { return nil, f.err }

type errSubStatFS struct{ err error }

func (f errSubStatFS) Open(name string) (fs.File, error) {
	if name == "." {
		return fstest.MapFS{}.Open(".")
	}
	return nil, f.err
}
