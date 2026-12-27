package domain

import (
	"fmt"
	"strings"
	"time"
)

// LockableEntity is satisfied automatically by aggregates embedding Lockable.
// persistence/database.EntityMeta[T] uses this capability interface to emit
// atomic single-SQL checkout-lock predicates across PostgreSQL, MySQL, and SQLite.
type LockableEntity interface {
	LockInfo() Lockable
	lockableMarker()
}

// Lockable stores checkout-edit lock metadata directly on a root aggregate so
// UPDATE/DELETE statements can atomically verify ownership in the same SQL WHERE clause.
// Only the SHA-256 hash of the one-time LockToken is stored.
type Lockable struct {
	LockTokenHash string
	LockHolderID  string
	LockExpiresAt *time.Time
}

// LockInfo returns a value copy of the checkout lock metadata.
func (l Lockable) LockInfo() Lockable {
	out := l
	if l.LockExpiresAt != nil {
		t := l.LockExpiresAt.UTC()
		out.LockExpiresAt = &t
	}
	return out
}

func (Lockable) lockableMarker() {}

var _ LockableEntity = Lockable{}

// IsLockedAt reports whether l holds an unexpired checkout lock at now.
func (l Lockable) IsLockedAt(now time.Time) bool {
	return l.LockTokenHash != "" && l.LockExpiresAt != nil && l.LockExpiresAt.After(now)
}

// StampLocked records a hashed checkout token, holder ID, and expiry timestamp.
func (l *Lockable) StampLocked(tokenHash, holderID string, expiresAt time.Time) error {
	if strings.TrimSpace(tokenHash) == "" || strings.TrimSpace(holderID) == "" {
		return fmt.Errorf("domain: lock token hash and holder id required")
	}
	if expiresAt.IsZero() {
		return fmt.Errorf("%w: lock expiry must be non-zero", ErrInvalidTimestamp)
	}
	utc := expiresAt.UTC()
	l.LockTokenHash = strings.TrimSpace(tokenHash)
	l.LockHolderID = strings.TrimSpace(holderID)
	l.LockExpiresAt = &utc
	return nil
}

// StampUnlocked clears all checkout lock fields.
func (l *Lockable) StampUnlocked() {
	l.LockTokenHash = ""
	l.LockHolderID = ""
	l.LockExpiresAt = nil
}
