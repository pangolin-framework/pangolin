package mailtemplate_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

func BenchmarkMailTemplateServiceRender(b *testing.B) {
	reg, err := pmt.NewRegistry(pmt.Definition{
		Name:           "welcome",
		Layout:         pmt.StandardLayoutName,
		DefaultSubject: "Hi {{.Name}}",
		DefaultHTML:    "<p>Hi {{.Name}}</p>",
		DefaultText:    "Hi {{.Name}}",
	})
	if err != nil {
		b.Fatal(err)
	}
	svc, err := mmt.NewService(mmt.Config{
		Registry: reg,
		Store:    mmt.NewMemoryStore(),
		Clock:    clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := bindCtx("t1", "bench")
	req := pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Alice"}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Render(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
