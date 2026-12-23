// Package views compiles and renders isolated html/template sets from an
// io/fs.FS using explicit logical paths per entry. Each entry owns its own
// layout, body, and partial alias map so distinct modules with identical file
// basenames never collide.
//
// In production mode (ReloadOnRender == false), entries are compiled and
// trial-rendered into bounded buffers at startup before being published as
// immutable read-only templates. In development mode (ReloadOnRender == true),
// each Render compiles a fresh template set from FS without mutating shared state.
//
// It depends only on the Go standard library.
package views

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"reflect"
	"sort"
	"strings"
	"text/template/parse"
)

// DefaultMaxRenderBytes is the default per-render HTML buffer limit (2 MiB).
const DefaultMaxRenderBytes int64 = 2 << 20

var (
	// ErrInvalidConfig reports invalid Engine or Entry configuration.
	ErrInvalidConfig = errors.New("VIEWS_INVALID_CONFIG")
	// ErrTemplateNotFound reports rendering an undeclared entry name.
	ErrTemplateNotFound = errors.New("VIEWS_TEMPLATE_NOT_FOUND")
	// ErrTemplateCompile reports template read, parse, define, or reference failures.
	ErrTemplateCompile = errors.New("VIEWS_TEMPLATE_COMPILE_FAILED")
	// ErrTemplateRender reports template execution errors or panics.
	ErrTemplateRender = errors.New("VIEWS_TEMPLATE_RENDER_FAILED")
	// ErrRenderLimitExceeded reports rendered output exceeding MaxRenderBytes.
	ErrRenderLimitExceeded = errors.New("VIEWS_RENDER_LIMIT_EXCEEDED")
)

// Settings holds pure value configuration suitable for binding with
// kernel/options.Add. Use Settings.Config to assemble a runtime Config.
type Settings struct {
	MaxRenderBytes int64
	ReloadOnRender bool
}

// DefaultSettings returns conservative defaults (2 MiB buffer limit, immutable
// startup compilation).
func DefaultSettings() Settings {
	return Settings{
		MaxRenderBytes: DefaultMaxRenderBytes,
		ReloadOnRender: false,
	}
}

// Clone returns an isolated copy of s.
func (s Settings) Clone() Settings {
	return s
}

// Validate checks Settings bounds without reading any filesystem.
func (s Settings) Validate() error {
	if s.MaxRenderBytes < 0 {
		return fmt.Errorf("%w: MaxRenderBytes must not be negative", ErrInvalidConfig)
	}
	return nil
}

// Config converts pure Settings plus FS, entries, and optional funcs into Config.
func (s Settings) Config(fsys fs.FS, entries []Entry, funcs template.FuncMap) Config {
	return Config{
		FS:             fsys,
		Entries:        entries,
		Funcs:          funcs,
		MaxRenderBytes: s.MaxRenderBytes,
		ReloadOnRender: s.ReloadOnRender,
	}
}

// Entry declares one isolated template compilation unit keyed by Name.
// Body, optional Layout, and Partials must be valid logical io/fs paths.
type Entry struct {
	Name            string
	ResourceID      string
	Body            string
	Layout          string
	Partials        map[string]string
	Sample          any
	SkipTrialRender bool
}

// Config configures New.
type Config struct {
	FS             fs.FS
	Entries        []Entry
	Funcs          template.FuncMap
	MaxRenderBytes int64
	ReloadOnRender bool
}

type entrySpec struct {
	name            string
	resourceID      string
	body            string
	layout          string
	partials        map[string]string
	sample          any
	skipTrialRender bool
	execName        string
}

type compiledEntry struct {
	spec entrySpec
	tmpl *template.Template
}

// Engine executes isolated html/template entries safely across goroutines.
type Engine struct {
	fsys           fs.FS
	funcs          template.FuncMap
	maxRenderBytes int64
	reloadOnRender bool
	entries        map[string]compiledEntry
	names          []string
}

