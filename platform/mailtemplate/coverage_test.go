package mailtemplate_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

type failingFS struct{ err error }

func (f failingFS) Open(string) (fs.File, error) { return nil, f.err }

func TestEngineCoverageEdgeBranches(t *testing.T) {
	ctx := context.Background()
	var nilReg *mailtemplate.Registry
	if _, ok := nilReg.Layout("x"); ok {
		t.Fatal("expected false")
	}
	if _, ok := nilReg.Definition("x"); ok {
		t.Fatal("expected false")
	}
	if nilReg.ListLayouts() != nil || nilReg.ListDefinitions() != nil {
		t.Fatal("expected nil lists")
	}

	var nilEng *mailtemplate.Engine
	if nilEng.Registry() != nil {
		t.Fatal("expected nil registry")
	}
	if _, err := nilEng.ResolveContent(ctx, "x", "en"); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilEng.ResolveLayoutContent(ctx, "x", "en"); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilEng.Render(ctx, mailtemplate.RenderRequest{Name: "x"}); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilEng.RenderCustom(ctx, mailtemplate.RenderCustomRequest{}); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatal(err)
	}

	// Non-ErrNotExist FS error propagates from ResolveContent and ResolveLayoutContent.
	ioErr := errors.New("disk read failed")
	reg, err := mailtemplate.NewBuilder().
		RegisterLayout(mailtemplate.LayoutDefinition{Name: "l1", VirtualPath: "layouts/l1"}).
		Register(mailtemplate.Definition{
			Name:        "t1",
			Layout:      "l1",
			VirtualPath: "tpls/t1",
		}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	engBadFS, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{Registry: reg, FS: failingFS{err: ioErr}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engBadFS.ResolveContent(ctx, "t1", "en"); !errors.Is(err, ioErr) {
		t.Fatalf("ResolveContent err=%v, want %v", err, ioErr)
	}
	if _, err := engBadFS.ResolveLayoutContent(ctx, "l1", "en"); !errors.Is(err, ioErr) {
		t.Fatalf("ResolveLayoutContent err=%v, want %v", err, ioErr)
	}

	// Empty VFS content with no inline fallback returns ErrNotFound.
	engEmpty, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{Registry: reg, FS: fstest.MapFS{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engEmpty.ResolveContent(ctx, "t1", "en"); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatalf("empty ResolveContent err=%v, want ErrNotFound", err)
	}
	if _, err := engEmpty.ResolveLayoutContent(ctx, "l1", "en"); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatalf("empty ResolveLayoutContent err=%v, want ErrNotFound", err)
	}

	// I18n manager default locale, FormatTime empty layout, map[string]any args, and StrictMissingKey=false.
	vb := vfs.NewBuilder()
	_ = vb.MountLayer("cov", "locales/cov", fstest.MapFS{
		"ja.json": &fstest.MapFile{Data: []byte(`{"hi":"こんにちは {name}","plain":"ようこそ"}`)},
	})
	_ = vb.MountLayer("cov", "mail", fstest.MapFS{
		"cov.subject.txt": &fstest.MapFile{Data: []byte("{{L \"plain\"}} {{.Name}}")},
		"cov.html":        &fstest.MapFile{Data: []byte(`<p>{{L "hi" .Args}} {{LT "cov" "plain"}} {{FormatTime .At ""}} {{upper .Name}} {{lower .Name}} {{trim .Name}} {{default "x" .Opt}}</p>`)},
		"cov.txt":         &fstest.MapFile{Data: []byte(`{{L "hi" .Args}} {{upper .Name}} {{lower .Name}} {{trim .Name}} {{default "x" .Opt}}`)},
	})
	ov := vb.Build()
	i18nMgr, err := i18n.NewManager(ov, "ja", []string{"ja"}, []i18n.Resource{{Name: "cov", VirtualPath: "locales/cov"}})
	if err != nil {
		t.Fatal(err)
	}
	regCov, err := mailtemplate.NewBuilder().
		RegisterLayout(mailtemplate.LayoutDefinition{Name: "ly", DefaultHTML: "<div>{{.Content}}</div>", DefaultText: "{{.Content}}"}).
		Register(mailtemplate.Definition{
			Name: "cov", Layout: "ly", VirtualPath: "mail/cov", I18nResource: "cov",
		}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	strictFalse := false
	engCov, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{
		Registry:         regCov,
		FS:               ov,
		I18n:             i18nMgr,
		StrictMissingKey: &strictFalse,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := engCov.Render(ctx, mailtemplate.RenderRequest{
		Name: "cov",
		Data: map[string]any{
			"Name": " Ali ",
			"Args": map[string]any{"name": "Ali"},
			"At":   time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC),
			"Opt":  nil,
		},
	})
	if err != nil || !strings.Contains(out.HTMLBody, "こんにちは Ali") || !strings.Contains(out.HTMLBody, "2026-12-26T00:00:00Z") {
		t.Fatalf("cov render failed: %+v err=%v", out, err)
	}

	// Render error when rendered subject is empty whitespace and unknown layout.
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "{{trim .S}}", TextBody: "ok", Data: map[string]any{"S": "  "},
	}); !errors.Is(err, mailtemplate.ErrRenderFailed) {
		t.Fatalf("empty rendered subject: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "S", TextBody: "ok", Layout: "missing",
	}); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatalf("missing layout: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "S", HTMLBody: "<p>{{.Big}}</p>", Data: map[string]any{"Big": strings.Repeat("Z", 1<<20)},
	}); !errors.Is(err, mailtemplate.ErrRenderLimitExceeded) {
		t.Fatalf("html limit exceeded: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "S", TextBody: "{{.Big}}", Data: map[string]any{"Big": strings.Repeat("Z", (1<<20)+1)},
	}); !errors.Is(err, mailtemplate.ErrRenderLimitExceeded) {
		t.Fatalf("text limit exceeded: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "S", TextBody: "{{.NoSuchField.Sub}}",
	}); !errors.Is(err, mailtemplate.ErrRenderFailed) {
		t.Fatalf("expected text render failure: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "S", HTMLBody: "<p>{{.NoSuchField.Sub}}</p>",
	}); !errors.Is(err, mailtemplate.ErrRenderFailed) {
		t.Fatalf("expected html render failure: %v", err)
	}
	if _, err := engCov.RenderCustom(ctx, mailtemplate.RenderCustomRequest{
		Subject: "{{.NoSuchField.Sub}}", TextBody: "ok",
	}); !errors.Is(err, mailtemplate.ErrRenderFailed) {
		t.Fatalf("expected subject render failure: %v", err)
	}
	if err := mailtemplate.ValidateTemplateSource(strings.Repeat("s", 300<<10), "ok", "", 0); !errors.Is(err, mailtemplate.ErrTemplateTooLarge) {
		t.Fatalf("default maxTemplateBytes check: %v", err)
	}
	if err := mailtemplate.ValidateTemplateSource("ok", "<p>x</p>", "", 0); err != nil {
		t.Fatal(err)
	}
}
