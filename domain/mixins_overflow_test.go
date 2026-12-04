package domain_test

import (
	"errors"
	"math"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
)

func TestPGL003VersionOverflowRegression(t *testing.T) {
	// Boundary: math.MaxInt64 - 1 -> math.MaxInt64 must succeed.
	v := domain.Versioned{Version: math.MaxInt64 - 1}
	next, err := v.NextVersion(math.MaxInt64 - 1)
	if err != nil || next != math.MaxInt64 {
		t.Fatalf("NextVersion(MaxInt64-1) = (%d, %v), want (%d, nil)", next, err, int64(math.MaxInt64))
	}
	if err := v.Advance(math.MaxInt64 - 1); err != nil || v.Version != math.MaxInt64 {
		t.Fatalf("Advance(MaxInt64-1) = %v, version=%d", err, v.Version)
	}

	// Overflow boundary: math.MaxInt64 must fail with ErrVersionOverflow and preserve entity state.
	if err := domain.ValidateNextVersion(math.MaxInt64); !errors.Is(err, domain.ErrVersionOverflow) {
		t.Fatalf("ValidateNextVersion(MaxInt64) = %v, want ErrVersionOverflow", err)
	}
	next, err = v.NextVersion(math.MaxInt64)
	if !errors.Is(err, domain.ErrVersionOverflow) || next != 0 {
		t.Fatalf("NextVersion(MaxInt64) = (%d, %v), want (0, ErrVersionOverflow)", next, err)
	}
	if err := v.Advance(math.MaxInt64); !errors.Is(err, domain.ErrVersionOverflow) {
		t.Fatalf("Advance(MaxInt64) = %v, want ErrVersionOverflow", err)
	}
	if v.Version != math.MaxInt64 {
		t.Fatalf("entity state corrupted after failed Advance: got %d, want %d", v.Version, int64(math.MaxInt64))
	}
}
