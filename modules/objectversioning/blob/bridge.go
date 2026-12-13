// Package blob is the independent bridge module connecting platform/blob with
// modules/objectversioning. When wired via blob.WithOverwritePolicy, overwriting
// a committed blob records its previous storage_key as a version snapshot and
// keeps the physical file intact until pruned via PruneCleanup and swept by
// Registry.CollectOrphans.
//
// Both archiving (BeforeOverwrite) and pruning (PruneCleanup) execute inside an
// active ReadWrite UOW so version mutations, blob lifecycle transitions and
// quota updates commit or roll back atomically without premature physical I/O.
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

// PruneCleanup returns an objectversioning.OnPrunedHook that atomically marks
// an unreferenced archived blob as StateDeleting inside the active ReadWrite
// UOW (reclaiming tenant quota on commit without performing irreversible
// physical deletes before commit). Physical bytes and tombstone metadata are
// subsequently reclaimed after commit by registry.CollectOrphans.
//
// PruneCleanup resolves the version catalog from versions[0] when supplied, or
// from an *OverwriteHook attached to registry via blob.WithOverwritePolicy. If
// another retained version of the same object still references the archived
// blob (for example after Service.Restore), the blob is kept intact. Any
// failure marks the enclosing UOW rollback-only via uow.Fail so version
// deletion never commits without its durable cleanup tombstone.
func PruneCleanup(registry *pblob.Registry, versions ...*objectversioning.Service) objectversioning.OnPrunedHook {
	return func(ctx context.Context, v objectversioning.Version) error {
		if registry == nil {
			return uow.Fail(ctx, objectversioning.ErrInvalid)
		}
		var verSvc *objectversioning.Service
		for _, candidate := range versions {
			if candidate != nil {
				verSvc = candidate
				break
			}
		}
		if verSvc == nil {
			if oh, ok := registry.OverwritePolicy().(*OverwriteHook); ok && oh != nil {
				verSvc = oh.versions
			}
		}
		if verSvc == nil {
			return uow.Fail(ctx, fmt.Errorf("%w: PruneCleanup requires an *objectversioning.Service or OverwriteHook on registry", objectversioning.ErrInvalid))
		}
		uowErr := uow.Check(ctx, true)
		if uowErr != nil {
			return uow.Fail(ctx, fmt.Errorf("%w: PruneCleanup requires an active ReadWrite UOW", uowErr))
		}
		var snap SnapshotPayload
		if err := json.Unmarshal([]byte(v.Content), &snap); err != nil {
			return uow.Fail(ctx, err)
		}
		containerName := strings.TrimSpace(snap.Container)
		storageKey := strings.TrimSpace(snap.StorageKey)
		oid := strings.TrimSpace(snap.ObjectID)
		if containerName == "" || storageKey == "" {
			return uow.Fail(ctx, objectversioning.ErrInvalid)
		}
		c, err := registry.Container(containerName)
		if err != nil {
			return uow.Fail(ctx, err)
		}
		if oid == "" {
			return uow.Fail(ctx, objectversioning.ErrInvalid)
		}
		if ot, objID := strings.TrimSpace(v.ObjectType), strings.TrimSpace(v.ObjectID); ot != "" && objID != "" {
			remaining, err := verSvc.List(ctx, ot, objID)
			if err != nil {
				return uow.Fail(ctx, err)
			}
			for _, rem := range remaining {
				if rem.ID != "" && rem.ID == v.ID {
					continue
				}
				var remSnap SnapshotPayload
				if json.Unmarshal([]byte(rem.Content), &remSnap) != nil {
					continue
				}
				if strings.TrimSpace(remSnap.ObjectID) == oid || strings.TrimSpace(remSnap.StorageKey) == storageKey {
					return nil
				}
			}
		}
		if _, err := c.MarkDeleting(ctx, oid); err != nil && !errors.Is(err, pblob.ErrNotFound) {
			return uow.Fail(ctx, err)
		}
		return nil
	}
}

var _ pblob.OverwritePolicy = (*OverwriteHook)(nil)
