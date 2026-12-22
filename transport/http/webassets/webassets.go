// Package webassets validates modular web resource declarations and builds two
// strictly separated immutable kernel/vfs overlays: one public overlay for
// static files ("modules/{id}/...") and one private template overlay for Views
// and Pages ("Views/{id}/..." and "Pages/{id}/...").
//
// Precedence is fixed from lowest to highest:
// module defaults -> single optional theme -> host -> explicit dev roots.
// Every layer is walked individually before overlay assembly so shadowed path,
// type, and case-alias conflicts cannot be hidden by a higher layer.
//
// It depends only on kernel/vfs and the Go standard library.
package webassets

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

var (
	// ErrInvalidResourceID reports a resource ID failing ^[a-z][a-z0-9-]*$.
	ErrInvalidResourceID = errors.New("WEBASSETS_INVALID_RESOURCE_ID")
	// ErrDuplicateResourceID reports two modules claiming the same resource ID.
	ErrDuplicateResourceID = errors.New("WEBASSETS_DUPLICATE_RESOURCE_ID")
	// ErrInvalidOwner reports an empty or invalid trusted module owner name.
	ErrInvalidOwner = errors.New("WEBASSETS_INVALID_OWNER")
	// ErrDuplicateOwner reports the same module owner appearing more than once.
	ErrDuplicateOwner = errors.New("WEBASSETS_DUPLICATE_OWNER")
	// ErrUnknownModuleOverride reports an override targeting an undeclared module ID.
	ErrUnknownModuleOverride = errors.New("WEBASSETS_UNKNOWN_MODULE_OVERRIDE")
	// ErrInvalidSource reports a nil/typed-nil fs.FS, non-directory root, or invalid source.
	ErrInvalidSource = errors.New("WEBASSETS_INVALID_SOURCE")
	// ErrPathConflict reports duplicate entries, file-vs-dir/ancestor conflicts,
	// special files, case-variant root directories, or case-insensitive alias collisions.
	ErrPathConflict = errors.New("WEBASSETS_PATH_CONFLICT")
	// ErrInvalidOverride reports malformed or duplicate override layer configuration.
	ErrInvalidOverride = errors.New("WEBASSETS_INVALID_OVERRIDE")
	// ErrCollectorSealed reports adding or visiting resources after Build sealed the collector.
	ErrCollectorSealed = errors.New("WEBASSETS_COLLECTOR_SEALED")
)

var resourceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

var knownRootDirs = [3]string{"wwwroot", "Views", "Pages"}

// Error describes a safe web resource assembly failure carrying owner, layer,
// logical path, and optional cause without exposing raw OS filesystem paths.
type Error struct {
	Kind   error
	Owner  string
	Layer  string
	Path   string
	Detail string
	Cause  error
}

func (e *Error) Error() string {
	if e == nil {
		return "webassets error"
	}
	parts := make([]string, 0, 5)
	if e.Kind != nil {
		parts = append(parts, e.Kind.Error())
	} else {
		parts = append(parts, "webassets error")
	}
	if e.Owner != "" {
		parts = append(parts, "owner="+e.Owner)
	}
	if e.Layer != "" {
		parts = append(parts, "layer="+e.Layer)
	}
	if e.Path != "" {
		parts = append(parts, "path="+e.Path)
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	return strings.Join(parts, ": ")
}

func (e *Error) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return []error{e.Kind, e.Cause}
	}
	if e.Kind != nil {
		return []error{e.Kind}
	}
	return nil
}

// Provider is the optional interface implemented by UI modules that contribute
// embedded web resources. The trusted owner is always supplied by the host.
type Provider interface {
	Resources() (id string, fsys fs.FS, err error)
}

// ModuleSource pairs a host-trusted module owner with its declared resource ID
// and source filesystem.
type ModuleSource struct {
	Owner string
	ID    string
	FS    fs.FS
}

// Bundle holds two strictly separated immutable overlays built from one
// validated declaration set.
type Bundle struct {
	public          *vfs.Overlay
	templates       *vfs.Overlay
	moduleIDs       []string
	hasDevOverrides bool
}

