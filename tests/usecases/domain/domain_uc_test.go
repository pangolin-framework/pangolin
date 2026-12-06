package domain_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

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

func TestUC_DOM_01_AuditStampingAndEmptyActorRejected(t *testing.T) {
	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	t.Run("happy-stamp-created-and-updated-records-time-and-actor", func(t *testing.T) {
		var a domain.Audited
		if err := domain.StampCreated(&a, t1, "alice"); err != nil {
			t.Fatalf("StampCreated: %v", err)
		}
		if !a.CreatedAt.Equal(t1) || a.CreatedBy != "alice" || !a.UpdatedAt.Equal(t1) || a.UpdatedBy != "alice" {
			t.Fatalf("after StampCreated: %+v", a)
		}
		if err := domain.StampUpdated(&a, t2, "bob"); err != nil {
			t.Fatalf("StampUpdated: %v", err)
		}
		if !a.CreatedAt.Equal(t1) || a.CreatedBy != "alice" || !a.UpdatedAt.Equal(t2) || a.UpdatedBy != "bob" {
			t.Fatalf("after StampUpdated: %+v", a)
		}
	})

	t.Run("negative-zero-timestamp-rejected-and-empty-actor-per-contract", func(t *testing.T) {
		var a domain.Audited
		if err := domain.StampCreated(&a, time.Time{}, "alice"); !errors.Is(err, domain.ErrInvalidTimestamp) {
			t.Fatalf("zero CreatedAt err = %v, want ErrInvalidTimestamp", err)
		}
		if err := domain.StampUpdated(&a, time.Time{}, "bob"); !errors.Is(err, domain.ErrInvalidTimestamp) {
			t.Fatalf("zero UpdatedAt err = %v, want ErrInvalidTimestamp", err)
		}
		if err := domain.StampCreated(&a, t1, ""); err != nil || a.CreatedBy != "" {
			t.Fatalf("StampCreated empty actor = (%+v, %v)", a, err)
		}
	})

	t.Run("boundary-nil-audited-target-rejected", func(t *testing.T) {
		if err := domain.StampCreated(nil, t1, "alice"); err == nil {
			t.Fatal("expected nil StampCreated to fail")
		}
	})
}

func TestUC_DOM_03_SoftDeleteAndRestoreLifecycle(t *testing.T) {
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("happy-delete-sets-deleted-and-restore-clears", func(t *testing.T) {
		var s domain.SoftDeletable
		if s.IsDeleted() {
			t.Fatal("zero SoftDeletable should not be deleted")
		}
		if err := domain.StampDeleted(&s, t1, "alice"); err != nil {
			t.Fatalf("StampDeleted: %v", err)
		}
		if !s.IsDeleted() || s.DeletedBy != "alice" || !s.DeletedAt.Equal(t1) {
			t.Fatalf("after StampDeleted: %+v", s)
		}
		domain.StampRestored(&s)
		if s.IsDeleted() || s.DeletedAt != nil || s.DeletedBy != "" {
			t.Fatalf("after StampRestored: %+v", s)
		}
	})

	t.Run("negative-zero-timestamp-delete-rejected", func(t *testing.T) {
		var s domain.SoftDeletable
		if err := domain.StampDeleted(&s, time.Time{}, "alice"); !errors.Is(err, domain.ErrInvalidTimestamp) {
			t.Fatalf("zero DeletedAt err = %v, want ErrInvalidTimestamp", err)
		}
	})

	t.Run("boundary-idempotent-repeat-delete-updates-or-rejects-safely", func(t *testing.T) {
		var s domain.SoftDeletable
		_ = domain.StampDeleted(&s, t1, "alice")
		err := domain.StampDeleted(&s, t1.Add(time.Minute), "bob")
		if err != nil && !s.IsDeleted() {
			t.Fatalf("unexpected state on repeat delete: err=%v s=%+v", err, s)
		}
	})
}

func TestUC_DOM_04_ExtraPropertiesValidationAndJSONRoundTrip(t *testing.T) {
	em := domain.NewExtensionManager()
	minLen := 3
	if err := em.Register("book", domain.PropertyDefinition{
		Name: "isbn", Type: domain.PropString, Required: true, MinLength: &minLen, ExposeInAPI: true,
	}); err != nil {
		t.Fatalf("Register isbn: %v", err)
	}
	if err := em.Register("book", domain.PropertyDefinition{
		Name: "pages", Type: domain.PropInt64, Default: int64(100), ExposeInAPI: false,
	}); err != nil {
		t.Fatalf("Register pages: %v", err)
	}

	t.Run("happy-defaults-validation-and-json-round-trip", func(t *testing.T) {
		props := domain.NewExtraProperties(map[string]any{"isbn": "978-013"})
		em.ApplyDefaults("book", &props)
		if err := em.ValidateExtraProperties("book", props); err != nil {
			t.Fatalf("ValidateExtraProperties: %v", err)
		}
		raw, err := json.Marshal(props)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var back domain.ExtraProperties
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if gotISBN, ok := back.Get("isbn"); !ok || gotISBN != "978-013" {
			t.Fatalf("round-trip isbn=(%v,%v)", gotISBN, ok)
		}
		apiProps := em.FilterAPIProperties("book", props)
		if _, hasPages := apiProps.Get("pages"); hasPages {
			t.Fatalf("FilterAPIProperties exposed non-API property pages: %+v", apiProps)
		}
		if _, hasISBN := apiProps.Get("isbn"); !hasISBN {
			t.Fatalf("FilterAPIProperties dropped API property isbn: %+v", apiProps)
		}
	})

	t.Run("negative-type-mismatch-lists-all-violations-and-api-filter-drops-undefined", func(t *testing.T) {
		bad := domain.NewExtraProperties(map[string]any{
			"isbn":  12345,        // wrong type
			"pages": "not-an-int", // wrong type
			"rogue": "unknown",    // undefined key
		})
		err := em.ValidateExtraProperties("book", bad)
		var extErr *domain.ExtensionValidationError
		if !errors.As(err, &extErr) || len(extErr.Violations) != 2 {
			t.Fatalf("expected ExtensionValidationError with 2 violations, got %v (%+v)", err, extErr)
		}
		filtered := em.FilterAPIProperties("book", bad)
		if _, hasRogue := filtered.Get("rogue"); hasRogue {
			t.Fatal("FilterAPIProperties exposed undefined property rogue")
		}
	})

	t.Run("boundary-empty-property-name-rejected-at-register", func(t *testing.T) {
		if err := em.Register("book", domain.PropertyDefinition{Name: "", Type: domain.PropString}); !errors.Is(err, domain.ErrInvalidExtension) {
			t.Fatalf("empty property name err = %v, want ErrInvalidExtension", err)
		}
	})
}
