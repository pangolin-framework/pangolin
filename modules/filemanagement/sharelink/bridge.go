// Package sharelink bridges modules/filemanagement and modules/sharelink.
package sharelink

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

const ResourceTypeFile = "fm.file"

// CanAccessEntry reports whether the active delegated share grant permits action on entryID.
func CanAccessEntry(ctx context.Context, entryID, action string) bool {
	g, ok := sharelink.ActiveGrant(ctx)
	return ok && g.ResourceType == ResourceTypeFile && g.ResourceID == entryID && g.Action == action
}