// Public returns the immutable overlay containing only public static files
// ("modules/{id}/..." plus any host/theme/dev public root files).
func (b *Bundle) Public() *vfs.Overlay {
	if b == nil {
		return nil
	}
	return b.public
}

// Templates returns the immutable overlay containing only private templates
// ("Views/{id}/..." and "Pages/{id}/...").
func (b *Bundle) Templates() *vfs.Overlay {
	if b == nil {
		return nil
	}
	return b.templates
}

// ModuleIDs returns a defensive copy of declared resource IDs in build order.
func (b *Bundle) ModuleIDs() []string {
	if b == nil || len(b.moduleIDs) == 0 {
		return nil
	}
	return append([]string(nil), b.moduleIDs...)
}

// HasDevOverrides reports whether any explicit development override root was mounted.
func (b *Bundle) HasDevOverrides() bool {
	return b != nil && b.hasDevOverrides
}

// BuildOption configures BuildOrdered or Collector.Build.
type BuildOption func(*buildConfig) error

type namedLayer struct {
	layer string
	fsys  fs.FS
}

type buildConfig struct {
	hasOrder   bool
	order      []string
	hasTheme   bool
	theme      namedLayer
	hasHost    bool
	host       namedLayer
	hasDevPub  bool
	devPublic  fs.FS
	hasDevView bool
	devViews   fs.FS
	hasDevPage bool
	devPages   fs.FS
	hasDevSet  bool
}

// WithModuleOrder overrides the module ordering used by BuildOrdered.
// Every entry must be unique and non-empty, and every source owner must appear in order.
func WithModuleOrder(order []string) BuildOption {
	return func(c *buildConfig) error {
		if c.hasOrder {
			return &Error{Kind: ErrInvalidOverride, Detail: "module order already configured"}
		}
		seen := make(map[string]struct{}, len(order))
		copied := make([]string, len(order))
		for i, name := range order {
			if strings.TrimSpace(name) == "" {
				return &Error{Kind: ErrInvalidOwner, Detail: "empty owner in module order"}
			}
			if _, dup := seen[name]; dup {
				return &Error{Kind: ErrDuplicateOwner, Owner: name, Detail: "duplicate owner in module order"}
			}
			seen[name] = struct{}{}
			copied[i] = name
		}
		c.hasOrder = true
		c.order = copied
		return nil
	}
}

// WithTheme configures the single optional theme override layer containing any
// subset of wwwroot, Views, and Pages directories.
func WithTheme(layer string, fsys fs.FS) BuildOption {
	return func(c *buildConfig) error {
		if c.hasTheme {
			return &Error{Kind: ErrInvalidOverride, Layer: "theme", Detail: "only one theme override layer is permitted"}
		}
		if isNilFS(fsys) {
			return &Error{Kind: ErrInvalidSource, Layer: "theme", Detail: "theme filesystem is nil"}
		}
		if strings.TrimSpace(layer) == "" {
			layer = "theme"
		}
		c.hasTheme = true
		c.theme = namedLayer{layer: layer, fsys: fsys}
		return nil
	}
}

// WithHost configures the host override layer containing any subset of wwwroot,
// Views, and Pages directories.
func WithHost(layer string, fsys fs.FS) BuildOption {
	return func(c *buildConfig) error {
		if c.hasHost {
			return &Error{Kind: ErrInvalidOverride, Layer: "host", Detail: "host override layer already configured"}
		}
		if isNilFS(fsys) {
			return &Error{Kind: ErrInvalidSource, Layer: "host", Detail: "host filesystem is nil"}
		}
		if strings.TrimSpace(layer) == "" {
			layer = "host"
		}
		c.hasHost = true
		c.host = namedLayer{layer: layer, fsys: fsys}
		return nil
	}
}

// WithDevPublic mounts an explicit, already-isolated public root filesystem
// (such as devRoots.PublicFS().FS()) directly at the public overlay root.
func WithDevPublic(fsys fs.FS) BuildOption {
	return func(c *buildConfig) error {
		if c.hasDevPub {
			return &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: "wwwroot", Detail: "dev public override already configured"}
		}
		if isNilFS(fsys) {
			return &Error{Kind: ErrInvalidSource, Layer: "dev", Path: "wwwroot", Detail: "dev public filesystem is nil"}
		}
		c.hasDevPub = true
		c.devPublic = fsys
		return nil
	}
}

