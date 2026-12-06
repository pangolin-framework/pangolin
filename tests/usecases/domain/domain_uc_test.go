package domain_test

import (
	"errors"
	"math"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
)

func TestUC_DOM_02_VersionedOptimisticConcurrency(t *testing.T) {
	t.Run("happy-initial-version-1-and-monotonic-increment", func(t *testing.T) {
		var v domain.Versioned
		domain.StampNewVersion(&v)
		if v.CurrentVersion() != domain.InitialVersion || v.CurrentVersion() != 1 {
			t.Fatalf("initial Version = %d, want 1", v.CurrentVersion())
		}
		if err := domain.ValidateExpectedVersion(v.CurrentVersion()); err != nil {
			t.Fatalf("ValidateExpectedVersion(1): %v", err)
		}

		next, err := v.NextVersion(1)
		if err != nil || next != 2 {
			t.Fatalf("NextVersion(1) = (%d, %v), want (2, nil)", next, err)
		}
		if err := v.Advance(1); err != nil {
			t.Fatalf("Advance(1): %v", err)
		}
		if v.CurrentVersion() != 2 {
			t.Fatalf("CurrentVersion after Advance = %d, want 2", v.CurrentVersion())
		}
	})

	t.Run("negative-zero-negative-expected-version-and-stale-mismatch-rejected", func(t *testing.T) {
		for _, bad := range []int64{0, -1, -100} {
			if err := domain.ValidateExpectedVersion(bad); !errors.Is(err, domain.ErrInvalidVersion) {
				t.Fatalf("ValidateExpectedVersion(%d) = %v, want ErrInvalidVersion", bad, err)
			}
			if err := domain.ValidateNextVersion(bad); !errors.Is(err, domain.ErrInvalidVersion) {
				t.Fatalf("ValidateNextVersion(%d) = %v, want ErrInvalidVersion", bad, err)
			}
		}

		var v domain.Versioned
		domain.StampNewVersion(&v)
		_ = v.Advance(1) // now 2
		if err := v.Advance(1); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("Advance(stale 1) = %v, want ErrVersionConflict", err)
		}
		if v.CurrentVersion() != 2 {
			t.Fatalf("failed Advance mutated Version to %d", v.CurrentVersion())
		}
	})

	t.Run("boundary-max-int64-overflow-rejected", func(t *testing.T) {
		if err := domain.ValidateNextVersion(math.MaxInt64); !errors.Is(err, domain.ErrVersionOverflow) {
			t.Fatalf("ValidateNextVersion(MaxInt64) = %v, want ErrVersionOverflow", err)
		}
		v := domain.Versioned{Version: math.MaxInt64}
		if err := v.Advance(math.MaxInt64); !errors.Is(err, domain.ErrVersionOverflow) {
			t.Fatalf("Advance(MaxInt64) = %v, want ErrVersionOverflow", err)
		}
	})
}
