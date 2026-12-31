package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Sentinel errors returned by secret stores and secret configuration loaders.
// Error messages never include secret values.
var (
	ErrSecretNotFound      = errors.New("CONFIG_SECRET_NOT_FOUND")
	ErrSecretBackend       = errors.New("CONFIG_SECRET_BACKEND_ERROR")
	ErrSecretInvalidMap    = errors.New("CONFIG_SECRET_INVALID_MAP")
	ErrSecretUnknownScheme = errors.New("CONFIG_SECRET_UNKNOWN_SCHEME")
)

// SecretStore reads secret values by opaque reference. Missing entries MUST
// return ErrSecretNotFound so ChainStore and MissingSecretSkip can distinguish
// absence from backend failures.
type SecretStore interface {
	Get(ctx context.Context, ref string) (string, error)
}

// MutableSecretStore extends SecretStore with write/delete/clear operations for
// local development stores and CLI management.
type MutableSecretStore interface {
	SecretStore
	Set(ctx context.Context, ref, value string) error
	Delete(ctx context.Context, ref string) (bool, error)
	Clear(ctx context.Context) error
}

// ListableSecretStore extends SecretStore with sorted reference enumeration.
type ListableSecretStore interface {
	SecretStore
	List(ctx context.Context) ([]string, error)
}

// SecretMapOptions configures ParseSecretMapJSON and ParseSecretMapJSONFile.
type SecretMapOptions struct {
	// Separator joins nested object keys and array indices. Defaults to ":".
	Separator string
}

// ParseSecretMapJSON parses a JSON/JSONC mapping document that maps
// configuration keys to non-empty secret reference strings. Non-string leaves,
// empty strings, empty nested objects/arrays, depth > 64, and duplicate keys
// are rejected without echoing leaf values.
func ParseSecretMapJSON(input []byte, opts SecretMapOptions) (map[string]string, error) {
	sep := opts.Separator
	if sep == "" {
		sep = ":"
	}
	data, err := configurationJSON(input)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, ErrJSON
	}

	out := make(map[string]string)
	seenOrd := make(map[string]string)

	var value func(string, int) error
	var object func(string, int, bool) error
	object = func(path string, depth int, root bool) error {
		if depth > 64 {
			return fmt.Errorf("%w: nesting depth exceeds 64", ErrSecretInvalidMap)
		}
		empty := true
		for d.More() {
			empty = false
			tok, err := d.Token()
			if err != nil {
				return ErrJSON
			}
			name, ok := tok.(string)
			if !ok {
				return ErrJSON
			}
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("%w: empty property name", ErrSecretInvalidMap)
			}
			child := name
			if !root {
				child = path + sep + name
			}
			if err := value(child, depth+1); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil || end != json.Delim('}') {
			return ErrJSON
		}
		if empty && !root {
			return fmt.Errorf("%w: empty object at %s", ErrSecretInvalidMap, path)
		}
		return nil
	}
	value = func(path string, depth int) error {
		tok, err := d.Token()
		if err != nil {
			return ErrJSON
		}
		if delim, ok := tok.(json.Delim); ok {
			switch delim {
			case '{':
				return object(path, depth, false)
			case '[':
				if depth > 64 {
					return fmt.Errorf("%w: nesting depth exceeds 64", ErrSecretInvalidMap)
				}
				index := 0
				for d.More() {
					if err := value(path+sep+strconv.Itoa(index), depth+1); err != nil {
						return err
					}
					index++
				}
				end, err := d.Token()
				if err != nil || end != json.Delim(']') {
					return ErrJSON
				}
				if index == 0 {
					return fmt.Errorf("%w: empty array at %s", ErrSecretInvalidMap, path)
				}
				return nil
			default:
				return ErrJSON
			}
		}
		ref, ok := tok.(string)
		if !ok || strings.TrimSpace(ref) == "" {
			return fmt.Errorf("%w: configuration %s must be a non-empty string reference", ErrSecretInvalidMap, path)
		}
		ord := ordinalKey(path)
		if _, dup := seenOrd[ord]; dup {
			return fmt.Errorf("%w: configuration %s", ErrDuplicateKey, path)
		}
		seenOrd[ord] = path
		out[path] = ref
		return nil
	}

	if err := object("", 1, true); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrJSON
	}
	return out, nil
}