// New validates cfg, defensively copies Entries/Partials/Funcs, and in
// production mode compiles and trial-renders every entry before returning.
func New(cfg Config) (*Engine, error) {
	if isNilInterface(cfg.FS) {
		return nil, fmt.Errorf("%w: FS is required", ErrInvalidConfig)
	}
	if cfg.MaxRenderBytes < 0 {
		return nil, fmt.Errorf("%w: MaxRenderBytes must not be negative", ErrInvalidConfig)
	}
	maxBytes := cfg.MaxRenderBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxRenderBytes
	}

	var funcs template.FuncMap
	if len(cfg.Funcs) > 0 {
		funcs = make(template.FuncMap, len(cfg.Funcs))
		maps.Copy(funcs, cfg.Funcs)
	}

	specs := make([]entrySpec, 0, len(cfg.Entries))
	seen := make(map[string]struct{}, len(cfg.Entries))
	for i, raw := range cfg.Entries {
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: entry[%d] Name is required", ErrInvalidConfig, i)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("%w: duplicate entry name %q", ErrInvalidConfig, name)
		}
		seen[name] = struct{}{}
		if !validTemplatePath(raw.Body) {
			return nil, fmt.Errorf("%w: entry %q invalid Body path %q", ErrInvalidConfig, name, raw.Body)
		}
		if raw.Layout != "" && !validTemplatePath(raw.Layout) {
			return nil, fmt.Errorf("%w: entry %q invalid Layout path %q", ErrInvalidConfig, name, raw.Layout)
		}
		var partials map[string]string
		if len(raw.Partials) > 0 {
			partials = make(map[string]string, len(raw.Partials))
			for alias, p := range raw.Partials {
				trimmed := strings.TrimSpace(alias)
				if trimmed == "" || trimmed != alias {
					return nil, fmt.Errorf("%w: entry %q invalid partial alias %q", ErrInvalidConfig, name, alias)
				}
				if trimmed == "layout" || trimmed == "body" {
					return nil, fmt.Errorf("%w: entry %q partial alias %q is reserved", ErrInvalidConfig, name, alias)
				}
				if !validTemplatePath(p) {
					return nil, fmt.Errorf("%w: entry %q partial %q invalid path %q", ErrInvalidConfig, name, alias, p)
				}
				partials[alias] = p
			}
		}
		execName := "body"
		if raw.Layout != "" {
			execName = "layout"
		}
		specs = append(specs, entrySpec{
			name:            name,
			resourceID:      strings.TrimSpace(raw.ResourceID),
			body:            raw.Body,
			layout:          raw.Layout,
			partials:        partials,
			sample:          raw.Sample,
			skipTrialRender: raw.SkipTrialRender,
			execName:        execName,
		})
	}

	eng := &Engine{
		fsys:           cfg.FS,
		funcs:          funcs,
		maxRenderBytes: maxBytes,
		reloadOnRender: cfg.ReloadOnRender,
		entries:        make(map[string]compiledEntry, len(specs)),
		names:          make([]string, 0, len(specs)),
	}

	for _, spec := range specs {
		ce := compiledEntry{spec: spec}
		if !cfg.ReloadOnRender {
			tmpl, err := eng.compile(spec)
			if err != nil {
				return nil, err
			}
			if !spec.skipTrialRender {
				if _, err := executeBounded(tmpl, spec.execName, spec.sample, maxBytes); err != nil {
					return nil, fmt.Errorf("%w: entry %q trial render failed: %w", ErrTemplateCompile, spec.name, err)
				}
			}
			ce.tmpl = tmpl
		}
		eng.entries[spec.name] = ce
		eng.names = append(eng.names, spec.name)
	}
	sort.Strings(eng.names)
	return eng, nil
}

// Has reports whether entryName is registered in e.
func (e *Engine) Has(entryName string) bool {
	if e == nil {
		return false
	}
	_, ok := e.entries[entryName]
	return ok
}

// Names returns a sorted defensive copy of all registered entry names.
func (e *Engine) Names() []string {
	if e == nil || len(e.names) == 0 {
		return nil
	}
	return append([]string(nil), e.names...)
}

// Render renders entryName with data into an isolated bounded byte slice.
func (e *Engine) Render(entryName string, data any) ([]byte, error) {
	return e.RenderContext(context.Background(), entryName, data)
}

// RenderContext checks ctx cancellation before rendering entryName with data.
func (e *Engine) RenderContext(ctx context.Context, entryName string, data any) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if e == nil {
		return nil, fmt.Errorf("%w: engine is nil", ErrInvalidConfig)
	}
	ce, ok := e.entries[entryName]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrTemplateNotFound, entryName)
	}
	tmpl := ce.tmpl
	if e.reloadOnRender {
		var err error
		tmpl, err = e.compile(ce.spec)
		if err != nil {
			return nil, err
		}
	}
	return executeBounded(tmpl, ce.spec.execName, data, e.maxRenderBytes)
}

