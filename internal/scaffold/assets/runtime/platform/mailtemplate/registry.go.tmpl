package mailtemplate

import (
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/i18n"
)

var validNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// ValidName reports whether name is a safe mail template or layout identifier.
func ValidName(name string) bool {
	if !validNameRE.MatchString(name) {
		return false
	}
	return !strings.Contains(name, "..")
}

// StandardLayout returns the built-in responsive mail wrapper layout.
func StandardLayout() LayoutDefinition {
	return LayoutDefinition{
		Name:          StandardLayoutName,
		DisplayName:   "Standard Layout",
		Description:   "Built-in responsive email wrapper layout for HTML and plain-text messages.",
		DefaultLocale: "en",
		DefaultHTML: `<!DOCTYPE html>
<html lang="{{.Locale}}">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>{{.Subject}}</title>
</head>
<body style="margin:0;padding:24px;background-color:#f4f6f9;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#1f2937;">
  <table role="presentation" width="100%" cellspacing="0" cellpadding="0" border="0" style="max-width:600px;margin:0 auto;background-color:#ffffff;border-radius:8px;overflow:hidden;border:1px solid #e5e7eb;">
    <tr>
      <td style="padding:28px 32px;line-height:1.6;font-size:15px;">{{.Content}}</td>
    </tr>
  </table>
</body>
</html>`,
		DefaultText: `{{.Content}}`,
	}
}

// Registry is an immutable, validated catalog of mail layouts and template definitions.
type Registry struct {
	layouts     map[string]LayoutDefinition
	definitions map[string]Definition
	layoutNames []string
	defNames    []string
}

// Builder accumulates layout and template definitions before producing an immutable Registry.
type Builder struct {
	useStandard bool
	layouts     map[string]LayoutDefinition
	definitions map[string]Definition
	errs        []error
}

// NewBuilder returns a Builder pre-configured to include StandardLayout.
func NewBuilder() *Builder {
	return &Builder{
		useStandard: true,
		layouts:     make(map[string]LayoutDefinition),
		definitions: make(map[string]Definition),
	}
}

// WithoutStandardLayout disables automatic registration of StandardLayout.
func (b *Builder) WithoutStandardLayout() *Builder {
	b.useStandard = false
	return b
}

// RegisterLayout registers a reusable mail wrapper layout.
func (b *Builder) RegisterLayout(layout LayoutDefinition) *Builder {
	name := strings.TrimSpace(layout.Name)
	if !ValidName(name) {
		b.errs = append(b.errs, fmt.Errorf("%w: invalid layout name %q", ErrInvalid, layout.Name))
		return b
	}
	if _, dup := b.layouts[name]; dup {
		b.errs = append(b.errs, fmt.Errorf("%w: duplicate layout %q", ErrInvalid, name))
		return b
	}
	layout.Name = name
	layout.VirtualPath = strings.TrimSpace(layout.VirtualPath)
	if layout.VirtualPath != "" && !validVirtualPath(layout.VirtualPath) {
		b.errs = append(b.errs, fmt.Errorf("%w: layout %q invalid virtual path %q", ErrInvalid, name, layout.VirtualPath))
		return b
	}
	if layout.VirtualPath == "" && layout.DefaultHTML == "" && layout.DefaultText == "" {
		b.errs = append(b.errs, fmt.Errorf("%w: layout %q requires virtual path or inline content", ErrInvalid, name))
		return b
	}
	if strings.TrimSpace(layout.DefaultLocale) != "" {
		layout.DefaultLocale = i18n.NormalizeLocale(layout.DefaultLocale)
	}
	b.layouts[name] = layout
	return b
}

