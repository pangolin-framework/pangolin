package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"sort"
	"strings"
)

// ErrInvalidSource reports an invalid configuration source provider, builder
// index, context, or option passed to Builder.
var ErrInvalidSource = errors.New("CONFIG_INVALID_SOURCE")

// SourceProvider loads one ordered configuration layer for Builder.
// Returned maps are copied by Builder before sealing.
type SourceProvider interface {
	Name() string
	Load(ctx context.Context) (map[string]string, error)
}

type ordinalSnapshot map[string]string

func (s ordinalSnapshot) Lookup(key string) (string, bool) {
	v, ok := s[ordinalKey(key)]
	return v, ok
}

// Builder composes configuration providers in explicit ASP.NET Core last-in-wins
// order. Later providers override earlier providers for matching keys.
type Builder struct {
	providers       []SourceProvider
	rules           []Rule
	caseInsensitive bool
}

// NewBuilder creates a reorderable configuration builder preloaded with rules.
func NewBuilder(rules ...Rule) *Builder {
	return &Builder{rules: append([]Rule(nil), rules...)}
}

// Add appends one or more SourceProviders to the end of the precedence list.
func (b *Builder) Add(providers ...SourceProvider) *Builder {
	b.providers = append(b.providers, providers...)
	return b
}

// AddSource wraps each Source as a defensive StaticProvider and appends it.
func (b *Builder) AddSource(sources ...Source) *Builder {
	for _, src := range sources {
		b.providers = append(b.providers, SourceToProvider(src))
	}
	return b
}

// AddRules appends validation rules evaluated when Build seals the Reader.
func (b *Builder) AddRules(rules ...Rule) *Builder {
	b.rules = append(b.rules, rules...)
	return b
}

// Insert places provider at index (0 <= index <= len(Sources())).
func (b *Builder) Insert(index int, provider SourceProvider) error {
	if isNilInterface(provider) {
		return fmt.Errorf("%w: nil provider", ErrInvalidSource)
	}
	if index < 0 || index > len(b.providers) {
		return fmt.Errorf("%w: insert index %d out of range [0,%d]", ErrInvalidSource, index, len(b.providers))
	}
	b.providers = append(b.providers, nil)
	copy(b.providers[index+1:], b.providers[index:])
	b.providers[index] = provider
	return nil
}

// Remove deletes the provider at index (0 <= index < len(Sources())).
func (b *Builder) Remove(index int) error {
	if index < 0 || index >= len(b.providers) {
		return fmt.Errorf("%w: remove index %d out of range [0,%d)", ErrInvalidSource, index, len(b.providers))
	}
	copy(b.providers[index:], b.providers[index+1:])
	b.providers[len(b.providers)-1] = nil
	b.providers = b.providers[:len(b.providers)-1]
	return nil
}

// Clear removes all registered providers while retaining validation rules and options.
func (b *Builder) Clear() *Builder {
	b.providers = nil
	return b
}

// Sources returns a defensive copy of the ordered provider slice.
func (b *Builder) Sources() []SourceProvider {
	return append([]SourceProvider(nil), b.providers...)
}

// SetCaseInsensitive enables or disables ordinal case-insensitive key merging
// and Lookup matching. Build rejects duplicate folded keys within a provider.
// Defaults to false to match NewLoader.
func (b *Builder) SetCaseInsensitive(enabled bool) *Builder {
	b.caseInsensitive = enabled
	return b
}

// Clone returns an independent copy of b (or nil when b is nil).
func (b *Builder) Clone() *Builder {
	if b == nil {
		return nil
	}
	return &Builder{
		providers:       append([]SourceProvider(nil), b.providers...),
		rules:           append([]Rule(nil), b.rules...),
		caseInsensitive: b.caseInsensitive,
	}
}

