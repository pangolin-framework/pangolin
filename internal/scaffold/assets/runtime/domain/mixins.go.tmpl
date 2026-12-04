// Package domain provides pure, stdlib-only domain entity mixins, entity
// capability interfaces, and explicit stamping helpers for auditing, soft
// deletion, and optimistic concurrency versioning. It has zero dependencies on
// runtime, HTTP, persistence, or external libraries.
package domain

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// InitialVersion is the mandatory starting version for newly created versioned
// entities. Starting at 1 prevents Go's zero-value int64 from accidentally
// matching a real row during optimistic concurrency checks.
const InitialVersion int64 = 1

var (
	// ErrInvalidVersion reports an expected version <= 0. Repositories,
	// EntityMeta builders, and seeders must reject expected <= 0 to prevent
	// zero-value overwrite bugs.
	ErrInvalidVersion = errors.New("DOMAIN_INVALID_VERSION")
	// ErrVersionConflict reports an optimistic concurrency mismatch.
	ErrVersionConflict = errors.New("DOMAIN_VERSION_CONFLICT")
	// ErrVersionOverflow reports an optimistic concurrency version at math.MaxInt64
	// that cannot be incremented without overflowing int64.
	ErrVersionOverflow = errors.New("DOMAIN_VERSION_OVERFLOW")
	// ErrInvalidTimestamp reports a zero time.Time passed to a stamping helper.
	ErrInvalidTimestamp = errors.New("DOMAIN_INVALID_TIMESTAMP")
)

// Validatable is implemented by domain entities that enforce self-contained
// domain invariants before persistence or seeding.
type Validatable interface {
	Validate() error
}

// SoftDeleteEntity is a capability interface satisfied automatically by any
// entity embedding SoftDeletable. persistence/datafilter, persistence/database,
// persistence/seed, and persistence/bob use this type as the compile-time
// soft-delete filter contract.
type SoftDeleteEntity interface {
	IsDeleted() bool
	softDeleteMarker()
}

// VersionedEntity is a capability interface satisfied automatically by any
// entity embedding Versioned. Repositories and seeders use it to enforce
// optimistic concurrency version >= 1.
type VersionedEntity interface {
	CurrentVersion() int64
	versionedMarker()
}

// AuditedEntity is a capability interface satisfied automatically by any entity
// embedding Audited.
type AuditedEntity interface {
	AuditInfo() Audited
	auditedMarker()
}

// Audited records creation and last-modification timestamps and actors.
type Audited struct {
	CreatedAt time.Time
	CreatedBy string
	UpdatedAt time.Time
	UpdatedBy string
}

// AuditInfo returns a value copy of the audit metadata.
func (a Audited) AuditInfo() Audited { return a }
func (Audited) auditedMarker()       {}

var _ AuditedEntity = Audited{}

// StampCreated sets CreatedAt/CreatedBy and initializes UpdatedAt/UpdatedBy
// in UTC. A zero timestamp is rejected so callers always supply an explicit clock.
func (a *Audited) StampCreated(at time.Time, actor string) error {
	if at.IsZero() {
		return fmt.Errorf("%w: created timestamp must be non-zero", ErrInvalidTimestamp)
	}
	utc := at.UTC()
	a.CreatedAt = utc
	a.CreatedBy = actor
	a.UpdatedAt = utc
	a.UpdatedBy = actor
	return nil
}

// StampUpdated sets UpdatedAt/UpdatedBy in UTC.
func (a *Audited) StampUpdated(at time.Time, actor string) error {
	if at.IsZero() {
		return fmt.Errorf("%w: updated timestamp must be non-zero", ErrInvalidTimestamp)
	}
	a.UpdatedAt = at.UTC()
	a.UpdatedBy = actor
	return nil
}

// SoftDeletable marks logical deletion without removing the row physically.
type SoftDeletable struct {
	DeletedAt *time.Time
	DeletedBy string
}

// IsDeleted reports whether the entity is currently soft-deleted.
func (s SoftDeletable) IsDeleted() bool {
	return s.DeletedAt != nil && !s.DeletedAt.IsZero()
}
func (SoftDeletable) softDeleteMarker() {}

