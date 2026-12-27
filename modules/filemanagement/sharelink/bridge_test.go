package sharelink_test

import (
	"context"
	"testing"

	fmshare "github.com/pangolin-framework/pangolin/modules/filemanagement/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func TestCanAccessEntry(t *testing.T) {
	ctx := context.Background()
	if fmshare.CanAccessEntry(ctx, "f1", "download") {
		t.Fatal("expected false without grant")
	}
	gCtx := sharelink.WithGrant(ctx, sharelink.Grant{
		LinkID: "sl1", ResourceType: fmshare.ResourceTypeFile, ResourceID: "f1", Action: "download",
	})
	if !fmshare.CanAccessEntry(gCtx, "f1", "download") {
		t.Fatal("expected true for matching grant")
	}
	if fmshare.CanAccessEntry(gCtx, "f2", "download") || fmshare.CanAccessEntry(gCtx, "f1", "delete") {
		t.Fatal("expected false for mismatched resource/action")
	}
}
