// Package blob is the independent bridge module connecting platform/blob with
// modules/objectversioning. When wired via blob.WithOverwritePolicy, overwriting
// a committed blob records its previous storage_key as a version snapshot and
// keeps the physical file intact until pruned via PruneCleanup.
//
// The snapshot and the blob replacement must commit together, so archiving
// requires an active ReadWrite UOW: Stage the new content outside the UOW and
// call Container.OverwriteFromStaged inside it. A standalone Container.Overwrite
// is refused before anything is written.
package blob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pblob "github.com/pangolin-framework/pangolin/platform/blob"
)

// ObjectTypeBlob is the default objectversioning ObjectType for archived blobs.
const ObjectTypeBlob = "blob"

// SnapshotPayload is stored as the canonical JSON content of each archived blob version.
type SnapshotPayload struct {
	ObjectID    string `json:"object_id"`
	Container   string `json:"container"`
	LogicalName string `json:"logical_name"`
	StorageKey  string `json:"storage_key"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
}

// ObjectID returns the canonical unambiguous objectversioning ObjectID for a
// blob in container with logicalName. Container names must not contain ':' so
// container boundaries cannot be spoofed by delimiter injection.
func ObjectID(container, logicalName string) (string, error) {
	c := strings.TrimSpace(container)
	n := strings.TrimSpace(logicalName)
	if c == "" || n == "" || strings.Contains(c, ":") || strings.Contains(c, "/") || strings.Contains(c, "\\") {
		return "", objectversioning.ErrInvalid
	}
	return c + ":" + n, nil
}

// OverwriteHook implements platform/blob.OverwritePolicy by snapshotting the
// overwritten blob's storage_key into modules/objectversioning.Service.
type OverwriteHook struct {
	versions   *objectversioning.Service
	objectType string
}

// NewOverwriteHook creates a blob × objectversioning bridge hook.
func NewOverwriteHook(versions *objectversioning.Service) (*OverwriteHook, error) {
	if versions == nil {
		return nil, objectversioning.ErrInvalid
	}
	return &OverwriteHook{versions: versions, objectType: ObjectTypeBlob}, nil
}

// BeforeOverwrite archives existing as a historical version under object ID
// "<container>:<logicalName>" and returns preserveOld=true so the physical file
// remains available until PruneCleanup reclaims both storage and metadata quota.
func (h *OverwriteHook) BeforeOverwrite(ctx context.Context, existing, _ pblob.Object) (bool, error) {
	if h == nil || h.versions == nil {
		return false, objectversioning.ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return false, fmt.Errorf("%w: archiving an overwrite requires Stage + OverwriteFromStaged inside a ReadWrite UOW", err)
	}
	objectID, err := ObjectID(existing.Container, existing.LogicalName)
	if err != nil {
		return false, err
	}
	payload := SnapshotPayload{
		ObjectID:    existing.ID,
		Container:   existing.Container,
		LogicalName: existing.LogicalName,
		StorageKey:  existing.StorageKey,
		ContentType: existing.ContentType,
		SizeBytes:   existing.SizeBytes,
		SHA256:      existing.SHA256,
	}
	if _, _, err := h.versions.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: h.objectType,
		ObjectID:   objectID,
		State:      payload,
		Note:       "blob overwrite archive",
	}); err != nil {
		return false, err
	}
	return true, nil
}

// PruneCleanup returns an objectversioning.OnPrunedHook that physically deletes
// the archived blob storage_key from registry AND removes its metadata record
// so tenant storage quota is properly reclaimed.
func PruneCleanup(registry *pblob.Registry) objectversioning.OnPrunedHook {
	return func(ctx context.Context, v objectversioning.Version) error {
		if registry == nil {
			return objectversioning.ErrInvalid
		}
		var snap SnapshotPayload
		if err := json.Unmarshal([]byte(v.Content), &snap); err != nil {
			return err
		}
		if strings.TrimSpace(snap.Container) == "" || strings.TrimSpace(snap.StorageKey) == "" {
			return objectversioning.ErrInvalid
		}
		c, err := registry.Container(snap.Container)
		if err != nil {
			return err
		}
		if err := c.Provider().Delete(ctx, snap.StorageKey); err != nil && !errors.Is(err, pblob.ErrNotFound) {
			return err
		}
		if oid := strings.TrimSpace(snap.ObjectID); oid != "" {
			if err := c.DeleteRecord(ctx, oid); err != nil && !errors.Is(err, pblob.ErrNotFound) {
				return err
			}
		}
		return nil
	}
}

var _ pblob.OverwritePolicy = (*OverwriteHook)(nil)