// ParseSecretMapJSONFile reads path and parses it with ParseSecretMapJSON.
func ParseSecretMapJSONFile(path string, opts SecretMapOptions) (map[string]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: empty secret map file path", ErrSecretInvalidMap)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseSecretMapJSON(data, opts)
}

// MissingSecretBehavior controls how SecretSource handles ErrSecretNotFound.
type MissingSecretBehavior string

const (
	// MissingSecretSkip omits missing keys so earlier layers remain intact.
	MissingSecretSkip MissingSecretBehavior = "skip"
	// MissingSecretFail aborts loading immediately when any mapped ref is missing.
	MissingSecretFail MissingSecretBehavior = "fail"
)

// SecretProviderOptions configures SecretSource, SecretFileSource, SecretProvider,
// and SecretFileProvider.
type SecretProviderOptions struct {
	// Name sets Source.Name (defaults to "secrets").
	Name string
	// MissingBehavior selects behavior on ErrSecretNotFound (defaults to MissingSecretSkip).
	MissingBehavior MissingSecretBehavior
	// OptionalFile allows SecretFileSource / SecretFileProvider to return empty values
	// when the mapping file does not exist.
	OptionalFile bool
	// Separator is forwarded to ParseSecretMapJSONFile (defaults to ":").
	Separator string
}

// SecretSource resolves mapping (configKey -> secretRef) through store using ctx,
// deduplicating repeated refs inside one call. Backend errors always fail closed.
func SecretSource(ctx context.Context, mapping map[string]string, store SecretStore, opts SecretProviderOptions) (Source, error) {
	if isNilInterface(ctx) {
		return Source{}, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return Source{}, err
	}
	if isNilInterface(store) {
		return Source{}, fmt.Errorf("%w: nil secret store", ErrSecretBackend)
	}
	behavior := opts.MissingBehavior
	if behavior == "" {
		behavior = MissingSecretSkip
	}
	if behavior != MissingSecretSkip && behavior != MissingSecretFail {
		return Source{}, fmt.Errorf("%w: invalid missing secret behavior %q", ErrInvalidSource, behavior)
	}
	name := opts.Name
	if name == "" {
		name = "secrets"
	} else if strings.TrimSpace(name) == "" {
		return Source{}, fmt.Errorf("%w: blank secret source name", ErrInvalidSource)
	}

	keys := make([]string, 0, len(mapping))
	for k := range mapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	resolved := make(map[string]string, len(keys))
	cache := make(map[string]string)
	missing := make(map[string]bool)

	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return Source{}, err
		}
		if strings.TrimSpace(k) == "" {
			return Source{}, fmt.Errorf("%w: empty configuration key", ErrSecretInvalidMap)
		}
		ref := mapping[k]
		if strings.TrimSpace(ref) == "" {
			return Source{}, fmt.Errorf("%w: empty secret reference for configuration %s", ErrSecretInvalidMap, k)
		}
		if missing[ref] {
			if behavior == MissingSecretFail {
				return Source{}, fmt.Errorf("missing secret for configuration %s (ref %q): %w", k, ref, ErrSecretNotFound)
			}
			continue
		}
		if val, hit := cache[ref]; hit {
			resolved[k] = val
			continue
		}
		val, err := store.Get(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrSecretNotFound) {
				missing[ref] = true
				if behavior == MissingSecretFail {
					return Source{}, fmt.Errorf("missing secret for configuration %s (ref %q): %w", k, ref, ErrSecretNotFound)
				}
				continue
			}
			return Source{}, fmt.Errorf("%w: configuration %s (ref %q): %w", ErrSecretBackend, k, ref, err)
		}
		cache[ref] = val
		resolved[k] = val
	}

	return Source{Name: name, Values: resolved}, nil
}

