// Package vfs provides a thin, immutable, stdlib-only io/fs.FS overlay for
// modular embedded resources. Modules mount their embed.FS under a virtual
// prefix in Module DAG topological order; later mounts override earlier mounts
// on Open/ReadFile, while OpenAll/ReadAll return matching layers from base to
// override for key-level merging (e.g. localization or templates). Development
// overrides can mount os.DirFS on top without changing module code.
package vfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"reflect"
	"sort"
	"strings"
	"time"
)

var (
	// ErrInvalidPrefix reports a mount prefix that violates io/fs path rules
	// or attempts path traversal.
	ErrInvalidPrefix = errors.New("VFS_INVALID_PREFIX")
	// ErrNilFS reports a mount with a nil fs.FS.
	ErrNilFS = errors.New("VFS_NIL_FS")
)

// MountSpec describes one mounted filesystem layer.
type MountSpec struct {
	Layer  string
	Prefix string
	FS     fs.FS
}

// LayerFile is one opened layer handle returned by Overlay.OpenAll.
// Callers are responsible for closing File.
type LayerFile struct {
	Layer  string
	Prefix string
	File   fs.File
}

// LayerData is one layer's bytes returned by Overlay.ReadAll.
type LayerData struct {
	Layer  string
	Prefix string
	Data   []byte
}

type mount struct {
	layer  string
	prefix string // "" for root, or clean relative path like "locales/identity"
	fsys   fs.FS
}

// Builder collects mounts during module configuration and seals them into an
// immutable, concurrency-safe Overlay.
type Builder struct {
	mounts []mount
}

// NewBuilder creates an empty overlay builder.
func NewBuilder() *Builder {
	return &Builder{}
}

// Mount appends fsys under prefix. Later mounts take precedence over earlier
// mounts on Open/ReadFile and appear later in OpenAll/ReadAll.
func (b *Builder) Mount(prefix string, fsys fs.FS) error {
	return b.MountLayer("", prefix, fsys)
}

