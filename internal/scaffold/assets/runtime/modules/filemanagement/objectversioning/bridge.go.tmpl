// Package objectversioning bridges modules/filemanagement and modules/objectversioning
// so overwriting files can retain prior StorageKeys as immutable versions.
package objectversioning

import (
	"context"
	"errors"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	ov "github.com/pangolin-framework/pangolin/modules/objectversioning"
)

var ErrInvalid = errors.New("FM_VERSIONING_INVALID")

// FileSnapshot records the immutable physical Blob metadata for one file version.
type FileSnapshot struct {
	Name        string `json:"name"`
	StorageKey  string `json:"storage_key"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
}

// Bridge records immutable file snapshots into objectversioning.
type Bridge struct {
	Versions *ov.Service
}

func NewBridge(versions *ov.Service) (*Bridge, error) {
	if versions == nil {
		return nil, ErrInvalid
	}
	return &Bridge{Versions: versions}, nil
}

// RecordVersion snapshots entry into objectversioning under object type "fm.file".
func (b *Bridge) RecordVersion(ctx context.Context, entry fm.Entry, note string) (ov.Version, bool, error) {
	if b == nil || entry.Kind != fm.KindFile {
		return ov.Version{}, false, ErrInvalid
	}
	return b.Versions.Commit(ctx, ov.CommitRequest{
		ObjectType: "fm.file",
		ObjectID:   entry.ID,
		State: FileSnapshot{
			Name:        entry.Name,
			StorageKey:  entry.StorageKey,
			ContentType: entry.ContentType,
			SizeBytes:   entry.SizeBytes,
			SHA256:      entry.SHA256,
		},
		Note: note,
	})
}
