//go:build windows

package local

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/blob"
)

func isWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (p *Provider) renameConfined(_ *os.Root, dir, tmpRel, rel string) error {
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