// Build loads all providers in index order (last-in wins), validates the merged
// snapshot against b.rules and extraRules, and returns an immutable Reader.
func (b *Builder) Build(ctx context.Context, extraRules ...Rule) (Reader, error) {
	if isNilInterface(ctx) {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if b == nil {
		return nil, fmt.Errorf("%w: nil builder", ErrInvalidSource)
	}
	merged := make(map[string]string)
	for i, provider := range b.providers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isNilInterface(provider) {
			return nil, fmt.Errorf("%w: provider[%d] is nil", ErrInvalidSource, i)
		}
		values, err := provider.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("configuration source %q: %w", provider.Name(), err)
		}
		var seen map[string]bool
		if b.caseInsensitive {
			seen = make(map[string]bool, len(values))
		}
		for k, v := range values {
			if strings.TrimSpace(k) == "" {
				return nil, fmt.Errorf("empty configuration key")
			}
			if b.caseInsensitive {
				key := ordinalKey(k)
				if seen[key] {
					return nil, fmt.Errorf("%w: configuration source %q has duplicate key %q", ErrInvalidSource, provider.Name(), key)
				}
				seen[key] = true
				merged[key] = v
			} else {
				merged[k] = v
			}
		}
	}
	rules := make([]Rule, 0, len(b.rules)+len(extraRules))
	rules = append(rules, b.rules...)
	rules = append(rules, extraRules...)
	if err := validateSnapshot(merged, rules, b.caseInsensitive); err != nil {
		return nil, err
	}
	if b.caseInsensitive {
		return ordinalSnapshot(merged), nil
	}
	return snapshot(merged), nil
}

type staticProvider struct {
	name   string
	values map[string]string
}

func (p staticProvider) Name() string { return p.name }
func (p staticProvider) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return maps.Clone(p.values), nil
}

// StaticProvider wraps a defensively copied map as a named SourceProvider.
func StaticProvider(name string, values map[string]string) SourceProvider {
	if strings.TrimSpace(name) == "" {
		name = "static"
	}
	return staticProvider{name: name, values: maps.Clone(values)}
}

// SourceToProvider adapts a Source into a defensively copied SourceProvider.
func SourceToProvider(src Source) SourceProvider {
	return StaticProvider(src.Name, src.Values)
}

type jsonBytesProvider struct {
	name string
	data []byte
	opts JSONOptions
}

func (p jsonBytesProvider) Name() string { return p.name }
func (p jsonBytesProvider) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ParseJSONMap(p.data, p.opts)
}

// JSONBytesProvider parses JSON/JSONC bytes with ParseJSONMap on Build.
func JSONBytesProvider(name string, data []byte, opts JSONOptions) SourceProvider {
	if strings.TrimSpace(name) == "" {
		name = "json"
	}
	return jsonBytesProvider{name: name, data: bytes.Clone(data), opts: opts}
}

type jsonFileProvider struct {
	path     string
	optional bool
	opts     JSONOptions
}

func (p jsonFileProvider) Name() string { return "json:" + p.path }
func (p jsonFileProvider) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.path) == "" {
		return nil, fmt.Errorf("%w: empty JSON file path", ErrInvalidSource)
	}
	data, err := os.ReadFile(p.path)
	if err != nil {
		if p.optional && errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return ParseJSONMap(data, p.opts)
}

// JSONFileProvider loads a JSON/JSONC configuration file. When optional is true
// and the file does not exist, an empty map is returned; malformed JSON always fails.
func JSONFileProvider(path string, optional bool, opts JSONOptions) SourceProvider {
	return jsonFileProvider{path: path, optional: optional, opts: opts}
}

type envProvider struct {
	environ []string
	useOS   bool
	opts    EnvOptions
}

func (p envProvider) Name() string { return "environment" }
func (p envProvider) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var (
		src Source
		err error
	)
	if p.useOS {
		src, err = EnvSourceFromOS(p.opts)
	} else {
		src, err = EnvSource(p.environ, p.opts)
	}
	if err != nil {
		return nil, err
	}
	return src.Values, nil
}

// EnvProvider loads os.Environ() via EnvSourceFromOS using opts.
func EnvProvider(opts EnvOptions) SourceProvider {
	opts.KnownKeys = append([]string(nil), opts.KnownKeys...)
	return envProvider{useOS: true, opts: opts}
}

