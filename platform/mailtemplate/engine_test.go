package mailtemplate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

type stubProvider struct {
	tpls    map[string]mailtemplate.Content
	layouts map[string]mailtemplate.Content
	err     error
}

func (s *stubProvider) ResolveTemplate(_ context.Context, name, locale string) (mailtemplate.Content, bool, error) {
	if s.err != nil {
		return mailtemplate.Content{}, false, s.err
	}
	c, ok := s.tpls[name+"|"+locale]
	return c, ok, nil
}

func (s *stubProvider) ResolveLayout(_ context.Context, name, locale string) (mailtemplate.Content, bool, error) {
	if s.err != nil {
		return mailtemplate.Content{}, false, s.err
	}
	c, ok := s.layouts[name+"|"+locale]
	return c, ok, nil
}

func TestRegistryValidationAndResolutionPrecedence(t *testing.T) {
	// Invalid names, unknown layout, duplicate, empty content.
	badBuilders := []*mailtemplate.Builder{
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "../evil", DefaultSubject: "s", DefaultText: "t"}),
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "a..b", DefaultSubject: "s", DefaultText: "t"}),
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "no_content"}),
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "bad_path", VirtualPath: "../x"}),
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "bad_layout", Layout: "missing", DefaultSubject: "s", DefaultText: "t"}),
		mailtemplate.NewBuilder().Register(mailtemplate.Definition{Name: "dup", DefaultSubject: "s", DefaultText: "t"}).Register(mailtemplate.Definition{Name: "dup", DefaultSubject: "s", DefaultText: "t"}),
		mailtemplate.NewBuilder().RegisterLayout(mailtemplate.LayoutDefinition{Name: "bad/name", DefaultText: "{{.Content}}"}),
		mailtemplate.NewBuilder().RegisterLayout(mailtemplate.LayoutDefinition{Name: "empty_layout"}),
		mailtemplate.NewBuilder().RegisterLayout(mailtemplate.LayoutDefinition{Name: "bad_vpath", VirtualPath: "/abs"}),
		mailtemplate.NewBuilder().RegisterLayout(mailtemplate.LayoutDefinition{Name: "dl", DefaultText: "{{.Content}}"}).RegisterLayout(mailtemplate.LayoutDefinition{Name: "dl", DefaultText: "{{.Content}}"}),
	}
	for i, b := range badBuilders {
		if _, err := b.Build(); !errors.Is(err, mailtemplate.ErrInvalid) {
			t.Fatalf("badBuilders[%d] = %v, want ErrInvalid", i, err)
		}
	}

	// WithoutStandardLayout removes standard.layout.
	regNoStd, err := mailtemplate.NewBuilder().
		WithoutStandardLayout().
		Register(mailtemplate.Definition{Name: "plain", DefaultSubject: "S", DefaultText: "T"}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := regNoStd.Layout(mailtemplate.StandardLayoutName); ok {
		t.Fatal("expected standard.layout absent")
	}

	// Full stack: inline -> VFS -> provider override, with i18n & timezone.
	vb := vfs.NewBuilder()
	if err := vb.MountLayer("test", "locales/mail", fstest.MapFS{
		"en.json":      &fstest.MapFile{Data: []byte(`{"greeting":"Hello {name}"}`)},
		"zh-Hant.json": &fstest.MapFile{Data: []byte(`{"greeting":"你好 {name}"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := vb.MountLayer("test", "mail/templates", fstest.MapFS{
		"welcome.subject.txt":       &fstest.MapFile{Data: []byte("Welcome {{.Name}}")},
		"welcome.html":              &fstest.MapFile{Data: []byte("<p>{{L \"greeting\" \"name\" .Name}}</p>")},
		"welcome.txt":               &fstest.MapFile{Data: []byte("{{L \"greeting\" \"name\" .Name}} at {{FormatTime .At \"2006-01-02 15:04\"}}")},
		"welcome.zh-Hant.html":      &fstest.MapFile{Data: []byte("<p>歡迎 {{.Name}}</p>")},
		"welcome.zh-Hant.subject.txt": &fstest.MapFile{Data: []byte("歡迎 {{.Name}}")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := vb.MountLayer("test", "mail/layouts", fstest.MapFS{
		"corp.html": &fstest.MapFile{Data: []byte("<div><h1>{{.Subject}}</h1>{{.Content}}<footer>{{.Locale}}</footer></div>")},
		"corp.txt":  &fstest.MapFile{Data: []byte("=== {{.Subject}} ===\n{{.Content}}")},
	}); err != nil {
		t.Fatal(err)
	}
	overlay := vb.Build()

	i18nMgr, err := i18n.NewManager(overlay, "en", []string{"en", "zh-Hant"}, []i18n.Resource{
		{Name: "mail", VirtualPath: "locales/mail"},
	})
	if err != nil {
		t.Fatal(err)
	}

	reg, err := mailtemplate.NewBuilder().
		RegisterLayout(mailtemplate.LayoutDefinition{Name: "corp", VirtualPath: "mail/layouts/corp", DefaultLocale: "en"}).
		Register(mailtemplate.Definition{
			Name:              "welcome",
			DisplayName:       "Welcome",
			Layout:            mailtemplate.StandardLayoutName,
			VirtualPath:       "mail/templates/welcome",
			I18nResource:      "mail",
			DefaultLocale:     "en",
			DefaultSubject:    "Fallback",
			DefaultText:       "Fallback {{.Name}}",
			RequiredVariables: []string{"Name"},
			SampleData:        map[string]any{"Name": "Alice", "Meta": map[string]any{"a": 1}},
		}).
		Register(mailtemplate.Definition{
			Name:           "inline_only",
			Layout:         mailtemplate.StandardLayoutName,
			DefaultSubject: "Inline {{upper .Name}}",
			DefaultHTML:    "<p>{{lower .Name}} {{default \"guest\" .Nick}}</p>",
			DefaultText:    "{{trim .Name}}",
		}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.ListDefinitions()) != 2 || len(reg.ListLayouts()) != 2 {
		t.Fatalf("unexpected registry counts: defs=%d layouts=%d", len(reg.ListDefinitions()), len(reg.ListLayouts()))
	}

	// Verify defensive copy on Definition().
	dCopy, ok := reg.Definition("welcome")
	if !ok {
		t.Fatal("missing welcome")
	}
	dCopy.RequiredVariables[0] = "MUTATED"
	dCopy.SampleData["Meta"].(map[string]any)["a"] = 999
	dAgain, _ := reg.Definition("welcome")
	if dAgain.RequiredVariables[0] != "Name" || dAgain.SampleData["Meta"].(map[string]any)["a"] != 1 {
		t.Fatalf("Registry leaked mutable slices/maps: %+v", dAgain)
	}

	prov := &stubProvider{
		tpls: map[string]mailtemplate.Content{
			"welcome|fr": {Subject: "Bonjour {{.Name}}", HTMLBody: "<p>Salut {{.Name}}</p>", TextBody: "Salut {{.Name}}"},
		},
		layouts: map[string]mailtemplate.Content{
			"corp|fr": {HTMLBody: "<section>{{.Content}}</section>", TextBody: "[FR] {{.Content}}"},
		},
	}

	eng, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:      reg,
		FS:            overlay,
		I18n:          i18nMgr,
		Providers:     []mailtemplate.ContentProvider{prov},
		DefaultLocale: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if eng.Registry() != reg {
		t.Fatal("Registry mismatch")
	}

	taipei, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC) // 2026-12-26 00:00 in Asia/Taipei
	ctx := context.Background()

	// VFS zh-Hant with XSS payload must auto-escape HTML while keeping layout wrapping and timezone formatting.
	rendered, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name:     "welcome",
		Locale:   "zh-Hant-TW",
		Timezone: taipei,
		Data:     map[string]any{"Name": "<script>alert(1)</script>", "At": ts},
	})
	if err != nil {
		t.Fatalf("Render zh-Hant-TW: %v", err)
	}
	if rendered.Source != mailtemplate.SourceVFS || rendered.LayoutSource != mailtemplate.SourceInline {
		t.Fatalf("unexpected sources: %+v", rendered)
	}
	if strings.Contains(rendered.HTMLBody, "<script>") || !strings.Contains(rendered.HTMLBody, "&lt;script&gt;") || !strings.Contains(rendered.HTMLBody, "<!DOCTYPE html>") {
		t.Fatalf("HTML XSS escape or layout wrap failed: %s", rendered.HTMLBody)
	}
	if !strings.Contains(rendered.TextBody, "2026-12-26 00:00") {
		t.Fatalf("expected Asia/Taipei formatted time, got: %s", rendered.TextBody)
	}
	msg := rendered.ToMessage(mail.Message{From: "a@example.com", To: []string{"b@example.com"}})
	if msg.Subject != rendered.Subject || msg.HTMLBody != rendered.HTMLBody || msg.TextBody != rendered.TextBody {
		t.Fatal("ToMessage did not copy rendered fields")
	}

	// Provider override wins over VFS, custom layout override applies, and "-" disables layout.
	over, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name:   "welcome",
		Locale: "fr",
		Layout: "corp",
		Data:   map[string]any{"Name": "Luc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if over.Source != mailtemplate.SourceOverride || over.LayoutSource != mailtemplate.SourceOverride || !strings.Contains(over.HTMLBody, "<section>") || !strings.Contains(over.TextBody, "[FR]") {
		t.Fatalf("unexpected override render: %+v", over)
	}

	noLayout, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name:   "inline_only",
		Layout: "-",
		Data:   map[string]any{"Name": " Alice ", "Nick": ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if noLayout.Source != mailtemplate.SourceInline || noLayout.Layout != "" || strings.Contains(noLayout.HTMLBody, "<!DOCTYPE html>") || !strings.Contains(noLayout.HTMLBody, "guest") || noLayout.TextBody != "Alice" {
		t.Fatalf("unexpected inline/no-layout render: %+v", noLayout)
	}

	// RenderCustom preview.
	custom, err := eng.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject:      "Draft {{.Name}}",
		HTMLBody:     "<p>{{LT \"mail\" \"greeting\" \"name\" .Name}}</p>",
		TextBody:     "{{.Name}}",
		Locale:       "en",
		Layout:       "corp",
		I18nResource: "mail",
		Data:         map[string]any{"Name": "Bob"},
	})
	if err != nil || !strings.Contains(custom.HTMLBody, "Hello Bob") || !strings.Contains(custom.HTMLBody, "<h1>Draft Bob</h1>") {
		t.Fatalf("RenderCustom failed: %+v err=%v", custom, err)
	}

	// Context locale fallback.
	ctxZh := i18n.WithLocale(ctx, "zh-Hant")
	fromCtx, err := eng.Render(ctxZh, mailtemplate.RenderRequest{
		Name: "welcome",
		Data: map[string]any{"Name": "Ctx", "At": ts},
	})
	if err != nil || !strings.Contains(fromCtx.Subject, "歡迎") {
		t.Fatalf("context locale fallback failed: %+v err=%v", fromCtx, err)
	}
}

func TestAdversarialSafetyLimitsAndErrors(t *testing.T) {
	reg, err := mailtemplate.NewRegistry(mailtemplate.Definition{
		Name:           "simple",
		Layout:         mailtemplate.StandardLayoutName,
		DefaultSubject: "{{.Sub}}",
		DefaultHTML:    "<p>{{.Body}}</p>",
		DefaultText:    "{{.Body}}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{}); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{Registry: reg, MaxRenderBytes: -1}); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}

	eng, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:         reg,
		MaxRenderBytes:   1024,
		MaxSubjectBytes:  64,
		MaxTemplateBytes: 2048,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Unsafe directives rejected.
	for i, bad := range [][3]string{
		{`{{define "x"}}hi{{end}}sub`, "<p>ok</p>", "ok"},
		{`sub`, `{{template "other" .}}`, "ok"},
		{`sub`, `{{if true}}{{template "other" .}}{{end}}`, "ok"},
		{`sub`, `{{range .}}{{template "other" .}}{{end}}`, "ok"},
		{`sub`, `{{with .}}{{template "other" .}}{{end}}`, "ok"},
		{`sub`, `<p>ok</p>`, `{{block "b" .}}x{{end}}`},
		{`{{template "s" .}}`, "<p>ok</p>", "ok"},
	} {
		if err := mailtemplate.ValidateTemplateSource(bad[0], bad[1], bad[2], 1024); !errors.Is(err, mailtemplate.ErrUnsafeTemplate) {
			t.Fatalf("unsafe case %d: got %v, want ErrUnsafeTemplate", i, err)
		}
	}
	if err := mailtemplate.ValidateLayoutSource(`{{define "x"}}a{{end}}<div></div>`, "", 1024); !errors.Is(err, mailtemplate.ErrUnsafeTemplate) {
		t.Fatalf("unsafe layout html: got %v", err)
	}
	if err := mailtemplate.ValidateLayoutSource("", `{{template "x"}}`, 1024); !errors.Is(err, mailtemplate.ErrUnsafeTemplate) {
		t.Fatalf("unsafe layout text: got %v", err)
	}
	// Oversized template source rejected.
	if err := mailtemplate.ValidateTemplateSource("s", strings.Repeat("a", 100), "", 50); !errors.Is(err, mailtemplate.ErrTemplateTooLarge) {
		t.Fatalf("oversized source: got %v", err)
	}
	if err := mailtemplate.ValidateLayoutSource(strings.Repeat("a", 100), "", 50); !errors.Is(err, mailtemplate.ErrTemplateTooLarge) {
		t.Fatalf("oversized layout: got %v", err)
	}
	// Compile errors.
	if err := mailtemplate.ValidateTemplateSource("{{.Bad", "x", "", 1024); !errors.Is(err, mailtemplate.ErrCompileFailed) {
		t.Fatalf("subject compile: got %v", err)
	}
	if err := mailtemplate.ValidateTemplateSource("ok", "{{.Bad", "", 1024); !errors.Is(err, mailtemplate.ErrCompileFailed) {
		t.Fatalf("html compile: got %v", err)
	}
	if err := mailtemplate.ValidateTemplateSource("ok", "", "{{.Bad", 1024); !errors.Is(err, mailtemplate.ErrCompileFailed) {
		t.Fatalf("text compile: got %v", err)
	}
	if err := mailtemplate.ValidateLayoutSource("{{.Bad", "", 1024); !errors.Is(err, mailtemplate.ErrCompileFailed) {
		t.Fatalf("layout html compile: got %v", err)
	}
	if err := mailtemplate.ValidateLayoutSource("", "{{.Bad", 1024); !errors.Is(err, mailtemplate.ErrCompileFailed) {
		t.Fatalf("layout text compile: got %v", err)
	}
	// Missing subject / body.
	if err := mailtemplate.ValidateTemplateSource(" ", "x", "", 1024); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mailtemplate.ValidateTemplateSource("s", " ", " ", 1024); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mailtemplate.ValidateLayoutSource(" ", " ", 1024); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}

	// CRLF injection in rendered subject.
	if _, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name: "simple",
		Data: map[string]any{"Sub": "hi\r\nBcc: evil@x.com", "Body": "ok"},
	}); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Fatalf("CRLF subject: got %v, want ErrHeaderInjection", err)
	}
	// Render limit exceeded.
	if _, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name: "simple",
		Data: map[string]any{"Sub": "ok", "Body": strings.Repeat("A", 2048)},
	}); !errors.Is(err, mailtemplate.ErrRenderLimitExceeded) {
		t.Fatalf("render limit: got %v, want ErrRenderLimitExceeded", err)
	}
	// Missing key rejected by default.
	if _, err := eng.Render(ctx, mailtemplate.RenderRequest{
		Name: "simple",
		Data: map[string]any{"Sub": "ok"},
	}); !errors.Is(err, mailtemplate.ErrRenderFailed) {
		t.Fatalf("missing key: got %v, want ErrRenderFailed", err)
	}
	// Unknown template / layout / cancelled context.
	if _, err := eng.Render(ctx, mailtemplate.RenderRequest{Name: "nope"}); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := eng.ResolveLayoutContent(ctx, "nope", "en"); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := eng.Render(cctx, mailtemplate.RenderRequest{Name: "simple"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := eng.RenderCustom(cctx, mailtemplate.RenderCustomRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// Provider error propagates.
	provErr := errors.New("boom")
	engErr, _ := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:  reg,
		Providers: []mailtemplate.ContentProvider{&stubProvider{err: provErr}},
	})
	if _, err := engErr.ResolveContent(ctx, "simple", "en"); !errors.Is(err, provErr) {
		t.Fatalf("expected provider error, got %v", err)
	}
	if _, err := engErr.ResolveLayoutContent(ctx, mailtemplate.StandardLayoutName, "en"); !errors.Is(err, provErr) {
		t.Fatalf("expected layout provider error, got %v", err)
	}
}