// Register registers a mail template definition.
func (b *Builder) Register(def Definition) *Builder {
	name := strings.TrimSpace(def.Name)
	if !ValidName(name) {
		b.errs = append(b.errs, fmt.Errorf("%w: invalid template name %q", ErrInvalid, def.Name))
		return b
	}
	if _, dup := b.definitions[name]; dup {
		b.errs = append(b.errs, fmt.Errorf("%w: duplicate template %q", ErrInvalid, name))
		return b
	}
	def.Name = name
	def.Layout = strings.TrimSpace(def.Layout)
	def.VirtualPath = strings.TrimSpace(def.VirtualPath)
	def.I18nResource = strings.TrimSpace(def.I18nResource)
	if def.VirtualPath != "" && !validVirtualPath(def.VirtualPath) {
		b.errs = append(b.errs, fmt.Errorf("%w: template %q invalid virtual path %q", ErrInvalid, name, def.VirtualPath))
		return b
	}
	if def.VirtualPath == "" && def.DefaultSubject == "" && def.DefaultHTML == "" && def.DefaultText == "" {
		b.errs = append(b.errs, fmt.Errorf("%w: template %q requires virtual path or inline defaults", ErrInvalid, name))
		return b
	}
	if strings.TrimSpace(def.DefaultLocale) != "" {
		def.DefaultLocale = i18n.NormalizeLocale(def.DefaultLocale)
	}
	if len(def.RequiredVariables) > 0 {
		def.RequiredVariables = slices.Clone(def.RequiredVariables)
	}
	if len(def.SampleData) > 0 {
		def.SampleData = cloneAnyMap(def.SampleData)
	}
	b.definitions[name] = def
	return b
}

// Build validates all registered layouts and templates and returns an immutable Registry.
func (b *Builder) Build() (*Registry, error) {
	if len(b.errs) > 0 {
		return nil, b.errs[0]
	}
	layouts := make(map[string]LayoutDefinition, len(b.layouts)+1)
	if b.useStandard {
		if _, exists := b.layouts[StandardLayoutName]; !exists {
			layouts[StandardLayoutName] = StandardLayout()
		}
	}
	maps.Copy(layouts, b.layouts)

	defs := make(map[string]Definition, len(b.definitions))
	for name, def := range b.definitions {
		if def.Layout != "" {
			if _, ok := layouts[def.Layout]; !ok {
				return nil, fmt.Errorf("%w: template %q references unknown layout %q", ErrInvalid, name, def.Layout)
			}
		}
		defs[name] = cloneDefinition(def)
	}

	layoutNames := make([]string, 0, len(layouts))
	for name := range layouts {
		layoutNames = append(layoutNames, name)
	}
	sort.Strings(layoutNames)

	defNames := make([]string, 0, len(defs))
	for name := range defs {
		defNames = append(defNames, name)
	}
	sort.Strings(defNames)

	return &Registry{
		layouts:     layouts,
		definitions: defs,
		layoutNames: layoutNames,
		defNames:    defNames,
	}, nil
}

// NewRegistry constructs an immutable Registry containing StandardLayout and defs.
func NewRegistry(defs ...Definition) (*Registry, error) {
	b := NewBuilder()
	for _, d := range defs {
		b.Register(d)
	}
	return b.Build()
}

// Layout returns a registered LayoutDefinition by name.
func (r *Registry) Layout(name string) (LayoutDefinition, bool) {
	if r == nil {
		return LayoutDefinition{}, false
	}
	l, ok := r.layouts[name]
	return l, ok
}

// Definition returns a defensive copy of a registered Definition by name.
func (r *Registry) Definition(name string) (Definition, bool) {
	if r == nil {
		return Definition{}, false
	}
	d, ok := r.definitions[name]
	if !ok {
		return Definition{}, false
	}
	return cloneDefinition(d), true
}

// ListLayouts returns all registered layout definitions sorted by name.
func (r *Registry) ListLayouts() []LayoutDefinition {
	if r == nil {
		return nil
	}
	out := make([]LayoutDefinition, 0, len(r.layoutNames))
	for _, name := range r.layoutNames {
		out = append(out, r.layouts[name])
	}
	return out
}

// ListDefinitions returns defensive copies of all registered template definitions sorted by name.
func (r *Registry) ListDefinitions() []Definition {
	if r == nil {
		return nil
	}
	out := make([]Definition, 0, len(r.defNames))
	for _, name := range r.defNames {
		out = append(out, cloneDefinition(r.definitions[name]))
	}
	return out
}

func validVirtualPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.Contains(p, "..") {
		return false
	}
	return fs.ValidPath(p)
}

func cloneDefinition(d Definition) Definition {
	if len(d.RequiredVariables) > 0 {
		d.RequiredVariables = slices.Clone(d.RequiredVariables)
	}
	if len(d.SampleData) > 0 {
		d.SampleData = cloneAnyMap(d.SampleData)
	}
	return d
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sub, ok := v.(map[string]any); ok {
			out[k] = cloneAnyMap(sub)
		} else {
			out[k] = v
		}
	}
	return out
}