// EnvSliceProvider loads an explicit KEY=VALUE slice via EnvSource using opts.
func EnvSliceProvider(environ []string, opts EnvOptions) SourceProvider {
	opts.KnownKeys = append([]string(nil), opts.KnownKeys...)
	return envProvider{environ: append([]string(nil), environ...), opts: opts}
}

const defaultMaxKeyPerFileBytes int64 = 64 * 1024

// KeyPerFileOptions configures KeyPerFileProvider (ASP.NET Core AddKeyPerFile parity).
type KeyPerFileOptions struct {
	// Optional returns an empty map when the directory does not exist.
	Optional bool
	// Separator replaces "__" in filenames. Defaults to ":".
	Separator string
	// IncludeHidden includes dotfiles (names starting with "."). Defaults to false.
	IncludeHidden bool
	// IgnorePrefix skips entries whose name starts with IgnorePrefix when non-empty.
	IgnorePrefix string
	// KeepTrailingNewline preserves trailing "\r\n" or "\n" characters.
	KeepTrailingNewline bool
	// MaxFileBytes bounds each file read. Defaults to 65536 bytes (64 KiB).
	MaxFileBytes int64
}

type keyPerFileProvider struct {
	dir  string
	opts KeyPerFileOptions
}

func (p keyPerFileProvider) Name() string { return "key-per-file:" + p.dir }
func (p keyPerFileProvider) Load(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.dir) == "" {
		return nil, fmt.Errorf("%w: empty directory path", ErrInvalidSource)
	}
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		if p.opts.Optional && errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	defer root.Close()

	dirFile, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, readErr := dirFile.ReadDir(-1)
	closeErr := dirFile.Close()
	if readErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	sep := p.opts.Separator
	if sep == "" {
		sep = ":"
	}
	maxBytes := p.opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxKeyPerFileBytes
	}

	out := make(map[string]string)
	seenOrd := make(map[string]string)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if !p.opts.IncludeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if p.opts.IgnorePrefix != "" && strings.HasPrefix(name, p.opts.IgnorePrefix) {
			continue
		}
		info, err := root.Stat(name)
		if err != nil {
			return nil, fmt.Errorf("%w: file %q: %w", ErrInvalidSource, name, err)
		}
		if info.IsDir() {
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: non-regular file %q", ErrInvalidSource, name)
		}
		key := strings.ReplaceAll(name, "__", sep)
		if strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("%w: empty key for file %q", ErrInvalidSource, name)
		}
		ord := ordinalKey(key)
		if prev, dup := seenOrd[ord]; dup {
			return nil, fmt.Errorf("%w: files %q and %q collide on key %q", ErrDuplicateKey, prev, name, key)
		}
		val, err := readBoundedRootFile(root, name, maxBytes, p.opts.KeepTrailingNewline)
		if err != nil {
			return nil, err
		}
		seenOrd[ord] = name
		out[key] = val
	}
	return out, nil
}

// KeyPerFileProvider loads top-level files from dir using os.OpenRoot,
// converting "__" in filenames to opts.Separator (default ":"). Directories and
// hidden dotfiles are skipped by default; escaping symlinks and oversized files fail closed.
func KeyPerFileProvider(dir string, opts KeyPerFileOptions) SourceProvider {
	return keyPerFileProvider{dir: dir, opts: opts}
}

func readBoundedRootFile(root *os.Root, rel string, maxBytes int64, keepTrailingNewline bool) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	closeErr := f.Close()
	if readErr != nil {
		return "", errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return "", closeErr
	}
	if int64(len(data)) > maxBytes {
		return "", fmt.Errorf("%w: secret file %q exceeds limit of %d bytes", ErrInvalidSource, rel, maxBytes)
	}
	text := string(data)
	if !keepTrailingNewline {
		if strings.HasSuffix(text, "\r\n") {
			text = strings.TrimSuffix(text, "\r\n")
		} else {
			text = strings.TrimSuffix(text, "\n")
		}
	}
	return text, nil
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
