// Package interactionui provides optional server-rendered interaction pages.
package interactionui

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

type Provider struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// LogoutError is a fixed classification, never a reflected protocol value.
type LogoutError string

const (
	MissingLogoutHint     LogoutError = "missing_hint"
	InvalidLogoutHint     LogoutError = "invalid_hint"
	InvalidLogoutRedirect LogoutError = "invalid_redirect"
)

// View contains only display data and a single-use form proof.
type View struct {
	LogoutError     LogoutError `json:"logoutError,omitempty"`
	IncludeTenantID bool        `json:"includeTenantID,omitempty"`
	UserInfoClaims  []string    `json:"userInfoClaims,omitempty"`
	Owner           string      `json:"owner,omitempty"`
	Brand           Brand       `json:"brand"`
	Style           string      `json:"-"`
	RedirectHost    string      `json:"redirectHost,omitempty"`
	Resource        string      `json:"resource,omitempty"`
	Account         string      `json:"account,omitempty"`
	ShowPassword    bool        `json:"showPassword,omitempty"`
	Providers       []Provider  `json:"providers,omitempty"`
	Step            string      `json:"step"`
	Product         string      `json:"product"`
	Client          string      `json:"client,omitempty"`
	Scopes          string      `json:"scopes,omitempty"`
	Action          string      `json:"action"`
	CSRF            string      `json:"csrf"`
}

type InteractionUI interface {
	Render(context.Context, View) ([]byte, error)
}

// Module exports the contract. Resolve it after the host seals its providers.
type Module struct {
	Overrides fs.FS
	UI        InteractionUI
}

func (m *Module) Configure(b module.RootBuilder) error {
	return module.AddAndExportSingleton[InteractionUI](b.Services(), func() (*Pages, error) { return New(m.Overrides) })
}

func (m *Module) Start(ctx context.Context, r module.Runtime) error {
	var err error
	m.UI, err = module.Resolve[InteractionUI](ctx, r.Services())
	return err
}

//go:embed templates/*.html
var pages embed.FS

type Pages struct{ steps map[string]*template.Template }

// New accepts trusted template overrides. Only the step body can be replaced.
func New(overrides fs.FS) (*Pages, error) {
	base, e := fs.Sub(pages, "templates")
	if e != nil {
		return nil, e
	}
	return newPages(base, overrides)
}

func newPages(base, overrides fs.FS) (*Pages, error) {
	frame, e := fs.ReadFile(base, "frame.html")
	if e != nil {
		return nil, e
	}
	b := vfs.NewBuilder()
	if e = b.Mount("", base); e != nil {
		return nil, e
	}
	if overrides != nil {
		if e = b.Mount("", overrides); e != nil {
			return nil, e
		}
	}
	files := b.Build()
	p := &Pages{steps: make(map[string]*template.Template)}
	for _, name := range []string{"login", "mfa", "consent", "logout", "error", "signed-out"} {
		src, e := fs.ReadFile(files, name+".html")
		if e != nil {
			return nil, e
		}
		body, e := template.New("body").Option("missingkey=error").Parse(string(src))
		if e != nil {
			return nil, e
		}
		if len(body.Templates()) != 1 || strings.TrimSpace(string(src)) == "" {
			return nil, errors.New("invalid interaction template")
		}
		t, e := body.New("frame").Parse(string(frame))
		if e != nil {
			return nil, e
		}
		var buf bytes.Buffer
		if e = t.Execute(&buf, View{Step: name, Action: "/test"}); e != nil {
			return nil, e
		}
		p.steps[name] = t
	}
	return p, nil
}

func (p *Pages) Render(ctx context.Context, v View) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	t := p.steps[v.Step]
	if t == nil || !strings.HasPrefix(v.Action, "/") || strings.HasPrefix(v.Action, "//") || strings.ContainsAny(v.Action, "\\\r\n") {
		return nil, errors.New("invalid interaction view")
	}
	var b bytes.Buffer
	if e := t.Execute(&b, v); e != nil {
		return nil, e
	}
	return b.Bytes(), nil
}