// WithDevViews mounts an explicit, already-isolated Views filesystem at "Views".
func WithDevViews(fsys fs.FS) BuildOption {
	return func(c *buildConfig) error {
		if c.hasDevView {
			return &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: "Views", Detail: "dev Views override already configured"}
		}
		if isNilFS(fsys) {
			return &Error{Kind: ErrInvalidSource, Layer: "dev", Path: "Views", Detail: "dev Views filesystem is nil"}
		}
		c.hasDevView = true
		c.devViews = fsys
		return nil
	}
}

// WithDevPages mounts an explicit, already-isolated Pages filesystem at "Pages".
func WithDevPages(fsys fs.FS) BuildOption {
	return func(c *buildConfig) error {
		if c.hasDevPage {
			return &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: "Pages", Detail: "dev Pages override already configured"}
		}
		if isNilFS(fsys) {
			return &Error{Kind: ErrInvalidSource, Layer: "dev", Path: "Pages", Detail: "dev Pages filesystem is nil"}
		}
		c.hasDevPage = true
		c.devPages = fsys
		return nil
	}
}

// WithDevRoots attaches all non-nil roots opened by OpenDevRoots.
func WithDevRoots(roots *DevRoots) BuildOption {
	return func(c *buildConfig) error {
		if roots == nil {
			return &Error{Kind: ErrInvalidOverride, Layer: "dev", Detail: "dev roots handle is nil"}
		}
		if c.hasDevSet || c.hasDevPub || c.hasDevView || c.hasDevPage {
			return &Error{Kind: ErrInvalidOverride, Layer: "dev", Detail: "dev overrides already configured"}
		}
		c.hasDevSet = true
		if r := roots.PublicFS(); r != nil {
			c.hasDevPub = true
			c.devPublic = r
		}
		if r := roots.ViewsFS(); r != nil {
			c.hasDevView = true
			c.devViews = r
		}
		if r := roots.PagesFS(); r != nil {
			c.hasDevPage = true
			c.devPages = r
		}
		return nil
	}
}

// Collector gathers module resource declarations in one pass (for example via
// runtime.StartRootWithVisitor) and seals on Build.
type Collector struct {
	mu      sync.Mutex
	sealed  bool
	order   []string
	seen    map[string]struct{}
	sources []ModuleSource
}

// NewCollector returns a fresh Collector scoped to one startup attempt.
func NewCollector() *Collector {
	return &Collector{
		seen: map[string]struct{}{},
	}
}

