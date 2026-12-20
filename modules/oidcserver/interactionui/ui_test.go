package interactionui_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	rt "github.com/pangolin-framework/pangolin/kernel/runtime"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
)

type portal struct{}

func (*portal) Render(context.Context, ui.View) ([]byte, error) { return []byte("portal"), nil }

type replacement struct{}

func (*replacement) DependsOn() []module.Ref { return []module.Ref{module.Of[ui.Module]()} }

func (*replacement) PostConfigure(b module.RootBuilder) error {
	return b.Services().ReplaceContract(module.Contract[ui.InteractionUI](), func() *portal { return &portal{} }, "host login", module.Singleton())
}

func TestLoginDI(t *testing.T) {
	for _, custom := range []bool{false, true} {
		m := &ui.Module{}
		roots := []any{m}
		if custom {
			roots = append(roots, &replacement{})
		}
		h, e := rt.New(rt.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, []config.Source{{Name: "defaults", Values: map[string]string{"uow.default_timeout": "5s", "uow.cleanup_timeout": "2s", "uow.hook_timeout": "1s", "uow.max_requires_new_depth": "4"}}})
		if e != nil {
			t.Fatal(e)
		}
		if e = rt.StartRoot(t.Context(), h, roots...); e != nil {
			t.Fatal(e)
		}
		data, e := m.UI.Render(t.Context(), ui.View{Step: "login", Action: "/t/a/authorize/abc", Product: "<script>"})
		if e != nil || custom != (string(data) == "portal") || (!custom && (!strings.Contains(string(data), "&lt;script&gt;") || !strings.Contains(string(data), "csrf"))) {
			t.Fatal(string(data), e)
		}
		if e = h.Stop(t.Context()); e != nil {
			t.Fatal(e)
		}
	}
}

func TestOverride(t *testing.T) {
	files := fstest.MapFS{"login.html": {Data: []byte("CUSTOM")}}
	v, e := ui.New(files)
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"login", "consent", "logout", "error"} {
		data, e := v.Render(t.Context(), ui.View{Step: k, Action: "/x", CSRF: "proof"})
		if e != nil || strings.Contains(string(data), "CUSTOM") != (k == "login") || k != "error" && !strings.Contains(string(data), "proof") {
			t.Fatal(k, string(data), e)
		}
	}
	files["login.html"].Data = []byte("{{.Password}}")
	if _, e = ui.New(files); e == nil {
		t.Fatal("unknown template field accepted")
	}
	for _, src := range []string{" ", "{{", `{{define "extra"}}unsafe{{end}}`} {
		files["login.html"].Data = []byte(src)
		if _, err := ui.New(files); err == nil {
			t.Fatal("malformed override accepted")
		}
	}
	for _, view := range []ui.View{{Step: "login", Action: "//other.test"}, {Step: "consent", Action: "/\\evil"}, {Step: "unknown", Action: "/"}} {
		if _, err := v.Render(t.Context(), view); err == nil {
			t.Fatal("untrusted action or step")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.Render(ctx, ui.View{Step: "login", Action: "/"}); err != context.Canceled {
		t.Fatal("cancellation ignored")
	}
}
