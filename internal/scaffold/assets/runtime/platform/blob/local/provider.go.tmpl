// Package local implements a path-traversal-safe local filesystem blob.Provider
// with atomic temp-file writes.
package local

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

// Provider stores blobs under a root directory with strict path confinement.
type Provider struct {
	root string
}

// New creates a local filesystem Provider rooted at rootDir.
func New(rootDir string) (*Provider, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, blob.ErrInvalid
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", blob.ErrInvalid, err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, err
	}
	_ = r.Close()
	return &Provider{root: realRoot}, nil
}

func validateRelKey(key string) (string, error) {
	if strings.TrimSpace(key) == "" ||
		strings.ContainsRune(key, 0) ||
		strings.Contains(key, "\\") ||
		strings.HasPrefix(key, "/") ||
		strings.HasSuffix(key, "/") ||
		filepath.VolumeName(key) != "" {
		return "", blob.ErrInvalid
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return "", blob.ErrInvalid
		}
	}
	return path.Clean(key), nil
}

func isWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (p *Provider) renameConfined(root *os.Root, dir, tmpRel, rel string) error {
	if runtime.GOOS != "windows" {
		return wrapEscapeErr(root.Rename(tmpRel, rel))
	}
	parentPath := p.root
	if dir != "." {
		parentPath = filepath.Join(p.root, filepath.FromSlash(dir))
	}
	realParent, err := filepath.EvalSymlinks(parentPath)
	if err != nil || !isWithinRoot(p.root, realParent) {
		return blob.ErrInvalid
	}
	return os.Rename(
		filepath.Join(realParent, path.Base(tmpRel)),
		filepath.Join(realParent, path.Base(rel)),
	)
}

func wrapEscapeErr(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "escapes from parent") {
		return fmt.Errorf("%w: %v", blob.ErrInvalid, err)
	}
	return err
}

func (p *Provider) Put(ctx context.Context, storageKey string, r io.Reader, _ int64, _ string) error {
	if ctx == nil || r == nil {
		return blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rel, err := validateRelKey(storageKey)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return err
	}
	defer root.Close()

	dir := path.Dir(rel)
	if dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return wrapEscapeErr(err)
		}
	}
	if fi, err := root.Lstat(rel); err == nil {
		if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return blob.ErrInvalid
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return wrapEscapeErr(err)
	}

	tmpRel := ".pgblob-" + rand.Text()
	if dir != "." {
		tmpRel = dir + "/" + tmpRel
	}
	tmp, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return wrapEscapeErr(err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = root.Remove(tmpRel)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := p.renameConfined(root, dir, tmpRel, rel); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (p *Provider) Get(ctx context.Context, storageKey string) (io.ReadCloser, error) {
	if ctx == nil {
		return nil, blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rel, err := validateRelKey(storageKey)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	fi, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil, blob.ErrNotFound
	}
	if err != nil {
		return nil, wrapEscapeErr(err)
	}
	if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, blob.ErrInvalid
	}
	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, blob.ErrNotFound
		}
		return nil, wrapEscapeErr(err)
	}
	return f, nil
}

func (p *Provider) Delete(ctx context.Context, storageKey string) error {
	if ctx == nil {
		return blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rel, err := validateRelKey(storageKey)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return err
	}
	defer root.Close()

	fi, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return wrapEscapeErr(err)
	}
	if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return blob.ErrInvalid
	}
	err = root.Remove(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return wrapEscapeErr(err)
}

func (p *Provider) Exists(ctx context.Context, storageKey string) (bool, error) {
	if ctx == nil {
		return false, blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	rel, err := validateRelKey(storageKey)
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return false, err
	}
	defer root.Close()

	fi, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, wrapEscapeErr(err)
	}
	if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false, blob.ErrInvalid
	}
	return true, nil
}

var _ blob.Provider = (*Provider)(nil)
