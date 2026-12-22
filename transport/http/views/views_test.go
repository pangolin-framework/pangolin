package views_test

import (
	"context"
	"errors"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/transport/http/views"
)

func TestIsolatedViewsLayoutsPartialsAndEscaping(t *testing.T) {
	fsys := fstest.MapFS{
		"Views/alpha/Shared/Layout.html": {Data: []byte(`[{{template "body" .}}]`)},
		"Views/alpha/Shared/Part.html":   {Data: []byte(`alpha:{{.}}`)},
		"Views/alpha/Home/Index.html":    {Data: []byte(`view {{template "part" .}}`)},
		"Views/beta/Shared/Layout.html":  {Data: []byte(`({{template "body" .}})`)},
		"Views/beta/Shared/Part.html":    {Data: []byte(`beta:{{.}}`)},
		"Views/beta/Home/Index.html":     {Data: []byte(`view {{template "part" .}}`)},
		"Pages/solo/Index.html":          {Data: []byte(`hello {{.}}`)},
		"Pages/cond/Index.html":          {Data: []byte(`{{if .Show}}{{.Text}}{{else}}{{range .Items}}{{template "item" .}}{{end}}{{end}}{{with .Note}}{{.}}{{end}}`)},
		"Pages/cond/Item.html":           {Data: []byte(`- {{.}}`)},
	}

	s := views.DefaultSettings()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Clone() != s {
		t.Fatal("Clone mismatch")
	}

	eng, err := views.New(s.Config(fsys, []views.Entry{
		{
			Name:       "alpha.home",
			ResourceID: "alpha",
			Layout:     "Views/alpha/Shared/Layout.html",
			Body:       "Views/alpha/Home/Index.html",
			Partials:   map[string]string{"part": "Views/alpha/Shared/Part.html"},
			Sample:     "sample",
		},
		{
			Name:       "beta.home",
			ResourceID: "beta",
			Layout:     "Views/beta/Shared/Layout.html",
			Body:       "Views/beta/Home/Index.html",
			Partials:   map[string]string{"part": "Views/beta/Shared/Part.html"},
			Sample:     "sample",
		},
		{
			Name:   "solo.index",
			Body:   "Pages/solo/Index.html",
			Sample: "<b>",
		},
		{
			Name:     "cond.index",
			Body:     "Pages/cond/Index.html",
			Partials: map[string]string{"item": "Pages/cond/Item.html"},
			Sample: struct {
				Show  bool
				Text  string
				Items []string
				Note  string
			}{Items: []string{"a"}, Note: "n"},
		},
	}, template.FuncMap{"upper": strings.ToUpper}))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(eng.Names(), ","); got != "alpha.home,beta.home,cond.index,solo.index" {
		t.Fatalf("names = %q", got)
	}

	// Cross-module same basenames remain strictly isolated and HTML-escaped.
	outA, err := eng.Render("alpha.home", "<i>")
	if err != nil || string(outA) != "[view alpha:&lt;i&gt;]" {
		t.Fatalf("alpha got %q err=%v", outA, err)
	}
	outB, err := eng.Render("beta.home", "<i>")
	if err != nil || string(outB) != "(view beta:&lt;i&gt;)" {
		t.Fatalf("beta got %q err=%v", outB, err)
	}
	outSolo, err := eng.Render("solo.index", "<script>")
	if err != nil || string(outSolo) != "hello &lt;script&gt;" {
		t.Fatalf("solo got %q err=%v", outSolo, err)
	}

	// Typed Renderer helper binds cleanly to entry name.
	fn, err := views.Renderer[string](eng, "solo.index")
	if err != nil {
		t.Fatal(err)
	}
	typedOut, err := fn(t.Context(), "ok")
	if err != nil || string(typedOut) != "hello ok" {
		t.Fatalf("typed renderer got %q err=%v", typedOut, err)
	}
	if _, err := views.Renderer[string](eng, "missing"); !errors.Is(err, views.ErrTemplateNotFound) {
		t.Fatalf("expected ErrTemplateNotFound, got %v", err)
	}
	if _, err := views.Renderer[string](nil, "solo.index"); !errors.Is(err, views.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}

	// Concurrent rendering across 32 goroutines.
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for range 32 {
		wg.Go(func() {
			b, e := eng.RenderContext(t.Context(), "alpha.home", "x")
			if e != nil || string(b) != "[view alpha:x]" {
				errs <- errors.New("concurrent render mismatch")
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// Canceled context short-circuits RenderContext.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := eng.RenderContext(ctx, "solo.index", "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestValidationCompileFailuresAndRenderLimit(t *testing.T) {
	baseFS := fstest.MapFS{
		"ok.html":         {Data: []byte(`{{.}}`)},
		"syntax.html":     {Data: []byte(`{{`)},
		"undef.html":      {Data: []byte(`{{template "absent" .}}`)},
		"define.html":     {Data: []byte(`{{define "layout"}}bad{{end}}`)},
		"selflayout.html": {Data: []byte(`{{template "layout" .}}`)},
		"missingkey.html": {Data: []byte(`{{.Missing}}`)},
		"ifbad.html":      {Data: []byte(`{{if true}}{{template "nope" .}}{{end}}`)},
		"rangebad.html":   {Data: []byte(`{{range .}}{{template "nope" .}}{{end}}`)},
		"withbad.html":    {Data: []byte(`{{with .}}{{template "nope" .}}{{end}}`)},
		"elsebad.html":    {Data: []byte(`{{if true}}a{{else}}{{template "nope" .}}{{end}}`)},
	}

	var nilFS fstest.MapFS
	for _, tc := range []struct {
		name string
		cfg  views.Config
		want error
	}{
		{"nil-fs", views.Config{}, views.ErrInvalidConfig},
		{"typed-nil-fs", views.Config{FS: nilFS}, views.ErrInvalidConfig},
		{"neg-max", views.Config{FS: baseFS, MaxRenderBytes: -1}, views.ErrInvalidConfig},
		{"empty-name", views.Config{FS: baseFS, Entries: []views.Entry{{Body: "ok.html"}}}, views.ErrInvalidConfig},
		{"dup-name", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html"}, {Name: "a", Body: "ok.html"}}}, views.ErrInvalidConfig},
		{"bad-body-path", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "../ok.html"}}}, views.ErrInvalidConfig},
		{"bad-layout-path", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html", Layout: `a\b`}}}, views.ErrInvalidConfig},
		{"bad-partial-alias", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html", Partials: map[string]string{" p ": "ok.html"}}}}, views.ErrInvalidConfig},
		{"reserved-partial-layout", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html", Partials: map[string]string{"layout": "ok.html"}}}}, views.ErrInvalidConfig},
		{"reserved-partial-body", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html", Partials: map[string]string{"body": "ok.html"}}}}, views.ErrInvalidConfig},
		{"bad-partial-path", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ok.html", Partials: map[string]string{"p": "../x.html"}}}}, views.ErrInvalidConfig},
		{"missing-file", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "absent.html"}}}, views.ErrTemplateCompile},
		{"syntax-err", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "syntax.html"}}}, views.ErrTemplateCompile},
		{"undef-ref", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "undef.html"}}}, views.ErrTemplateCompile},
		{"extra-define", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "define.html"}}}, views.ErrTemplateCompile},
		{"self-layout", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Layout: "selflayout.html", Body: "ok.html"}}}, views.ErrTemplateCompile},
		{"trial-missing-key", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "missingkey.html", Sample: map[string]string{}}}}, views.ErrTemplateCompile},
		{"if-bad-ref", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "ifbad.html"}}}, views.ErrTemplateCompile},
		{"range-bad-ref", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "rangebad.html"}}}, views.ErrTemplateCompile},
		{"with-bad-ref", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "withbad.html"}}}, views.ErrTemplateCompile},
		{"else-bad-ref", views.Config{FS: baseFS, Entries: []views.Entry{{Name: "a", Body: "elsebad.html"}}}, views.ErrTemplateCompile},
		{"limit-exceeded", views.Config{FS: baseFS, MaxRenderBytes: 4, Entries: []views.Entry{{Name: "a", Body: "ok.html", Sample: "123456"}}}, views.ErrRenderLimitExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := views.New(tc.cfg)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err=%v want %v", err, tc.want)
			}
		})
	}

	if err := (views.Settings{MaxRenderBytes: -1}).Validate(); !errors.Is(err, views.ErrInvalidConfig) {
		t.Fatalf("expected Settings validation error, got %v", err)
	}
	var nilEng *views.Engine
	if nilEng.Has("x") || nilEng.Names() != nil {
		t.Fatal("nil Engine helpers must be safe")
	}
	if _, err := nilEng.Render("x", nil); !errors.Is(err, views.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on nil Engine, got %v", err)
	}

	// Render-time limit exceeded when SkipTrialRender is true.
	eng, err := views.New(views.Config{
		FS:             baseFS,
		MaxRenderBytes: 4,
		Entries:        []views.Entry{{Name: "a", Body: "ok.html", SkipTrialRender: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Render("a", "123456"); !errors.Is(err, views.ErrRenderLimitExceeded) {
		t.Fatalf("expected ErrRenderLimitExceeded, got %v", err)
	}
}

func TestDevReloadOnRender(t *testing.T) {
	dir := t.TempDir()
	pagePath := filepath.Join(dir, "index.html")
	if err := os.WriteFile(pagePath, []byte("v1 {{.}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	eng, err := views.New(views.Config{
		FS:             root.FS(),
		ReloadOnRender: true,
		Entries:        []views.Entry{{Name: "page", Body: "index.html"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := eng.Render("page", "a")
	if err != nil || string(out) != "v1 a" {
		t.Fatalf("v1 got %q err=%v", out, err)
	}
	if err := os.WriteFile(pagePath, []byte("{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Render("page", "a"); !errors.Is(err, views.ErrTemplateCompile) {
		t.Fatalf("expected compile error on broken edit, got %v", err)
	}
	if err := os.WriteFile(pagePath, []byte("v2 {{.}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = eng.Render("page", "b")
	if err != nil || string(out) != "v2 b" {
		t.Fatalf("v2 got %q err=%v", out, err)
	}
}