func isNilFS(fsys fs.FS) bool {
	if fsys == nil {
		return true
	}
	v := reflect.ValueOf(fsys)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// MountLayer appends fsys under prefix with an explicit layer label (for
// example a module name or "dev-override").
func (b *Builder) MountLayer(layer, prefix string, fsys fs.FS) error {
	if isNilFS(fsys) {
		return fmt.Errorf("%w: mount %q requires a non-nil fs.FS", ErrNilFS, prefix)
	}
	norm, err := normalizePrefix(prefix)
	if err != nil {
		return err
	}
	b.mounts = append(b.mounts, mount{
		layer:  layer,
		prefix: norm,
		fsys:   fsys,
	})
	return nil
}

// Build seals the configured mounts into an immutable Overlay.
func (b *Builder) Build() *Overlay {
	copied := make([]mount, len(b.mounts))
	copy(copied, b.mounts)
	return &Overlay{mounts: copied}
}

// BuildOrdered assembles an Overlay by applying module mounts in the supplied
// Module DAG topological order (base dependencies first, higher-level modules
// later), followed by any explicit override mounts (such as os.DirFS in dev).
func BuildOrdered(moduleOrder []string, moduleMounts map[string][]MountSpec, overrides ...MountSpec) (*Overlay, error) {
	b := NewBuilder()
	for _, modName := range moduleOrder {
		for _, spec := range moduleMounts[modName] {
			layer := spec.Layer
			if layer == "" {
				layer = modName
			}
			if err := b.MountLayer(layer, spec.Prefix, spec.FS); err != nil {
				return nil, fmt.Errorf("vfs module %s: %w", modName, err)
			}
		}
	}
	for _, spec := range overrides {
		layer := spec.Layer
		if layer == "" {
			layer = "override"
		}
		if err := b.MountLayer(layer, spec.Prefix, spec.FS); err != nil {
			return nil, fmt.Errorf("vfs override %s: %w", layer, err)
		}
	}
	return b.Build(), nil
}

// Overlay is an immutable, concurrency-safe layered io/fs.FS.
// It implements fs.FS, fs.ReadDirFS, fs.ReadFileFS, and fs.StatFS.
type Overlay struct {
	mounts []mount
}

var (
	_ fs.FS         = (*Overlay)(nil)
	_ fs.ReadDirFS  = (*Overlay)(nil)
	_ fs.ReadFileFS = (*Overlay)(nil)
	_ fs.StatFS     = (*Overlay)(nil)
)

// Layers returns the mount specifications in base-to-override order.
func (o *Overlay) Layers() []MountSpec {
	if o == nil {
		return nil
	}
	out := make([]MountSpec, len(o.mounts))
	for i, m := range o.mounts {
		out[i] = MountSpec{Layer: m.layer, Prefix: m.prefix, FS: m.fsys}
	}
	return out
}

func validOverlayPath(name string) bool {
	if strings.ContainsAny(name, "\\\x00") {
		return false
	}
	return fs.ValidPath(name)
}

// Open opens the named file from the highest-precedence layer that contains it.
// If name refers to a directory across one or more layers (including synthetic
// prefix directories), Open returns a merged fs.ReadDirFile.
func (o *Overlay) Open(name string) (fs.File, error) {
	if !validOverlayPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if o == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	// Search top-down. If the highest-precedence match is a regular file, return
	// it directly. If any layer matches as a directory (real or virtual prefix),
	// return a merged directory view.
	isDir := false
	if name == "." {
		isDir = true
	}
	for i := len(o.mounts) - 1; i >= 0; i-- {
		m := o.mounts[i]
		rel, kind := matchMount(m.prefix, name)
		switch kind {
		case matchPrefixParent:
			isDir = true
		case matchUnderMount:
			info, err := fs.Stat(m.fsys, rel)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return nil, err
			}
			if info.IsDir() {
				isDir = true
				continue
			}
			if !isDir {
				return m.fsys.Open(rel)
			}
		}
	}

	if isDir {
		entries, err := o.readDirEntries(name)
		if err != nil {
			return nil, err
		}
		return &mergedDirFile{
			name:    path.Base(name),
			entries: entries,
		}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// Stat returns FileInfo for the highest-precedence match at name.
func (o *Overlay) Stat(name string) (fs.FileInfo, error) {
	if !validOverlayPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if o == nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	if name == "." {
		return syntheticDirInfo{name: "."}, nil
	}
	isDir := false
	for i := len(o.mounts) - 1; i >= 0; i-- {
		m := o.mounts[i]
		rel, kind := matchMount(m.prefix, name)
		switch kind {
		case matchPrefixParent:
			isDir = true
		case matchUnderMount:
			info, err := fs.Stat(m.fsys, rel)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return nil, err
			}
			if info.IsDir() {
				if rel == "." && name != "." {
					return syntheticDirInfo{name: path.Base(name)}, nil
				}
				return info, nil
			}
			if !isDir {
				return info, nil
			}
		}
	}
	if isDir {
		return syntheticDirInfo{name: path.Base(name)}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

// ReadFile reads the named file from the highest-precedence layer.
func (o *Overlay) ReadFile(name string) ([]byte, error) {
	if !validOverlayPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	f, err := o.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	return io.ReadAll(f)
}

// ReadDir returns the merged directory entries across all matching layers,
// sorted by filename. When the same entry exists in multiple layers, the
// highest-precedence layer wins.
func (o *Overlay) ReadDir(name string) ([]fs.DirEntry, error) {
	if !validOverlayPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if o == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	return o.readDirEntries(name)
}

// OpenAll opens every non-directory file matching name across all mounted
// layers, ordered from lowest precedence (base module) to highest precedence
// (application / dev override). Returns fs.ErrNotExist if no layer contains
// the file. If an error occurs midway, any already-opened files are closed.
func (o *Overlay) OpenAll(name string) ([]LayerFile, error) {
	if !validOverlayPath(name) {
		return nil, &fs.PathError{Op: "openall", Path: name, Err: fs.ErrInvalid}
	}
	if o == nil {
		return nil, &fs.PathError{Op: "openall", Path: name, Err: fs.ErrNotExist}
	}
	var out []LayerFile
	closeAll := func() {
		for _, lf := range out {
			_ = lf.File.Close()
		}
	}
	for _, m := range o.mounts {
		rel, kind := matchMount(m.prefix, name)
		if kind != matchUnderMount {
			continue
		}
		f, err := m.fsys.Open(rel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			closeAll()
			return nil, err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			closeAll()
			return nil, err
		}
		if info.IsDir() {
			_ = f.Close()
			continue
		}
		out = append(out, LayerFile{
			Layer:  m.layer,
			Prefix: m.prefix,
			File:   f,
		})
	}
	if len(out) == 0 {
		return nil, &fs.PathError{Op: "openall", Path: name, Err: fs.ErrNotExist}
	}
	return out, nil
}

// ReadAll reads all matching layers for name in base-to-override order and
// closes all underlying file handles before returning.
func (o *Overlay) ReadAll(name string) ([]LayerData, error) {
	files, err := o.OpenAll(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, lf := range files {
			_ = lf.File.Close()
		}
	}()
	out := make([]LayerData, 0, len(files))
	for _, lf := range files {
		data, readErr := io.ReadAll(lf.File)
		if readErr != nil {
			return nil, readErr
		}
		out = append(out, LayerData{
			Layer:  lf.Layer,
			Prefix: lf.Prefix,
			Data:   data,
		})
	}
	return out, nil
}

func (o *Overlay) readDirEntries(name string) ([]fs.DirEntry, error) {
	byName := map[string]fs.DirEntry{}
	foundDir := name == "."
	shadowedByFile := false

	// Iterate base-to-top so higher-precedence layers overwrite lower ones.
	for _, m := range o.mounts {
		rel, kind := matchMount(m.prefix, name)
		switch kind {
		case matchPrefixParent:
			foundDir = true
			shadowedByFile = false
			child := nextPrefixSegment(m.prefix, name)
			if child != "" {
				if existing, exists := byName[child]; !exists || !existing.IsDir() {
					byName[child] = syntheticDirEntry{name: child}
				}
			}
		case matchUnderMount:
			entries, err := fs.ReadDir(m.fsys, rel)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				info, statErr := fs.Stat(m.fsys, rel)
				if statErr == nil && !info.IsDir() {
					// A higher-precedence regular file shadows any lower directory.
					if name != "." {
						foundDir = false
						shadowedByFile = true
					}
					clear(byName)
					continue
				}
				return nil, err
			}
			foundDir = true
			shadowedByFile = false
			for _, e := range entries {
				byName[e.Name()] = e
			}
		}
	}

	if !foundDir {
		if shadowedByFile {
			return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
		}
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}

	names := make([]string, 0, len(byName))
	for k := range byName {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, len(names))
	for i, k := range names {
		out[i] = byName[k]
	}
	return out, nil
}

type matchKind int

const (
	matchNone matchKind = iota
	matchPrefixParent
	matchUnderMount
)

func matchMount(prefix, name string) (string, matchKind) {
	if prefix == "" {
		return name, matchUnderMount
	}
	if name == "." {
		return "", matchPrefixParent
	}
	if name == prefix {
		return ".", matchUnderMount
	}
	if strings.HasPrefix(name, prefix+"/") {
		return strings.TrimPrefix(name, prefix+"/"), matchUnderMount
	}
	if strings.HasPrefix(prefix, name+"/") {
		return "", matchPrefixParent
	}
	return "", matchNone
}

func nextPrefixSegment(prefix, dir string) string {
	rest := prefix
	if dir != "." {
		rest = strings.TrimPrefix(prefix, dir+"/")
	}
	if rest == "" {
		return ""
	}
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		return rest[:idx]
	}
	return rest
}

func normalizePrefix(prefix string) (string, error) {
	if strings.ContainsAny(prefix, "\\\x00") {
		return "", fmt.Errorf("%w: prefix %q contains forbidden characters", ErrInvalidPrefix, prefix)
	}
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" || trimmed == "." || trimmed == "/" {
		return "", nil
	}
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	if !fs.ValidPath(trimmed) {
		return "", fmt.Errorf("%w: prefix %q is not a valid io/fs path", ErrInvalidPrefix, prefix)
	}
	return trimmed, nil
}

