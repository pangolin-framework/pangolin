package mailtemplate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	htmltpl "html/template"
	"io/fs"
	"slices"
	"strings"
	texttpl "text/template"
	"time"

	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/mail"
)

// EngineConfig configures NewEngine.
type EngineConfig struct {
	Registry         *Registry
	FS               fs.FS
	I18n             *i18n.Manager
	Providers        []ContentProvider
	DefaultLocale    string
	MaxRenderBytes   int64
	MaxSubjectBytes  int
	MaxTemplateBytes int64
	StrictMissingKey *bool
}

// Engine resolves localized mail templates and layouts (Provider overrides ->
// VFS -> inline defaults) and safely renders Subject, HTML (auto-escaped), and
// Text parts within bounded buffers.
type Engine struct {
	registry         *Registry
	fsys             fs.FS
	i18n             *i18n.Manager
	providers        []ContentProvider
	defaultLocale    string
	maxRenderBytes   int64
	maxSubjectBytes  int
	maxTemplateBytes int64
	strictMissingKey bool
}

// NewEngine constructs an Engine from cfg.
func NewEngine(cfg EngineConfig) (*Engine, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("%w: registry is required", ErrInvalid)
	}
	if cfg.MaxRenderBytes < 0 || cfg.MaxSubjectBytes < 0 || cfg.MaxTemplateBytes < 0 {
		return nil, fmt.Errorf("%w: limits must not be negative", ErrInvalid)
	}
	defLoc := i18n.NormalizeLocale(cfg.DefaultLocale)
	if defLoc == "" {
		if cfg.I18n != nil {
			defLoc = cfg.I18n.DefaultLocale()
		} else {
			defLoc = "en"
		}
	}
	maxRender := cfg.MaxRenderBytes
	if maxRender == 0 {
		maxRender = DefaultMaxRenderBytes
	}
	maxSubject := cfg.MaxSubjectBytes
	if maxSubject == 0 {
		maxSubject = DefaultMaxSubjectBytes
	}
	maxTpl := cfg.MaxTemplateBytes
	if maxTpl == 0 {
		maxTpl = DefaultMaxTemplateBytes
	}
	strict := true
	if cfg.StrictMissingKey != nil {
		strict = *cfg.StrictMissingKey
	}
	var providers []ContentProvider
	for _, p := range cfg.Providers {
		if p != nil {
			providers = append(providers, p)
		}
	}
	return &Engine{
		registry:         cfg.Registry,
		fsys:             cfg.FS,
		i18n:             cfg.I18n,
		providers:        providers,
		defaultLocale:    defLoc,
		maxRenderBytes:   maxRender,
		maxSubjectBytes:  maxSubject,
		maxTemplateBytes: maxTpl,
		strictMissingKey: strict,
	}, nil
}

// Registry returns the immutable Registry owned by this Engine.
func (e *Engine) Registry() *Registry {
	if e == nil {
		return nil
	}
	return e.registry
}

func (e *Engine) effectiveLocale(ctx context.Context, reqLocale, defLocale string) string {
	if l := i18n.NormalizeLocale(reqLocale); l != "" {
		return l
	}
	if ctx != nil {
		if l, ok := i18n.LocaleFromContext(ctx); ok && l != "" {
			return l
		}
	}
	if l := i18n.NormalizeLocale(defLocale); l != "" {
		return l
	}
	return e.defaultLocale
}

func (e *Engine) localeChain(locale, defLocale string) []string {
	baseDef := i18n.NormalizeLocale(defLocale)
	if baseDef == "" {
		baseDef = e.defaultLocale
	}
	chain := i18n.FallbackChain(locale, baseDef)
	if !slices.Contains(chain, e.defaultLocale) {
		chain = append(chain, e.defaultLocale)
	}
	return chain
}

func (e *Engine) readVFSLocalized(basePath, ext string, chain []string) (string, string, bool, error) {
	if e.fsys == nil || basePath == "" {
		return "", "", false, nil
	}
	for _, loc := range chain {
		p := basePath + "." + loc + ext
		b, err := fs.ReadFile(e.fsys, p)
		if err == nil {
			return string(b), loc, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", false, err
		}
	}
	p := basePath + ext
	b, err := fs.ReadFile(e.fsys, p)
	if err == nil {
		return string(b), "", true, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", "", false, err
	}
	return "", "", false, nil
}