// SecretFileSource parses mapFile as a secret mapping JSON/JSONC document and
// resolves it via SecretSource.
func SecretFileSource(ctx context.Context, mapFile string, store SecretStore, opts SecretProviderOptions) (Source, error) {
	if isNilInterface(ctx) {
		return Source{}, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return Source{}, err
	}
	name := opts.Name
	if name == "" {
		name = "secrets"
	} else if strings.TrimSpace(name) == "" {
		return Source{}, fmt.Errorf("%w: blank secret source name", ErrInvalidSource)
	}
	mapping, err := ParseSecretMapJSONFile(mapFile, SecretMapOptions{Separator: opts.Separator})
	if err != nil {
		if opts.OptionalFile && errors.Is(err, os.ErrNotExist) {
			return Source{Name: name, Values: map[string]string{}}, nil
		}
		return Source{}, err
	}
	return SecretSource(ctx, mapping, store, opts)
}

type secretProvider struct {
	mapping map[string]string
	store   SecretStore
	opts    SecretProviderOptions
}

func (p secretProvider) Name() string {
	if p.opts.Name != "" {
		return p.opts.Name
	}
	return "secrets"
}

func (p secretProvider) Load(ctx context.Context) (map[string]string, error) {
	src, err := SecretSource(ctx, p.mapping, p.store, p.opts)
	if err != nil {
		return nil, err
	}
	return src.Values, nil
}

// SecretProvider adapts a defensively copied mapping and SecretStore into a SourceProvider.
func SecretProvider(mapping map[string]string, store SecretStore, opts SecretProviderOptions) SourceProvider {
	return secretProvider{mapping: maps.Clone(mapping), store: store, opts: opts}
}

type secretFileProvider struct {
	mapFile string
	store   SecretStore
	opts    SecretProviderOptions
}

func (p secretFileProvider) Name() string {
	if p.opts.Name != "" {
		return p.opts.Name
	}
	return "secrets:" + p.mapFile
}

func (p secretFileProvider) Load(ctx context.Context) (map[string]string, error) {
	src, err := SecretFileSource(ctx, p.mapFile, p.store, p.opts)
	if err != nil {
		return nil, err
	}
	return src.Values, nil
}

// SecretFileProvider adapts a secret mapping JSON/JSONC file and SecretStore into a SourceProvider.
func SecretFileProvider(mapFile string, store SecretStore, opts SecretProviderOptions) SourceProvider {
	return secretFileProvider{mapFile: mapFile, store: store, opts: opts}
}

// MapStore is a concurrency-safe in-memory SecretStore suitable for tests and composition.
type MapStore struct {
	mu     sync.RWMutex
	values map[string]string
}

// NewMapStore creates a MapStore initialized with a defensive copy of initial.
func NewMapStore(initial map[string]string) *MapStore {
	copied := make(map[string]string, len(initial))
	for k, v := range initial {
		copied[k] = v
	}
	return &MapStore{values: copied}
}