// Visit implements the kernel/runtime.RootVisitor signature without importing
// kernel/runtime. It records owner in topological order, skips modules that do
// not implement Provider, and validates declarations immediately.
func (c *Collector) Visit(ctx context.Context, owner string, instance any) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if c == nil {
		return &Error{Kind: ErrInvalidSource, Detail: "collector is nil"}
	}
	if strings.TrimSpace(owner) == "" {
		return &Error{Kind: ErrInvalidOwner, Detail: "empty module owner"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sealed {
		return &Error{Kind: ErrCollectorSealed, Owner: owner, Detail: "collector is already sealed"}
	}
	if _, dup := c.seen[owner]; dup {
		return &Error{Kind: ErrDuplicateOwner, Owner: owner, Detail: "module owner already visited"}
	}
	c.seen[owner] = struct{}{}
	c.order = append(c.order, owner)

	if isNilValue(instance) {
		return &Error{Kind: ErrInvalidSource, Owner: owner, Detail: "module instance is nil"}
	}
	prov, ok := instance.(Provider)
	if !ok {
		return nil
	}
	id, fsys, err := prov.Resources()
	if err != nil {
		return &Error{Kind: ErrInvalidSource, Owner: owner, Layer: owner, Detail: "Resources() failed", Cause: err}
	}
	if !resourceIDPattern.MatchString(id) {
		return &Error{Kind: ErrInvalidResourceID, Owner: owner, Layer: owner, Path: id, Detail: "resource ID must match ^[a-z][a-z0-9-]*$"}
	}
	if isNilFS(fsys) {
		return &Error{Kind: ErrInvalidSource, Owner: owner, Layer: owner, Path: id, Detail: "resource filesystem is nil"}
	}
	c.sources = append(c.sources, ModuleSource{Owner: owner, ID: id, FS: fsys})
	return nil
}

// Add registers an explicit ModuleSource without a runtime visitor.
func (c *Collector) Add(owner, id string, fsys fs.FS) error {
	if c == nil {
		return &Error{Kind: ErrInvalidSource, Detail: "collector is nil"}
	}
	if strings.TrimSpace(owner) == "" {
		return &Error{Kind: ErrInvalidOwner, Detail: "empty module owner"}
	}
	if !resourceIDPattern.MatchString(id) {
		return &Error{Kind: ErrInvalidResourceID, Owner: owner, Layer: owner, Path: id, Detail: "resource ID must match ^[a-z][a-z0-9-]*$"}
	}
	if isNilFS(fsys) {
		return &Error{Kind: ErrInvalidSource, Owner: owner, Layer: owner, Path: id, Detail: "resource filesystem is nil"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sealed {
		return &Error{Kind: ErrCollectorSealed, Owner: owner, Detail: "collector is already sealed"}
	}
	if _, dup := c.seen[owner]; dup {
		return &Error{Kind: ErrDuplicateOwner, Owner: owner, Detail: "module owner already registered"}
	}
	c.seen[owner] = struct{}{}
	c.order = append(c.order, owner)
	c.sources = append(c.sources, ModuleSource{Owner: owner, ID: id, FS: fsys})
	return nil
}

// Build seals the collector and produces two separated immutable overlays.
func (c *Collector) Build(opts ...BuildOption) (*Bundle, error) {
	if c == nil {
		return nil, &Error{Kind: ErrInvalidSource, Detail: "collector is nil"}
	}
	c.mu.Lock()
	if c.sealed {
		c.mu.Unlock()
		return nil, &Error{Kind: ErrCollectorSealed, Detail: "collector is already sealed"}
	}
	c.sealed = true
	sources := append([]ModuleSource(nil), c.sources...)
	order := append([]string(nil), c.order...)
	c.mu.Unlock()

	allOpts := make([]BuildOption, 0, len(opts)+1)
	allOpts = append(allOpts, WithModuleOrder(order))
	allOpts = append(allOpts, opts...)
	return BuildOrdered(sources, allOpts...)
}

type pathKind uint8

const (
	kindFile pathKind = 1
	kindDir  pathKind = 2
)

type pathIndex struct {
	entries map[string]pathKind
	lower   map[string]string // lowercase logical path -> canonical logical path
}

func newPathIndex() *pathIndex {
	return &pathIndex{
		entries: map[string]pathKind{},
		lower:   map[string]string{},
	}
}

func (idx *pathIndex) record(owner, layer, logical string, kind pathKind) error {
	if logical == "" || logical == "." {
		return nil
	}
	// Ensure no parent segment is already a regular file and check case aliases.
	parts := strings.Split(logical, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if prevKind, exists := idx.entries[parent]; exists && prevKind != kindDir {
			return &Error{
				Kind:   ErrPathConflict,
				Owner:  owner,
				Layer:  layer,
				Path:   logical,
				Detail: "parent path is a regular file",
			}
		}
		if err := idx.recordCase(owner, layer, parent); err != nil {
			return err
		}
		idx.entries[parent] = kindDir
	}
	if err := idx.recordCase(owner, layer, logical); err != nil {
		return err
	}
	if prevKind, exists := idx.entries[logical]; exists && prevKind != kind {
		return &Error{
			Kind:   ErrPathConflict,
			Owner:  owner,
			Layer:  layer,
			Path:   logical,
			Detail: "file collides with directory at the same logical path",
		}
	}
	idx.entries[logical] = kind
	return nil
}

func (idx *pathIndex) recordCase(owner, layer, logical string) error {
	low := strings.ToLower(logical)
	if prev, exists := idx.lower[low]; exists && prev != logical {
		return &Error{
			Kind:   ErrPathConflict,
			Owner:  owner,
			Layer:  layer,
			Path:   logical,
			Detail: fmt.Sprintf("case-insensitive alias conflicts with %q", prev),
		}
	}
	idx.lower[low] = logical
	return nil
}

// BuildOrdered validates sources and optional override layers individually and
// builds strictly separated immutable Public and Templates overlays.
func BuildOrdered(sources []ModuleSource, opts ...BuildOption) (*Bundle, error) {
	cfg := buildConfig{}
	for _, opt := range opts {
		if opt == nil {
			return nil, &Error{Kind: ErrInvalidOverride, Detail: "nil build option"}
		}
		if err := opt(&cfg); err != nil {
			return nil, err
		}
	}

	byOwner := make(map[string]ModuleSource, len(sources))
	idOwners := make(map[string]string, len(sources))
	defaultOrder := make([]string, 0, len(sources))
	for _, src := range sources {
		if strings.TrimSpace(src.Owner) == "" {
			return nil, &Error{Kind: ErrInvalidOwner, Detail: "module source has empty owner"}
		}
		if _, dup := byOwner[src.Owner]; dup {
			return nil, &Error{Kind: ErrDuplicateOwner, Owner: src.Owner, Detail: "duplicate module source owner"}
		}
		if !resourceIDPattern.MatchString(src.ID) {
			return nil, &Error{Kind: ErrInvalidResourceID, Owner: src.Owner, Layer: src.Owner, Path: src.ID, Detail: "resource ID must match ^[a-z][a-z0-9-]*$"}
		}
		if prevOwner, dup := idOwners[src.ID]; dup {
			return nil, &Error{
				Kind:   ErrDuplicateResourceID,
				Owner:  src.Owner,
				Layer:  src.Owner,
				Path:   src.ID,
				Detail: fmt.Sprintf("resource ID already declared by %s", prevOwner),
			}
		}
		if isNilFS(src.FS) {
			return nil, &Error{Kind: ErrInvalidSource, Owner: src.Owner, Layer: src.Owner, Path: src.ID, Detail: "module source filesystem is nil"}
		}
		byOwner[src.Owner] = src
		idOwners[src.ID] = src.Owner
		defaultOrder = append(defaultOrder, src.Owner)
	}

	order := defaultOrder
	if cfg.hasOrder {
		inOrder := make(map[string]struct{}, len(cfg.order))
		for _, name := range cfg.order {
			inOrder[name] = struct{}{}
		}
		for owner := range byOwner {
			if _, ok := inOrder[owner]; !ok {
				return nil, &Error{Kind: ErrInvalidOwner, Owner: owner, Detail: "source owner is absent from module order"}
			}
		}
		order = cfg.order
	}

	pubMounts := map[string][]vfs.MountSpec{}
	tmplMounts := map[string][]vfs.MountSpec{}
	pubIdx := newPathIndex()
	tmplIdx := newPathIndex()
	var moduleIDs []string

	// Layer 1: module defaults in stable topological order.
	for _, owner := range order {
		src, ok := byOwner[owner]
		if !ok {
			continue
		}
		moduleIDs = append(moduleIDs, src.ID)
		if err := checkRootDirCaseVariants(src.Owner, src.Owner, src.FS); err != nil {
			return nil, err
		}
		for _, dir := range knownRootDirs {
			sub, exists, err := openOptionalRootDir(src.Owner, src.Owner, src.FS, dir)
			if err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
			if dir == "wwwroot" {
				prefix := "modules/" + src.ID
				if err := scanLayer(src.Owner, src.Owner, sub, prefix, nil, pubIdx, false); err != nil {
					return nil, err
				}
				pubMounts[owner] = append(pubMounts[owner], vfs.MountSpec{Layer: src.ID, Prefix: prefix, FS: sub})
			} else {
				prefix := dir + "/" + src.ID
				if err := scanLayer(src.Owner, src.Owner, sub, prefix, nil, tmplIdx, false); err != nil {
					return nil, err
				}
				tmplMounts[owner] = append(tmplMounts[owner], vfs.MountSpec{Layer: src.ID, Prefix: prefix, FS: sub})
			}
		}
	}

	// Layers 2 & 3: single optional theme, then host.
	var pubOverrides []vfs.MountSpec
	var tmplOverrides []vfs.MountSpec

	mountBundleOverride := func(nl namedLayer) error {
		if err := checkRootDirCaseVariants("host", nl.layer, nl.fsys); err != nil {
			return err
		}
		for _, dir := range knownRootDirs {
			sub, exists, err := openOptionalRootDir("host", nl.layer, nl.fsys, dir)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if dir == "wwwroot" {
				if err := scanLayer("host", nl.layer, sub, "", idOwners, pubIdx, true); err != nil {
					return err
				}
				pubOverrides = append(pubOverrides, vfs.MountSpec{Layer: nl.layer, Prefix: "", FS: sub})
			} else {
				if err := scanLayer("host", nl.layer, sub, dir, idOwners, tmplIdx, true); err != nil {
					return err
				}
				tmplOverrides = append(tmplOverrides, vfs.MountSpec{Layer: nl.layer, Prefix: dir, FS: sub})
			}
		}
		return nil
	}

	if cfg.hasTheme {
		if err := mountBundleOverride(cfg.theme); err != nil {
			return nil, err
		}
	}
	if cfg.hasHost {
		if err := mountBundleOverride(cfg.host); err != nil {
			return nil, err
		}
	}

	// Layer 4: explicit, individually isolated dev roots.
	if cfg.hasDevPub {
		if err := scanLayer("dev", "dev", cfg.devPublic, "", idOwners, pubIdx, true); err != nil {
			return nil, err
		}
		pubOverrides = append(pubOverrides, vfs.MountSpec{Layer: "dev", Prefix: "", FS: cfg.devPublic})
	}
	if cfg.hasDevView {
		if err := scanLayer("dev", "dev", cfg.devViews, "Views", idOwners, tmplIdx, true); err != nil {
			return nil, err
		}
		tmplOverrides = append(tmplOverrides, vfs.MountSpec{Layer: "dev", Prefix: "Views", FS: cfg.devViews})
	}
	if cfg.hasDevPage {
		if err := scanLayer("dev", "dev", cfg.devPages, "Pages", idOwners, tmplIdx, true); err != nil {
			return nil, err
		}
		tmplOverrides = append(tmplOverrides, vfs.MountSpec{Layer: "dev", Prefix: "Pages", FS: cfg.devPages})
	}

	pubOverlay, err := vfs.BuildOrdered(order, pubMounts, pubOverrides...)
	if err != nil {
		return nil, &Error{Kind: ErrInvalidSource, Layer: "public", Detail: "failed to build public overlay", Cause: err}
	}
	tmplOverlay, err := vfs.BuildOrdered(order, tmplMounts, tmplOverrides...)
	if err != nil {
		return nil, &Error{Kind: ErrInvalidSource, Layer: "templates", Detail: "failed to build template overlay", Cause: err}
	}
	return &Bundle{
		public:          pubOverlay,
		templates:       tmplOverlay,
		moduleIDs:       moduleIDs,
		hasDevOverrides: cfg.hasDevPub || cfg.hasDevView || cfg.hasDevPage,
	}, nil
}

func checkRootDirCaseVariants(owner, layer string, fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return &Error{Kind: ErrInvalidSource, Owner: owner, Layer: layer, Path: ".", Detail: "cannot read root directory", Cause: err}
	}
	seen := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		low := strings.ToLower(name)
		if prev, dup := seen[low]; dup && prev != name {
			return &Error{
				Kind:   ErrPathConflict,
				Owner:  owner,
				Layer:  layer,
				Path:   name,
				Detail: fmt.Sprintf("root entry case-alias conflicts with %q", prev),
			}
		}
		seen[low] = name
		for _, canonical := range knownRootDirs {
			if low == strings.ToLower(canonical) && name != canonical {
				return &Error{
					Kind:   ErrPathConflict,
					Owner:  owner,
					Layer:  layer,
					Path:   name,
					Detail: fmt.Sprintf("root directory must use exact casing %q", canonical),
				}
			}
		}
	}
	return nil
}

func openOptionalRootDir(owner, layer string, fsys fs.FS, dir string) (fs.FS, bool, error) {
	info, err := fs.Stat(fsys, dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, &Error{Kind: ErrInvalidSource, Owner: owner, Layer: layer, Path: dir, Detail: "cannot stat resource root", Cause: err}
	}
	if !info.IsDir() {
		return nil, false, &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: dir, Detail: "resource root must be a directory"}
	}
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		return nil, false, &Error{Kind: ErrInvalidSource, Owner: owner, Layer: layer, Path: dir, Detail: "cannot open resource subdirectory", Cause: err}
	}
	return sub, true, nil
}

