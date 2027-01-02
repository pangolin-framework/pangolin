package mailtemplate_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

func BenchmarkMailTemplateRender(b *testing.B) {
	reg, err := mailtemplate.NewRegistry(mailtemplate.Definition{
		Name:           "welcome",
		Layout:         mailtemplate.StandardLayoutName,
		DefaultSubject: "Welcome {{.Name}}",
		DefaultHTML:    "<h1>Hello {{.Name}}</h1><p>Joined on {{FormatTime .At \"2006-01-02\"}}.</p>",
		DefaultText:    "Hello {{.Name}}, joined on {{FormatTime .At \"2006-01-02\"}}.",
	})
	if err != nil {
		b.Fatal(err)
	}
	eng, err := mailtemplate.NewEngine(mailtemplate.EngineConfig{Registry: reg})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	req := mailtemplate.RenderRequest{
		Name: "welcome",
		Data: map[string]any{"Name": "Alice", "At": time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := eng.Render(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