type mergedDirFile struct {
	name    string
	entries []fs.DirEntry
	offset  int
	closed  bool
}

func (d *mergedDirFile) Stat() (fs.FileInfo, error) {
	return syntheticDirInfo{name: d.name}, nil
}

func (d *mergedDirFile) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

func (d *mergedDirFile) Close() error {
	d.closed = true
	return nil
}

func (d *mergedDirFile) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.closed {
		return nil, fs.ErrClosed
	}
	if n <= 0 {
		out := d.entries[d.offset:]
		d.offset = len(d.entries)
		return out, nil
	}
	if d.offset >= len(d.entries) {
		return nil, io.EOF
	}
	remaining := len(d.entries) - d.offset
	if n > remaining {
		n = remaining
	}
	end := d.offset + n
	out := d.entries[d.offset:end]
	d.offset = end
	return out, nil
}

type syntheticDirInfo struct {
	name string
}

func (i syntheticDirInfo) Name() string       { return i.name }
func (i syntheticDirInfo) Size() int64        { return 0 }
func (i syntheticDirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (i syntheticDirInfo) ModTime() time.Time { return time.Time{} }
func (i syntheticDirInfo) IsDir() bool        { return true }
func (i syntheticDirInfo) Sys() any           { return nil }

type syntheticDirEntry struct {
	name string
}

func (e syntheticDirEntry) Name() string               { return e.name }
func (e syntheticDirEntry) IsDir() bool                { return true }
func (e syntheticDirEntry) Type() fs.FileMode          { return fs.ModeDir }
func (e syntheticDirEntry) Info() (fs.FileInfo, error) { return syntheticDirInfo{name: e.name}, nil }