func scanLayer(owner, layer string, fsys fs.FS, prefix string, knownIDs map[string]string, globalIdx *pathIndex, isOverride bool) error {
	localSeen := map[string]struct{}{}
	return fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return &Error{Kind: ErrInvalidSource, Owner: owner, Layer: layer, Path: joinLogical(prefix, rel), Detail: "cannot traverse resource layer", Cause: walkErr}
		}
		if rel == "." {
			return nil
		}
		if strings.ContainsAny(rel, "\\\x00") || !fs.ValidPath(rel) {
			return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: joinLogical(prefix, rel), Detail: "invalid logical path"}
		}
		logical := joinLogical(prefix, rel)
		if _, dup := localSeen[logical]; dup {
			return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "duplicate entry within layer"}
		}
		localSeen[logical] = struct{}{}

		// Enforce declared module ID ownership on override layers:
		// - Public overrides: modules/<id>/... must target a known module ID directory.
		// - Template overrides: Views/<id>/... and Pages/<id>/... must target a known module ID directory.
		if isOverride {
			if err := checkOverrideModuleScope(owner, layer, prefix, rel, logical, d.IsDir(), knownIDs); err != nil {
				return err
			}
		}

		// Reject special files (symlinks, sockets, devices, FIFOs) by inspecting mode type bits.
		mode := d.Type()
		if mode.IsDir() {
			return globalIdx.record(owner, layer, logical, kindDir)
		}
		if !mode.IsRegular() {
			return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "non-regular special file is not permitted"}
		}
		return globalIdx.record(owner, layer, logical, kindFile)
	})
}

