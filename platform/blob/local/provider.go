// Package local implements a path-traversal-safe local filesystem blob.Provider
// with atomic temp-file writes.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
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
	return &Provider{root: abs}, nil
}

func (p *Provider) resolvePath(key string) (string, error) {
	if strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || strings.Contains(key, "\\") {
		return "", blob.ErrInvalid
	}
	clean := path.Clean("/" + key)
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
		return "", blob.ErrInvalid
	}
	// Reject raw traversal segments explicitly.
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return "", blob.ErrInvalid
		}
	}
	full := filepath.Join(p.root, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, p.root+string(filepath.Separator)) {
		return "", blob.ErrInvalid
	}
	return full, nil
}

func (p *Provider) Put(ctx context.Context, storageKey string, r io.Reader, _ int64, _ string) error {
	if ctx == nil || r == nil {
		return blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := p.resolvePath(storageKey)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pgblob-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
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
	target, err := p.resolvePath(storageKey)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, blob.ErrNotFound
	}
	if err != nil {
		return nil, err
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
	target, err := p.resolvePath(storageKey)
	if err != nil {
		return err
	}
	err = os.Remove(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (p *Provider) Exists(ctx context.Context, storageKey string) (bool, error) {
	if ctx == nil {
		return false, blob.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	target, err := p.resolvePath(storageKey)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

var _ blob.Provider = (*Provider)(nil)
