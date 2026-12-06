//go:build !windows

package local

import "os"

func (p *Provider) renameConfined(root *os.Root, _, tmpRel, rel string) error {
	return wrapEscapeErr(root.Rename(tmpRel, rel))
}
