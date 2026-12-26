package domain_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
)

func TestLockableMixin(t *testing.T) {
	type doc struct {
		domain.Lockable
		ID string
	}
	var d doc
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	if d.IsLockedAt(now) {
		t.Fatal("zero Lockable must not report locked")
	}
	if err := d.StampLocked("", "alice", now.Add(time.Minute)); err == nil {
		t.Fatal("expected error for empty token hash")
	}
	if err := d.StampLocked("hash1", "alice", time.Time{}); err == nil {
		t.Fatal("expected error for zero expiry")
	}
	if err := d.StampLocked("hash1", "alice", now.Add(time.Minute)); err != nil {
		t.Fatalf("StampLocked: %v", err)
	}
	if !d.IsLockedAt(now) {
		t.Fatal("expected locked before expiry")
	}
	if d.IsLockedAt(now.Add(time.Minute)) {
		t.Fatal("expected unlocked at expiry")
	}
	var iface domain.LockableEntity = d
	if iface.LockInfo().LockHolderID != "alice" {
		t.Fatalf("LockInfo holder = %q", iface.LockInfo().LockHolderID)
	}
	d.StampUnlocked()
	if d.IsLockedAt(now) {
		t.Fatal("expected unlocked after StampUnlocked")
	}
}