// ResolveContent resolves the effective template content across ContentProviders,
// VFS (per-part BCP-47 fallback), and inline defaults.
func (e *Engine) ResolveContent(ctx context.Context, name, locale string) (Content, error) {
	if e == nil || ctx == nil {
		return Content{}, ErrInvalid
	}
	def, ok := e.registry.Definition(name)
	if !ok {
		return Content{}, fmt.Errorf("%w: template %q", ErrNotFound, name)
	}
	effLoc := e.effectiveLocale(ctx, locale, def.DefaultLocale)
	chain := e.localeChain(effLoc, def.DefaultLocale)

	for _, prov := range e.providers {
		for _, loc := range chain {
			c, found, err := prov.ResolveTemplate(ctx, def.Name, loc)
			if err != nil {
				return Content{}, err
			}
			if found {
				c.Source = SourceOverride
				if c.Locale == "" {
					c.Locale = loc
				}
				return c, nil
			}
		}
	}

	var out Content
	out.Locale = effLoc
	var foundVFS bool
	if def.VirtualPath != "" {
		if s, _, ok, err := e.readVFSLocalized(def.VirtualPath, ".subject.txt", chain); err != nil {
			return Content{}, err
		} else if ok {
			out.Subject = strings.TrimSpace(s)
			foundVFS = true
		}
		if h, _, ok, err := e.readVFSLocalized(def.VirtualPath, ".html", chain); err != nil {
			return Content{}, err
		} else if ok {
			out.HTMLBody = h
			foundVFS = true
		}
		if t, _, ok, err := e.readVFSLocalized(def.VirtualPath, ".txt", chain); err != nil {
			return Content{}, err
		} else if ok {
			out.TextBody = t
			foundVFS = true
		}
	}

	if out.Subject == "" {
		out.Subject = def.DefaultSubject
	}
	if out.HTMLBody == "" {
		out.HTMLBody = def.DefaultHTML
	}
	if out.TextBody == "" {
		out.TextBody = def.DefaultText
	}
	if out.Subject == "" && out.HTMLBody == "" && out.TextBody == "" {
		return Content{}, fmt.Errorf("%w: no content for template %q", ErrNotFound, name)
	}
	if foundVFS {
		out.Source = SourceVFS
	} else {
		out.Source = SourceInline
	}
	return out, nil
}

// ResolveLayoutContent resolves the effective layout content across
// ContentProviders, VFS, and inline defaults.
func (e *Engine) ResolveLayoutContent(ctx context.Context, name, locale string) (Content, error) {
	if e == nil || ctx == nil {
		return Content{}, ErrInvalid
	}
	layout, ok := e.registry.Layout(name)
	if !ok {
		return Content{}, fmt.Errorf("%w: layout %q", ErrNotFound, name)
	}
	effLoc := e.effectiveLocale(ctx, locale, layout.DefaultLocale)
	chain := e.localeChain(effLoc, layout.DefaultLocale)

	for _, prov := range e.providers {
		for _, loc := range chain {
			c, found, err := prov.ResolveLayout(ctx, layout.Name, loc)
			if err != nil {
				return Content{}, err
			}
			if found {
				c.Source = SourceOverride
				if c.Locale == "" {
					c.Locale = loc
				}
				return c, nil
			}
		}
	}

	var out Content
	out.Locale = effLoc
	var foundVFS bool
	if layout.VirtualPath != "" {
		if h, _, ok, err := e.readVFSLocalized(layout.VirtualPath, ".html", chain); err != nil {
			return Content{}, err
		} else if ok {
			out.HTMLBody = h
			foundVFS = true
		}
		if t, _, ok, err := e.readVFSLocalized(layout.VirtualPath, ".txt", chain); err != nil {
			return Content{}, err
		} else if ok {
			out.TextBody = t
			foundVFS = true
		}
	}
	if out.HTMLBody == "" {
		out.HTMLBody = layout.DefaultHTML
	}
	if out.TextBody == "" {
		out.TextBody = layout.DefaultText
	}
	if out.HTMLBody == "" && out.TextBody == "" {
		return Content{}, fmt.Errorf("%w: no content for layout %q", ErrNotFound, name)
	}
	if foundVFS {
		out.Source = SourceVFS
	} else {
		out.Source = SourceInline
	}
	return out, nil
}