// Renderer returns a typed rendering function bound to entryName suitable for
// passing directly to transport/http HTMLQueryEndpoint or HTMLCommandEndpoint.
func Renderer[T any](engine *Engine, entryName string) (func(context.Context, T) ([]byte, error), error) {
	if engine == nil {
		return nil, fmt.Errorf("%w: engine is nil", ErrInvalidConfig)
	}
	if !engine.Has(entryName) {
		return nil, fmt.Errorf("%w: %q", ErrTemplateNotFound, entryName)
	}
	return func(ctx context.Context, data T) ([]byte, error) {
		return engine.RenderContext(ctx, entryName, data)
	}, nil
}

func (e *Engine) compile(spec entrySpec) (*template.Template, error) {
	set := template.New(spec.execName).Option("missingkey=error")
	if len(e.funcs) > 0 {
		set.Funcs(e.funcs)
	}
	declared := map[string]struct{}{
		"body": {},
	}
	if spec.layout != "" {
		declared["layout"] = struct{}{}
	}
	files := make([]struct {
		alias string
		path  string
	}, 0, 2+len(spec.partials))
	if spec.layout != "" {
		files = append(files, struct{ alias, path string }{"layout", spec.layout})
	}
	files = append(files, struct{ alias, path string }{"body", spec.body})

	partialAliases := make([]string, 0, len(spec.partials))
	for alias := range spec.partials {
		partialAliases = append(partialAliases, alias)
		declared[alias] = struct{}{}
	}
	sort.Strings(partialAliases)
	for _, alias := range partialAliases {
		files = append(files, struct{ alias, path string }{alias, spec.partials[alias]})
	}

	for _, f := range files {
		raw, err := fs.ReadFile(e.fsys, f.path)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %q template %q (%s): %w", ErrTemplateCompile, spec.name, f.alias, f.path, err)
		}
		unit := template.New(f.alias).Option("missingkey=error")
		if len(e.funcs) > 0 {
			unit.Funcs(e.funcs)
		}
		if _, err := unit.Parse(string(raw)); err != nil {
			return nil, fmt.Errorf("%w: entry %q template %q (%s): %w", ErrTemplateCompile, spec.name, f.alias, f.path, err)
		}
		if len(unit.Templates()) != 1 {
			return nil, fmt.Errorf("%w: entry %q template %q (%s): unexpected define/block declaration", ErrTemplateCompile, spec.name, f.alias, f.path)
		}
		if err := checkTemplateRefs(spec.name, f.alias, f.path, unit.Tree, declared); err != nil {
			return nil, err
		}
		if _, err := set.AddParseTree(f.alias, unit.Tree); err != nil {
			return nil, fmt.Errorf("%w: entry %q template %q (%s): %w", ErrTemplateCompile, spec.name, f.alias, f.path, err)
		}
	}
	return set, nil
}

func checkTemplateRefs(entryName, alias, filePath string, tree *parse.Tree, declared map[string]struct{}) error {
	if tree == nil || tree.Root == nil {
		return nil
	}
	var walk func(n parse.Node) error
	walk = func(n parse.Node) error {
		if n == nil {
			return nil
		}
		switch node := n.(type) {
		case *parse.ListNode:
			if node == nil {
				return nil
			}
			for _, child := range node.Nodes {
				if err := walk(child); err != nil {
					return err
				}
			}
		case *parse.TemplateNode:
			if _, ok := declared[node.Name]; !ok {
				return fmt.Errorf("%w: entry %q template %q (%s): undeclared template reference %q", ErrTemplateCompile, entryName, alias, filePath, node.Name)
			}
			if alias == "layout" && node.Name == "layout" {
				return fmt.Errorf("%w: entry %q template %q (%s): layout cannot invoke itself", ErrTemplateCompile, entryName, alias, filePath)
			}
		case *parse.IfNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		case *parse.RangeNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		case *parse.WithNode:
			if err := walk(node.List); err != nil {
				return err
			}
			return walk(node.ElseList)
		}
		return nil
	}
	return walk(tree.Root)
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

func executeBounded(tmpl *template.Template, execName string, data any, limit int64) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = fmt.Errorf("%w: template panic", ErrTemplateRender)
		}
	}()
	bb := &boundedBuffer{limit: limit}
	if execErr := tmpl.ExecuteTemplate(bb, execName, data); execErr != nil {
		if errors.Is(execErr, ErrRenderLimitExceeded) {
			return nil, ErrRenderLimitExceeded
		}
		return nil, fmt.Errorf("%w: %w", ErrTemplateRender, execErr)
	}
	return bb.buf.Bytes(), nil
}

func validTemplatePath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") {
		return false
	}
	return fs.ValidPath(p)
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
