package webassets

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// DevRootsConfig holds explicit host-authorized filesystem directories for
// development overrides. It is a pure value struct suitable for binding with
// kernel/options.Add.
type DevRootsConfig struct {
	PublicDir string
	ViewsDir  string
	PagesDir  string
}

// Clone returns an isolated copy of c.
func (c DevRootsConfig) Clone() DevRootsConfig {
	return c
}

// Validate checks that configured development directory paths contain no NUL
// bytes and do not duplicate or overlap each other.
func (c DevRootsConfig) Validate() error {
	entries := []struct {
		label string
		raw   string
	}{
		{"public_dir", c.PublicDir},
		{"views_dir", c.ViewsDir},
		{"pages_dir", c.PagesDir},
	}
	var resolved []struct {
		label string
		path  string
	}
	for _, e := range entries {
		if strings.TrimSpace(e.raw) == "" {
			continue
		}
		if strings.ContainsRune(e.raw, '\x00') {
			return &Error{
				Kind:   ErrInvalidOverride,
				Layer:  "dev",
				Path:   e.label,
				Detail: "development root path contains NUL byte",
			}
		}
		abs, err := filepath.Abs(e.raw)
		if err != nil {
			return &Error{
				Kind:   ErrInvalidOverride,
				Layer:  "dev",
				Path:   e.label,
				Detail: "development root path cannot be resolved",
				Cause:  err,
			}
		}
		resolved = append(resolved, struct {
			label string
			path  string
		}{label: e.label, path: normalizeForOverlap(abs)})
	}
	for i := 0; i < len(resolved); i++ {
		for j := i + 1; j < len(resolved); j++ {
			if dirsOverlap(resolved[i].path, resolved[j].path) {
				return &Error{
					Kind:   ErrInvalidOverride,
					Layer:  "dev",
					Path:   resolved[i].label + "," + resolved[j].label,
					Detail: "development root directories must not overlap",
				}
			}
		}
	}
	return nil
}

// DevRoots owns independent os.Root handles for explicit development override
// directories. The outer assembler owns closing DevRoots after startup failure
// or host stop.
type DevRoots struct {
	mu     sync.Mutex
	closed bool
	public *os.Root
	views  *os.Root
	pages  *os.Root
	order  []openedRoot
}

type openedRoot struct {
	label string
	root  *os.Root
}

// OpenDevRoots validates cfg, confirms no two directories overlap after
// symlink resolution, and opens an independent os.Root for each configured
// directory. On partial failure already-opened roots are closed in reverse order.
func OpenDevRoots(cfg DevRootsConfig) (*DevRoots, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	targets := []struct {
		label string
		dir   string
	}{
		{"public_dir", strings.TrimSpace(cfg.PublicDir)},
		{"views_dir", strings.TrimSpace(cfg.ViewsDir)},
		{"pages_dir", strings.TrimSpace(cfg.PagesDir)},
	}
	var canonical []struct {
		label string
		abs   string
		real  string
	}
	for _, t := range targets {
		if t.dir == "" {
			continue
		}
		abs, err := filepath.Abs(t.dir)
		if err != nil {
			return nil, &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: t.label, Detail: "cannot resolve directory", Cause: err}
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: t.label, Detail: "directory unavailable", Cause: err}
		}
		if !info.IsDir() {
			return nil, &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: t.label, Detail: "configured root is not a directory"}
		}
		realPath, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: t.label, Detail: "cannot resolve symlinks", Cause: err}
		}
		canonical = append(canonical, struct {
			label string
			abs   string
			real  string
		}{label: t.label, abs: abs, real: normalizeForOverlap(realPath)})
	}
	for i := 0; i < len(canonical); i++ {
		for j := i + 1; j < len(canonical); j++ {
			if dirsOverlap(canonical[i].real, canonical[j].real) {
				return nil, &Error{
					Kind:   ErrInvalidOverride,
					Layer:  "dev",
					Path:   canonical[i].label + "," + canonical[j].label,
					Detail: "development root directories overlap after symlink resolution",
				}
			}
		}
	}

	dr := &DevRoots{}
	for _, c := range canonical {
		r, err := os.OpenRoot(c.abs)
		if err != nil {
			closeErr := dr.Close()
			openErr := &Error{Kind: ErrInvalidOverride, Layer: "dev", Path: c.label, Detail: "cannot open os.Root", Cause: err}
			if closeErr != nil {
				return nil, fmt.Errorf("%w: %v", openErr, closeErr)
			}
			return nil, openErr
		}
		dr.order = append(dr.order, openedRoot{label: c.label, root: r})
		switch c.label {
		case "public_dir":
			dr.public = r
		case "views_dir":
			dr.views = r
		case "pages_dir":
			dr.pages = r
		}
	}
	return dr, nil
}

// PublicFS returns the isolated fs.FS for the configured public directory, or nil.
func (d *DevRoots) PublicFS() fs.FS {
	if d == nil || d.public == nil {
		return nil
	}
	return d.public.FS()
}

// ViewsFS returns the isolated fs.FS for the configured Views directory, or nil.
func (d *DevRoots) ViewsFS() fs.FS {
	if d == nil || d.views == nil {
		return nil
	}
	return d.views.FS()
}

// PagesFS returns the isolated fs.FS for the configured Pages directory, or nil.
func (d *DevRoots) PagesFS() fs.FS {
	if d == nil || d.pages == nil {
		return nil
	}
	return d.pages.FS()
}

// Close closes every opened os.Root exactly once in reverse open order.
func (d *DevRoots) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	var errs []error
	for i := len(d.order) - 1; i >= 0; i-- {
		if err := d.order[i].root.Close(); err != nil {
			errs = append(errs, &Error{
				Kind:   ErrInvalidOverride,
				Layer:  "dev",
				Path:   d.order[i].label,
				Detail: "failed to close os.Root",
				Cause:  err,
			})
		}
	}
	d.public = nil
	d.views = nil
	d.pages = nil
	d.order = nil
	if len(errs) == 1 {
		return errs[0]
	}
	if len(errs) > 1 {
		joined := errs[0]
		for _, err := range errs[1:] {
			joined = fmt.Errorf("%w; %w", joined, err)
		}
		return joined
	}
	return nil
}

func normalizeForOverlap(p string) string {
	cleaned := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func dirsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	return isPathWithin(a, b) || isPathWithin(b, a)
}

func isPathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