// Render resolves and renders a registered mail template with optional layout wrapping.
func (e *Engine) Render(ctx context.Context, req RenderRequest) (RenderedMail, error) {
	if e == nil || ctx == nil {
		return RenderedMail{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return RenderedMail{}, err
	}
	def, ok := e.registry.Definition(req.Name)
	if !ok {
		return RenderedMail{}, fmt.Errorf("%w: template %q", ErrNotFound, req.Name)
	}
	content, err := e.ResolveContent(ctx, req.Name, req.Locale)
	if err != nil {
		return RenderedMail{}, err
	}
	layoutName := def.Layout
	if req.Layout == "-" {
		layoutName = ""
	} else if strings.TrimSpace(req.Layout) != "" {
		layoutName = strings.TrimSpace(req.Layout)
	}
	return e.renderResolved(ctx, content, layoutName, def.I18nResource, req.Data, req.Timezone)
}

// RenderCustom validates and renders unsaved draft content (for preview or test-send).
func (e *Engine) RenderCustom(ctx context.Context, req RenderCustomRequest) (RenderedMail, error) {
	if e == nil || ctx == nil {
		return RenderedMail{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return RenderedMail{}, err
	}
	effLoc := e.effectiveLocale(ctx, req.Locale, e.defaultLocale)
	content := Content{
		Subject:  req.Subject,
		HTMLBody: req.HTMLBody,
		TextBody: req.TextBody,
		Locale:   effLoc,
		Source:   SourceOverride,
	}
	layoutName := strings.TrimSpace(req.Layout)
	if layoutName == "-" {
		layoutName = ""
	}
	return e.renderResolved(ctx, content, layoutName, strings.TrimSpace(req.I18nResource), req.Data, req.Timezone)
}

func (e *Engine) renderResolved(ctx context.Context, content Content, layoutName, i18nResource string, data map[string]any, tz *time.Location) (RenderedMail, error) {
	if err := ValidateTemplateSource(content.Subject, content.HTMLBody, content.TextBody, e.maxTemplateBytes); err != nil {
		return RenderedMail{}, err
	}
	locCtx := i18n.WithLocale(ctx, content.Locale)
	if tz != nil {
		locCtx = i18n.WithTimezone(locCtx, tz)
	}
	activeTZ := i18n.TimezoneFromContext(locCtx)

	textFuncs := e.boundTextFuncs(locCtx, i18nResource, activeTZ)
	htmlFuncs := e.boundHTMLFuncs(locCtx, i18nResource, activeTZ)

	missingOpt := "missingkey=zero"
	if e.strictMissingKey {
		missingOpt = "missingkey=error"
	}

	subject, err := execTextBounded("subject", content.Subject, data, textFuncs, missingOpt, int64(e.maxSubjectBytes))
	if err != nil {
		return RenderedMail{}, err
	}
	if strings.ContainsAny(subject, "\r\n\x00") {
		return RenderedMail{}, mail.ErrHeaderInjection
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return RenderedMail{}, fmt.Errorf("%w: rendered subject is empty", ErrRenderFailed)
	}

	var bodyHTML, bodyText string
	if content.HTMLBody != "" {
		bodyHTML, err = execHTMLBounded("html", content.HTMLBody, data, htmlFuncs, missingOpt, e.maxRenderBytes)
		if err != nil {
			return RenderedMail{}, err
		}
	}
	if content.TextBody != "" {
		bodyText, err = execTextBounded("text", content.TextBody, data, textFuncs, missingOpt, e.maxRenderBytes)
		if err != nil {
			return RenderedMail{}, err
		}
	}

	res := RenderedMail{
		Subject:  subject,
		HTMLBody: bodyHTML,
		TextBody: bodyText,
		Locale:   content.Locale,
		Source:   content.Source,
	}

	if layoutName != "" {
		lc, err := e.ResolveLayoutContent(ctx, layoutName, content.Locale)
		if err != nil {
			return RenderedMail{}, err
		}
		if err := ValidateLayoutSource(lc.HTMLBody, lc.TextBody, e.maxTemplateBytes); err != nil {
			return RenderedMail{}, err
		}
		res.Layout = layoutName
		res.LayoutSource = lc.Source

		if bodyHTML != "" && lc.HTMLBody != "" {
			layoutData := struct {
				Subject string
				Content htmltpl.HTML
				Data    map[string]any
				Locale  string
			}{
				Subject: subject,
				Content: htmltpl.HTML(bodyHTML), // bodyHTML was already auto-escaped by html/template
				Data:    data,
				Locale:  content.Locale,
			}
			wrapped, err := execHTMLBounded("layout_html", lc.HTMLBody, layoutData, htmlFuncs, missingOpt, e.maxRenderBytes)
			if err != nil {
				return RenderedMail{}, err
			}
			res.HTMLBody = wrapped
		}
		if bodyText != "" && lc.TextBody != "" {
			layoutData := struct {
				Subject string
				Content string
				Data    map[string]any
				Locale  string
			}{
				Subject: subject,
				Content: bodyText,
				Data:    data,
				Locale:  content.Locale,
			}
			wrapped, err := execTextBounded("layout_text", lc.TextBody, layoutData, textFuncs, missingOpt, e.maxRenderBytes)
			if err != nil {
				return RenderedMail{}, err
			}
			res.TextBody = wrapped
		}
	}

	return res, nil
}

func (e *Engine) localize(ctx context.Context, resource, key string, args []any) string {
	if e.i18n == nil || resource == "" || key == "" {
		return key
	}
	var m map[string]any
	if len(args) == 1 {
		if cast, ok := args[0].(map[string]any); ok {
			m = cast
		}
	} else if len(args) >= 2 && len(args)%2 == 0 {
		m = make(map[string]any, len(args)/2)
		for i := 0; i < len(args); i += 2 {
			if k, ok := args[i].(string); ok {
				m[k] = args[i+1]
			}
		}
	}
	if m != nil {
		return e.i18n.T(ctx, resource, key, m)
	}
	return e.i18n.T(ctx, resource, key)
}

func (e *Engine) boundTextFuncs(ctx context.Context, defaultResource string, tz *time.Location) texttpl.FuncMap {
	return texttpl.FuncMap{
		"L":  func(key string, args ...any) string { return e.localize(ctx, defaultResource, key, args) },
		"LT": func(res, key string, args ...any) string { return e.localize(ctx, res, key, args) },
		"FormatTime": func(t time.Time, layout string) string {
			if layout == "" {
				layout = time.RFC3339
			}
			return t.In(tz).Format(layout)
		},
		"upper":   strings.ToUpper,
		"lower":   strings.ToLower,
		"trim":    strings.TrimSpace,
		"default": defaultValue,
	}
}

func (e *Engine) boundHTMLFuncs(ctx context.Context, defaultResource string, tz *time.Location) htmltpl.FuncMap {
	return htmltpl.FuncMap{
		"L":  func(key string, args ...any) string { return e.localize(ctx, defaultResource, key, args) },
		"LT": func(res, key string, args ...any) string { return e.localize(ctx, res, key, args) },
		"FormatTime": func(t time.Time, layout string) string {
			if layout == "" {
				layout = time.RFC3339
			}
			return t.In(tz).Format(layout)
		},
		"upper":   strings.ToUpper,
		"lower":   strings.ToLower,
		"trim":    strings.TrimSpace,
		"default": defaultValue,
	}
}

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int64
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if int64(b.buf.Len())+int64(len(p)) > b.limit {
		return 0, ErrRenderLimitExceeded
	}
	return b.buf.Write(p)
}

func execTextBounded(name, src string, data any, funcs texttpl.FuncMap, missingOpt string, limit int64) (out string, err error) {
	defer func() {
		if recover() != nil {
			out = ""
			err = fmt.Errorf("%w: %s panicked", ErrRenderFailed, name)
		}
	}()
	tpl, pErr := texttpl.New(name).Option(missingOpt).Funcs(funcs).Parse(src)
	if pErr != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrCompileFailed, name, pErr)
	}
	bb := &boundedBuffer{limit: limit}
	if eErr := tpl.Execute(bb, data); eErr != nil {
		if errors.Is(eErr, ErrRenderLimitExceeded) {
			return "", ErrRenderLimitExceeded
		}
		return "", fmt.Errorf("%w: %s: %w", ErrRenderFailed, name, eErr)
	}
	return bb.buf.String(), nil
}

func execHTMLBounded(name, src string, data any, funcs htmltpl.FuncMap, missingOpt string, limit int64) (out string, err error) {
	defer func() {
		if recover() != nil {
			out = ""
			err = fmt.Errorf("%w: %s panicked", ErrRenderFailed, name)
		}
	}()
	tpl, pErr := htmltpl.New(name).Option(missingOpt).Funcs(funcs).Parse(src)
	if pErr != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrCompileFailed, name, pErr)
	}
	bb := &boundedBuffer{limit: limit}
	if eErr := tpl.Execute(bb, data); eErr != nil {
		if errors.Is(eErr, ErrRenderLimitExceeded) {
			return "", ErrRenderLimitExceeded
		}
		return "", fmt.Errorf("%w: %s: %w", ErrRenderFailed, name, eErr)
	}
	return bb.buf.String(), nil
}