func (s *MapStore) Get(ctx context.Context, ref string) (string, error) {
	if isNilInterface(ctx) {
		return "", fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validateSecretRef(ref); err != nil {
		return "", err
	}
	s.mu.RLock()
	val, ok := s.values[ref]
	s.mu.RUnlock()
	if !ok {
		return "", ErrSecretNotFound
	}
	return val, nil
}

func (s *MapStore) Set(ctx context.Context, ref, value string) error {
	if isNilInterface(ctx) {
		return fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	s.mu.Lock()
	if s.values == nil {
		s.values = make(map[string]string)
	}
	s.values[ref] = value
	s.mu.Unlock()
	return nil
}

func (s *MapStore) Delete(ctx context.Context, ref string) (bool, error) {
	if isNilInterface(ctx) {
		return false, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := validateSecretRef(ref); err != nil {
		return false, err
	}
	s.mu.Lock()
	_, ok := s.values[ref]
	delete(s.values, ref)
	s.mu.Unlock()
	return ok, nil
}

func (s *MapStore) Clear(ctx context.Context) error {
	if isNilInterface(ctx) {
		return fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	clear(s.values)
	s.mu.Unlock()
	return nil
}

func (s *MapStore) List(ctx context.Context) ([]string, error) {
	if isNilInterface(ctx) {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	keys := make([]string, 0, len(s.values))
	for k := range s.values {
		keys = append(keys, k)
	}
	s.mu.RUnlock()
	sort.Strings(keys)
	return keys, nil
}

// ChainStore queries multiple SecretStores in order. It falls through only on
// ErrSecretNotFound; any other backend error fails closed immediately.
type ChainStore struct {
	stores []SecretStore
}

// NewChainStore constructs a ChainStore from one or more non-nil stores.
func NewChainStore(stores ...SecretStore) (*ChainStore, error) {
	if len(stores) == 0 {
		return nil, fmt.Errorf("%w: at least one secret store is required", ErrInvalidSource)
	}
	copied := make([]SecretStore, len(stores))
	for i, s := range stores {
		if isNilInterface(s) {
			return nil, fmt.Errorf("%w: secret store[%d] is nil", ErrInvalidSource, i)
		}
		copied[i] = s
	}
	return &ChainStore{stores: copied}, nil
}

func (c *ChainStore) Get(ctx context.Context, ref string) (string, error) {
	if isNilInterface(ctx) {
		return "", fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	for _, s := range c.stores {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		val, err := s.Get(ctx, ref)
		if err == nil {
			return val, nil
		}
		if !errors.Is(err, ErrSecretNotFound) {
			return "", err
		}
	}
	return "", ErrSecretNotFound
}

// RouterStore dispatches "scheme://ref" lookups to a registered SecretStore and
// delegates scheme-less references to an optional defaultStore. Unknown schemes
// fail closed with ErrSecretUnknownScheme.
type RouterStore struct {
	routes       map[string]SecretStore
	defaultStore SecretStore
}

// NewRouterStore validates RFC 3986 scheme names (lowercased) and creates a RouterStore.
func NewRouterStore(routes map[string]SecretStore, defaultStore SecretStore) (*RouterStore, error) {
	if len(routes) == 0 && isNilInterface(defaultStore) {
		return nil, fmt.Errorf("%w: router requires at least one route or default store", ErrInvalidSource)
	}
	normalized := make(map[string]SecretStore, len(routes))
	for rawScheme, store := range routes {
		if !isValidScheme(rawScheme) {
			return nil, fmt.Errorf("%w: invalid scheme %q", ErrInvalidSource, rawScheme)
		}
		if isNilInterface(store) {
			return nil, fmt.Errorf("%w: nil store for scheme %q", ErrInvalidSource, rawScheme)
		}
		scheme := strings.ToLower(rawScheme)
		if _, dup := normalized[scheme]; dup {
			return nil, fmt.Errorf("%w: duplicate scheme %q", ErrInvalidSource, scheme)
		}
		normalized[scheme] = store
	}
	return &RouterStore{routes: normalized, defaultStore: defaultStore}, nil
}

func (r *RouterStore) Get(ctx context.Context, ref string) (string, error) {
	if isNilInterface(ctx) {
		return "", fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if scheme, rest, hasScheme := strings.Cut(ref, "://"); hasScheme {
		lower := strings.ToLower(scheme)
		store, ok := r.routes[lower]
		if !ok {
			return "", fmt.Errorf("%w: %q", ErrSecretUnknownScheme, scheme)
		}
		if strings.TrimSpace(rest) == "" {
			return "", fmt.Errorf("%w: empty reference after scheme %q", ErrSecretInvalidMap, scheme)
		}
		return store.Get(ctx, rest)
	}
	if isNilInterface(r.defaultStore) {
		return "", fmt.Errorf("%w: reference has no scheme and no default store is configured", ErrSecretUnknownScheme)
	}
	if err := validateSecretRef(ref); err != nil {
		return "", err
	}
	return r.defaultStore.Get(ctx, ref)
}

func isValidScheme(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isAlpha {
				return false
			}
			continue
		}
		if !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

// DirStoreOptions configures DirStore (Docker / Kubernetes mounted secret volumes).
type DirStoreOptions struct {
	// Optional treats a missing directory as empty (Get returns ErrSecretNotFound, List returns nil).
	Optional bool
	// KeepTrailingNewline preserves trailing "\r\n" or "\n".
	KeepTrailingNewline bool
	// MaxBytes caps each secret file size. Defaults to 65536 (64 KiB).
	MaxBytes int64
	// IncludeHidden permits hidden dotfiles/dot-directories inside the directory.
	IncludeHidden bool
}

// DirStore reads secrets from files inside a directory using os.OpenRoot,
// blocking path traversal and escaping symlinks while permitting in-root symlinks
// used by Kubernetes projected secret volumes.
type DirStore struct {
	dir  string
	opts DirStoreOptions
}

// NewDirStore constructs a DirStore rooted at dir.
func NewDirStore(dir string, opts DirStoreOptions) (*DirStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: empty directory path", ErrInvalidSource)
	}
	if !opts.Optional {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, fmt.Errorf("%w: directory %q: %w", ErrSecretBackend, dir, err)
		}
		_ = root.Close()
	}
	return &DirStore{dir: dir, opts: opts}, nil
}

func (s *DirStore) openRoot() (*os.Root, bool, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if s.opts.Optional && errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	return root, true, nil
}

func (s *DirStore) maxBytes() int64 {
	if s.opts.MaxBytes <= 0 {
		return defaultMaxKeyPerFileBytes
	}
	return s.opts.MaxBytes
}

func (s *DirStore) validateRelPath(ref string) (string, error) {
	if ref == "" || strings.TrimSpace(ref) == "" {
		return "", fmt.Errorf("%w: empty secret reference", ErrSecretInvalidMap)
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] < 0x20 || ref[i] == 0x7f {
			return "", fmt.Errorf("%w: control character in secret reference", ErrSecretInvalidMap)
		}
	}
	if strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, `\`) || strings.ContainsRune(ref, '\\') {
		return "", fmt.Errorf("%w: secret reference must be a relative slash path", ErrSecretInvalidMap)
	}
	if filepath.IsAbs(ref) || filepath.VolumeName(ref) != "" {
		return "", fmt.Errorf("%w: absolute secret reference rejected", ErrSecretInvalidMap)
	}
	parts := strings.Split(ref, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%w: invalid path segment in secret reference", ErrSecretInvalidMap)
		}
		if !s.opts.IncludeHidden && strings.HasPrefix(part, ".") {
			return "", fmt.Errorf("%w: hidden path segment rejected", ErrSecretInvalidMap)
		}
	}
	return filepath.FromSlash(ref), nil
}

func (s *DirStore) Get(ctx context.Context, ref string) (string, error) {
	if isNilInterface(ctx) {
		return "", fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rel, err := s.validateRelPath(ref)
	if err != nil {
		return "", err
	}
	root, ok, err := s.openRoot()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrSecretNotFound
	}
	defer root.Close()

	info, err := root.Stat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrSecretNotFound
		}
		return "", fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: target %q is not a regular file", ErrSecretBackend, ref)
	}
	return readBoundedRootFile(root, rel, s.maxBytes(), s.opts.KeepTrailingNewline)
}

func (s *DirStore) List(ctx context.Context) ([]string, error) {
	if isNilInterface(ctx) {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, ok, err := s.openRoot()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	defer root.Close()

	var refs []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		base := d.Name()
		if !s.opts.IncludeHidden && strings.HasPrefix(base, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, statErr := root.Stat(filepath.FromSlash(p))
		if statErr != nil {
			return statErr
		}
		if info.IsDir() {
			return nil
		}
		if info.Mode().IsRegular() {
			refs = append(refs, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	sort.Strings(refs)
	return refs, nil
}

// UserSecretsOptions configures UserSecretsStore (cross-platform 0600 JSON file).
type UserSecretsOptions struct {
	// Service is required and uniquely scopes the user-secrets file.
	Service string
	// BaseDir optionally overrides the default <os.UserConfigDir>/pangolin/secrets directory.
	BaseDir string
}

// UserSecretsStore stores local development secrets in a per-service 0600 JSON
// file inside the user's configuration directory, using atomic temp-file replacement
// and refusing symlinks or corrupted JSON files.
type UserSecretsStore struct {
	mu      sync.Mutex
	service string
	dir     string
	path    string
}

// NewUserSecretsStore constructs a UserSecretsStore for opts.Service.
func NewUserSecretsStore(opts UserSecretsOptions) (*UserSecretsStore, error) {
	if err := validateSecretRef(opts.Service); err != nil {
		return nil, fmt.Errorf("%w: invalid service name", ErrInvalidSource)
	}
	baseDir := opts.BaseDir
	if strings.TrimSpace(baseDir) == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil || strings.TrimSpace(cfgDir) == "" {
			return nil, fmt.Errorf("%w: cannot resolve user config directory: %w", ErrSecretBackend, err)
		}
		baseDir = filepath.Join(cfgDir, "pangolin", "secrets")
	}
	svcDir := filepath.Join(baseDir, safeServiceDirName(opts.Service))
	return &UserSecretsStore{
		service: opts.Service,
		dir:     svcDir,
		path:    filepath.Join(svcDir, "secrets.json"),
	}, nil
}

// Path returns the resolved secrets.json path for diagnostics (never contains secret values).
func (s *UserSecretsStore) Path() string { return s.path }

func safeServiceDirName(service string) string {
	var b strings.Builder
	for i := 0; i < len(service) && b.Len() < 48; i++ {
		c := service[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		default:
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), "_-")
	if slug == "" {
		slug = "app"
	}
	sum := sha256.Sum256([]byte(service))
	return slug + "-" + hex.EncodeToString(sum[:6])
}

func validateSecretRef(ref string) error {
	if ref == "" || strings.TrimSpace(ref) == "" {
		return fmt.Errorf("%w: empty secret reference", ErrSecretInvalidMap)
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] < 0x20 || ref[i] == 0x7f {
			return fmt.Errorf("%w: control character in secret reference", ErrSecretInvalidMap)
		}
	}
	return nil
}

func (s *UserSecretsStore) ensureSafePathLocked() error {
	if info, err := os.Lstat(s.dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: user secrets directory must not be a symlink", ErrSecretBackend)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if info, err := os.Lstat(s.path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: user secrets file must be a regular file, not a symlink", ErrSecretBackend)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	return nil
}

func (s *UserSecretsStore) readMapLocked() (map[string]string, error) {
	if err := s.ensureSafePathLocked(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: corrupted user secrets file (empty)", ErrSecretBackend)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
	}
	out := make(map[string]string)
	for d.More() {
		kTok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
		}
		k, ok := kTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
		}
		vTok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
		}
		v, ok := vTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
		}
		out[k] = v
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: corrupted user secrets file", ErrSecretBackend)
	}
	return out, nil
}

func (s *UserSecretsStore) writeMapLocked(data map[string]string) error {
	if err := s.ensureSafePathLocked(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(s.dir, ".secrets-*.tmp")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	cleanup = false
	return nil
}

func (s *UserSecretsStore) Get(ctx context.Context, ref string) (string, error) {
	if isNilInterface(ctx) {
		return "", fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validateSecretRef(ref); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMapLocked()
	if err != nil {
		return "", err
	}
	val, ok := m[ref]
	if !ok {
		return "", ErrSecretNotFound
	}
	return val, nil
}

func (s *UserSecretsStore) Set(ctx context.Context, ref, value string) error {
	if isNilInterface(ctx) {
		return fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateSecretRef(ref); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMapLocked()
	if err != nil {
		return err
	}
	m[ref] = value
	return s.writeMapLocked(m)
}

func (s *UserSecretsStore) Delete(ctx context.Context, ref string) (bool, error) {
	if isNilInterface(ctx) {
		return false, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := validateSecretRef(ref); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMapLocked()
	if err != nil {
		return false, err
	}
	_, existed := m[ref]
	if !existed {
		return false, nil
	}
	delete(m, ref)
	if err := s.writeMapLocked(m); err != nil {
		return false, err
	}
	return true, nil
}

func (s *UserSecretsStore) Clear(ctx context.Context) error {
	if isNilInterface(ctx) {
		return fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureSafePathLocked(); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrSecretBackend, err)
	}
	return nil
}

func (s *UserSecretsStore) List(ctx context.Context) ([]string, error) {
	if isNilInterface(ctx) {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidSource)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMapLocked()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

var (
	_ SecretStore         = (*MapStore)(nil)
	_ MutableSecretStore  = (*MapStore)(nil)
	_ ListableSecretStore = (*MapStore)(nil)
	_ SecretStore         = (*ChainStore)(nil)
	_ SecretStore         = (*RouterStore)(nil)
	_ SecretStore         = (*DirStore)(nil)
	_ ListableSecretStore = (*DirStore)(nil)
	_ SecretStore         = (*UserSecretsStore)(nil)
	_ MutableSecretStore  = (*UserSecretsStore)(nil)
	_ ListableSecretStore = (*UserSecretsStore)(nil)
)