func checkOverrideModuleScope(owner, layer, prefix, rel, logical string, isDir bool, knownIDs map[string]string) error {
	if prefix == "" {
		// Public override root: standalone site files outside modules/ are allowed.
		firstSeg, _, _ := strings.Cut(rel, "/")
		if strings.EqualFold(firstSeg, "modules") && firstSeg != "modules" {
			return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "modules directory must use lowercase exact casing"}
		}
		if rel == "modules" {
			if !isDir {
				return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "modules must be a directory"}
			}
			return nil
		}
		if strings.HasPrefix(rel, "modules/") {
			rest := strings.TrimPrefix(rel, "modules/")
			id, _, hasSlash := strings.Cut(rest, "/")
			if _, ok := knownIDs[id]; !ok {
				return &Error{Kind: ErrUnknownModuleOverride, Owner: owner, Layer: layer, Path: logical, Detail: "override targets undeclared module ID"}
			}
			if !hasSlash && !isDir {
				return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "module override root must be a directory"}
			}
		}
		return nil
	}
	// Template override root ("Views" or "Pages"): every top-level entry must be a declared module ID directory.
	id, _, hasSlash := strings.Cut(rel, "/")
	if _, ok := knownIDs[id]; !ok {
		return &Error{Kind: ErrUnknownModuleOverride, Owner: owner, Layer: layer, Path: logical, Detail: "template override targets undeclared module ID"}
	}
	if !hasSlash && !isDir {
		return &Error{Kind: ErrPathConflict, Owner: owner, Layer: layer, Path: logical, Detail: "template module override root must be a directory"}
	}
	return nil
}

func joinLogical(prefix, rel string) string {
	if rel == "" || rel == "." {
		return prefix
	}
	if prefix == "" {
		return rel
	}
	return path.Join(prefix, rel)
}

func isNilFS(fsys fs.FS) bool {
	return isNilValue(fsys)
}

func isNilValue(v any) bool {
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
