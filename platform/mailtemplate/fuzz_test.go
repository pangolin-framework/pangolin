package mailtemplate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/mailtemplate"
)

func FuzzMailTemplateValidateAndRender(f *testing.F) {
	f.Add("Welcome {{.Name}}", "<p>Hello {{.Name}}</p>", "Hello {{.Name}}", "<script>alert(1)</script>")
	f.Add("{{define \"x\"}}bad{{end}}", "<p>x</p>", "x", "alice")
	f.Add("Subject\r\nInject", "<p>{{template \"y\"}}</p>", "x", "bob")
	f.Fuzz(func(t *testing.T, subject, htmlTpl, textTpl, name string) {
		err := mailtemplate.ValidateTemplateSource(subject, htmlTpl, textTpl, 4096)
		if err != nil {
			return
		}
		reg, rErr := mailtemplate.NewRegistry(mailtemplate.Definition{
			Name:           "fuzz",
			DefaultSubject: subject,
			DefaultHTML:    htmlTpl,
			DefaultText:    textTpl,
		})
		if rErr != nil {
			t.Fatal(rErr)
		}
		eng, eErr := mailtemplate.NewEngine(mailtemplate.EngineConfig{
			Registry:        reg,
			MaxRenderBytes:  8192,
			MaxSubjectBytes: 998,
		})
		if eErr != nil {
			t.Fatal(eErr)
		}
		rendered, renErr := eng.Render(context.Background(), mailtemplate.RenderRequest{
			Name: "fuzz",
			Data: map[string]any{"Name": name},
		})
		if renErr == nil && strings.ContainsAny(rendered.Subject, "\r\n\x00") {
			t.Fatalf("CRLF/NUL leaked into rendered subject: %q", rendered.Subject)
		}
	})
}