var _ SoftDeleteEntity = SoftDeletable{}

// StampDeleted marks the entity as soft-deleted at UTC time at by actor.
func (s *SoftDeletable) StampDeleted(at time.Time, actor string) error {
	if at.IsZero() {
		return fmt.Errorf("%w: deleted timestamp must be non-zero", ErrInvalidTimestamp)
	}
	utc := at.UTC()
	s.DeletedAt = &utc
	s.DeletedBy = actor
	return nil
}

// StampRestored clears soft-deletion markers.
func (s *SoftDeletable) StampRestored() {
	s.DeletedAt = nil
	s.DeletedBy = ""
}

// Versioned tracks monotonically increasing optimistic-concurrency versions
// starting at InitialVersion (1).
type Versioned struct {
	Version int64
}

// CurrentVersion returns the entity's current optimistic-concurrency version.
func (v Versioned) CurrentVersion() int64 { return v.Version }
func (Versioned) versionedMarker()        {}

var _ VersionedEntity = Versioned{}

// StampInitial initializes Version to InitialVersion (1).
func (v *Versioned) StampInitial() {
	v.Version = InitialVersion
}

// ValidateExpectedVersion rejects expected <= 0 to prevent Go zero-value
// optimistic lock bypasses.
func ValidateExpectedVersion(expected int64) error {
	if expected <= 0 {
		return fmt.Errorf("%w: expected version must be >= 1, got %d", ErrInvalidVersion, expected)
	}
	return nil
}

// ValidateNextVersion validates that expected >= 1 and can be incremented by 1
// without overflowing int64.
func ValidateNextVersion(expected int64) error {
	if err := ValidateExpectedVersion(expected); err != nil {
		return err
	}
	if expected == math.MaxInt64 {
		return fmt.Errorf("%w: version %d cannot be incremented without int64 overflow", ErrVersionOverflow, expected)
	}
	return nil
}

// NextVersion verifies expected > 0, matches v.Version, and will not overflow
// int64, returning expected+1.
func (v Versioned) NextVersion(expected int64) (int64, error) {
	if err := ValidateExpectedVersion(expected); err != nil {
		return 0, err
	}
	if v.Version != expected {
		return 0, fmt.Errorf("%w: expected version %d, actual %d", ErrVersionConflict, expected, v.Version)
	}
	if expected == math.MaxInt64 {
		return 0, fmt.Errorf("%w: version %d cannot be incremented without int64 overflow", ErrVersionOverflow, expected)
	}
	return expected + 1, nil
}

// Advance verifies expected > 0 and matches v.Version, then increments v.Version.
func (v *Versioned) Advance(expected int64) error {
	next, err := v.NextVersion(expected)
	if err != nil {
		return err
	}
	v.Version = next
	return nil
}

// StampCreated is a package-level helper for stamping Audited fields.
func StampCreated(a *Audited, at time.Time, actor string) error {
	if a == nil {
		return fmt.Errorf("domain: nil Audited pointer")
	}
	return a.StampCreated(at, actor)
}

// StampUpdated is a package-level helper for stamping Audited fields.
func StampUpdated(a *Audited, at time.Time, actor string) error {
	if a == nil {
		return fmt.Errorf("domain: nil Audited pointer")
	}
	return a.StampUpdated(at, actor)
}

// StampDeleted is a package-level helper for stamping SoftDeletable fields.
func StampDeleted(s *SoftDeletable, at time.Time, actor string) error {
	if s == nil {
		return fmt.Errorf("domain: nil SoftDeletable pointer")
	}
	return s.StampDeleted(at, actor)
}

// StampRestored is a package-level helper for clearing SoftDeletable fields.
func StampRestored(s *SoftDeletable) {
	if s != nil {
		s.StampRestored()
	}
}

// StampNewVersion initializes a Versioned mixin to InitialVersion (1).
func StampNewVersion(v *Versioned) {
	if v != nil {
		v.StampInitial()
	}
}
