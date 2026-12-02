package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
)

func TestAuditedAndSoftDeletableMixins(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	t0 := time.Date(2026, 11, 29, 20, 0, 0, 0, loc)
	t1 := t0.Add(time.Hour)

	var a domain.Audited
	if err := domain.StampCreated(&a, time.Time{}, "u1"); !errors.Is(err, domain.ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp, got %v", err)
	}
	if err := domain.StampCreated(&a, t0, "u1"); err != nil {
		t.Fatalf("StampCreated: %v", err)
	}
	if a.CreatedAt.Location() != time.UTC || a.CreatedBy != "u1" || a.UpdatedBy != "u1" {
		t.Fatalf("unexpected audited state: %+v", a)
	}
	if err := domain.StampUpdated(&a, t1, "u2"); err != nil {
		t.Fatalf("StampUpdated: %v", err)
	}
	if err := domain.StampUpdated(&a, time.Time{}, "u2"); !errors.Is(err, domain.ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp on StampUpdated, got %v", err)
	}
	if info := a.AuditInfo(); info.CreatedBy != "u1" || info.UpdatedBy != "u2" {
		t.Fatalf("unexpected AuditInfo: %+v", info)
	}
	if !a.UpdatedAt.Equal(t1.UTC()) || a.UpdatedBy != "u2" || a.CreatedBy != "u1" {
		t.Fatalf("unexpected updated state: %+v", a)
	}

	var s domain.SoftDeletable
	if s.IsDeleted() {
		t.Fatalf("zero SoftDeletable should not be deleted")
	}
	if err := domain.StampDeleted(&s, time.Time{}, "admin"); !errors.Is(err, domain.ErrInvalidTimestamp) {
		t.Fatalf("expected ErrInvalidTimestamp on StampDeleted, got %v", err)
	}
	if err := domain.StampDeleted(&s, t1, "admin"); err != nil {
		t.Fatalf("StampDeleted: %v", err)
	}
	if !s.IsDeleted() || s.DeletedBy != "admin" {
		t.Fatalf("expected deleted state, got %+v", s)
	}
	domain.StampRestored(&s)
	if s.IsDeleted() || s.DeletedBy != "" {
		t.Fatalf("expected restored state, got %+v", s)
	}

	// Nil receiver guards.
	if err := domain.StampCreated(nil, t0, "u1"); err == nil {
		t.Fatalf("expected error on nil Audited StampCreated")
	}
	if err := domain.StampUpdated(nil, t0, "u1"); err == nil {
		t.Fatalf("expected error on nil Audited StampUpdated")
	}
	if err := domain.StampDeleted(nil, t0, "u1"); err == nil {
		t.Fatalf("expected error on nil SoftDeletable StampDeleted")
	}
}

func TestVersionedMixinRejectsZeroAndAdvances(t *testing.T) {
	var v domain.Versioned
	if err := v.Advance(0); !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion for 0, got %v", err)
	}
	if err := domain.ValidateExpectedVersion(-1); !errors.Is(err, domain.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion for -1, got %v", err)
	}

	domain.StampNewVersion(&v)
	if v.Version != 1 {
		t.Fatalf("expected initial version 1, got %d", v.Version)
	}
	if err := v.Advance(2); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	if err := v.Advance(1); err != nil {
		t.Fatalf("Advance(1): %v", err)
	}
	if v.Version != 2 {
		t.Fatalf("expected version 2, got %d", v.Version)
	}
}
